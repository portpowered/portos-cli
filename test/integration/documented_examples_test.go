package integration

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/portpowered/portos-cli/internal/clidocs"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/host"
	"github.com/portpowered/portos-cli/internal/wire"
)

// The documented examples print in the reader's zone. Set it once before
// any test starts an HTTP server that reads the global clock location.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}

const (
	docsPrincipal = "port1/principals/5b1d0c6e-0000-4000-8000-0000000000a6"
	docsLease     = "2f6c1a7e9b"
	// docsRecordEnv names a file that receives what every example prints, to refresh the contract.
	docsRecordEnv = "PORTOS_DOCS_RECORD"
)

// docsHiddenCategories are the categories whose examples have no output. The CLI reference leaves them out or
// shows them without examples.
var docsHiddenCategories = map[string]bool{"global": true, "rules": true, "principals": true}

// docsNotReplayed are the examples a stand-in API cannot run; their output is kept by hand from the
// command that prints it.
var docsNotReplayed = map[string]string{
	"port auth login": "opens a browser and waits for its redirect",
	"port auth login --client-credentials --environment pilot --client-id port1/systems/zero/oauth-clients/operator --key-file operator.pem --alg RS256": "needs an operator's key and config",
	"port upgrade":         "replaces the running binary",
	"port upgrade --check": "describes a release binary, and the test binary is not one",
	"port upgrade v0.1.28": "replaces the running binary",
	"port serve":           "keeps a WebSocket open until it is stopped",
	"port message snapshot ep/AZAAAAAAcACAAAAAAAAAAQ --output frame.jpg":                                                                                                                                   "opens a WebRTC camera session",
	"port message record ep/AZAAAAAAcACAAAAAAAAAAQ --output ./clip.mp4 --duration 30":                                                                                                                      "opens a WebRTC camera session",
	"port message record ep/AZAAAAAAcACAAAAAAAAAAQ --audio-only --output ./room.wav --duration 10 --lease <lease>":                                                                                         "needs ffmpeg",
	"port message play-audio ep/AZAAAAAAcACAAAAAAAAAAQ --file ./hello.ogg --lease <lease>":                                                                                                                 "needs ffmpeg and stays quiet at night",
	`port message play-audio ep/AZAAAAAAcACAAAAAAAAAAQ --text "Alexa, what time is it?" --speech-endpoint ep/AZAAAAAAcACAAAAAAAAAAg --speech-model tts-1 --listen 10 --output ./reply.wav --lease <lease>`: "needs ffmpeg and stays quiet at night",
	`port message move ep/AZAAAAAAcACAAAAAAAAAAQ "forward 1m"`:                                                                                                                                             "takes as long as the robot's move",
	`port message move ep/AZAAAAAAcACAAAAAAAAAAQ "forward 1m, rotate 90, forward 0.5m"`:                                                                                                                    "takes as long as the robot's moves",
}

// docsScriptExample prints only what the reader's own script prints, so it has no output.
const docsScriptExample = `PORTOS_ACCESS_TOKEN="$(port auth token)" ./run-tests`

// docsResponses is what the API ("api") and the session host ("host") answer, by "METHOD /path?query"
// or "METHOD /path". Examples replaces answers for one invocation.
type docsResponses struct {
	API      map[string]json.RawMessage `json:"api"`
	Host     map[string]json.RawMessage `json:"host"`
	Examples map[string]docsResponses   `json:"examples"`
}

func loadDocsResponses(t *testing.T) docsResponses {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(getFixtureDir(), "documented_examples.json"))
	if err != nil {
		t.Fatal(err)
	}
	var responses docsResponses
	if err := json.Unmarshal(raw, &responses); err != nil {
		t.Fatal(err)
	}
	return responses
}

func docsAnswer(answers map[string]json.RawMessage, req *http.Request) (string, bool) {
	for _, key := range []string{req.Method + " " + req.URL.RequestURI(), req.Method + " " + req.URL.Path} {
		if answer, ok := answers[key]; ok {
			return strings.ReplaceAll(string(answer), "{{now}}", time.Now().UTC().Format(time.RFC3339Nano)), true
		}
	}
	return fmt.Sprintf(`{"code":"NOT_FOUND","message":"no answer for %s %s"}`, req.Method, req.URL.RequestURI()), false
}

type docsAPI map[string]json.RawMessage

func (a docsAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	body, ok := docsAnswer(a, req)
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

// serveDocsHost answers for the session host on the socket of configDir.
func serveDocsHost(t *testing.T, configDir string, answers map[string]json.RawMessage) {
	t.Helper()
	socket := host.SocketPath(configDir)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := docsAnswer(answers, r)
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = io.WriteString(w, body)
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
}

var (
	docsFrameAge      = regexp.MustCompile(`[\d.]+m?s old`)
	docsTrailingSpace = regexp.MustCompile(`(?m)[ \t]+$`)
)

var docsWord = regexp.MustCompile(`'[^']*'|"[^"]*"|\S+`)

// docsCommandLines splits an invocation into the argument lists after each `port`.
func docsCommandLines(invocation string) [][]string {
	var lines [][]string
	for command := range strings.SplitSeq(invocation, " && ") {
		var args []string
		for _, word := range docsWord.FindAllString(command, -1) {
			word = strings.Trim(word, `'"`)
			args = append(args, strings.NewReplacer("$PORTOS_LEASE", docsLease, "<lease>", docsLease).Replace(word))
		}
		lines = append(lines, args[1:])
	}
	return lines
}

func runDocsExample(t *testing.T, responses docsResponses, invocation string) (string, error) {
	t.Helper()
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"sub": docsPrincipal, "exp": expires.Unix()}).SignedString(testRSAKey(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvAccessToken, token)
	t.Setenv(config.EnvAPIBaseURL, "https://api.portoperatingsystem.com")
	t.Chdir(t.TempDir())
	for _, name := range []string{"key.txt", "front-door.txt"} {
		if err := os.WriteFile(name, []byte("example"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	configDir, err := os.MkdirTemp("", "port") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(configDir) })
	api, hostAnswers := maps.Clone(responses.API), maps.Clone(responses.Host)
	maps.Copy(api, responses.Examples[invocation].API)
	maps.Copy(hostAnswers, responses.Examples[invocation].Host)
	serveDocsHost(t, configDir, hostAnswers)
	if invocation == "port auth logout" {
		t.Setenv(config.EnvAccessToken, "") // logout ends a saved login and warns while the variable is set
		if _, err := runDocsCommands(t, api, configDir, []string{"auth", "set-token", token}); err != nil {
			t.Fatal(err)
		}
	}
	output, err := runDocsCommands(t, api, configDir, docsCommandLines(invocation)...)
	if err != nil {
		return output, err
	}
	output = strings.NewReplacer(
		token, "eyJhbGciOiJSUzI1NiIs...",
		expires.Format(time.RFC3339), "2026-12-24T10:30:00Z",
		configDir+string(filepath.Separator), "/home/you/.portos/",
		configDir, "/home/you/.portos",
	).Replace(output)
	output = docsFrameAge.ReplaceAllString(output, "400ms old")
	return strings.Trim(docsTrailingSpace.ReplaceAllString(output, ""), "\n"), nil
}

// runDocsCommands returns everything the CLI prints for the given argument lists.
func runDocsCommands(t *testing.T, api map[string]json.RawMessage, configDir string, lines ...[]string) (string, error) {
	t.Helper()
	writer := NewTestWriter()
	for _, args := range lines {
		app, err := wire.InitializeMockCLI(&http.Client{Transport: docsAPI(api)}, writer)
		if err != nil {
			t.Fatal(err)
		}
		root := app.Generate()
		root.SetOut(writer.Stdout())
		root.SetErr(writer.Stderr())
		root.SetArgs(ArgsWithConfigDir(configDir, args...))
		if err := root.ExecuteContext(t.Context()); err != nil {
			return writer.StderrString() + writer.StdoutString(), err
		}
	}
	return writer.StderrString() + writer.StdoutString(), nil
}

// TestDocumentedExamplesPrintTheirOutput runs each public example of api/cli/commands.yaml against
// recorded answers, so the output in the CLI reference is what the CLI prints.
func TestDocumentedExamplesPrintTheirOutput(t *testing.T) {
	responses := loadDocsResponses(t)
	recorded := map[string]string{}
	commands := slices.SortedFunc(maps.Values(clidocs.Commands), func(a, b clidocs.CommandDoc) int { return cmp.Compare(a.ID, b.ID) })
	for _, command := range commands {
		if docsHiddenCategories[command.Category] {
			continue
		}
		for _, example := range command.Examples {
			if strings.HasSuffix(example.Invocation, " --help") || example.Invocation == docsScriptExample {
				continue // a bare group, which the reference leaves out, or the reader's own script
			}
			t.Run(example.Invocation, func(t *testing.T) {
				if reason, skip := docsNotReplayed[example.Invocation]; skip {
					if example.Output == "" {
						t.Errorf("api/cli/commands.yaml has no output for this example")
					}
					t.Skip(reason)
				}
				got, err := runDocsExample(t, responses, example.Invocation)
				if err != nil {
					t.Fatalf("%v\n%s", err, got)
				}
				recorded[example.Invocation] = got
				if want := strings.Trim(example.Output, "\n"); os.Getenv(docsRecordEnv) == "" && got != want {
					t.Errorf("api/cli/commands.yaml documents:\n%s\n\nthe CLI prints:\n%s", want, got)
				}
			})
		}
	}
	if path := os.Getenv(docsRecordEnv); path != "" {
		raw, err := json.MarshalIndent(recorded, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
