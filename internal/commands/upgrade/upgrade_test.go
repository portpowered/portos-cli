package upgrade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/flags"
	"github.com/portpowered/portos-cli/internal/host"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
	"github.com/portpowered/portos-cli/internal/upgrade"
	"github.com/spf13/cobra"
)

type buffers struct{ out, err strings.Builder }

func (b *buffers) Stdout() io.Writer { return &b.out }
func (b *buffers) Stderr() io.Writer { return &b.err }

type fakeReleases struct {
	latest upgrade.Version
	swaps  []string
	err    error
}

func (f *fakeReleases) Latest(context.Context) (upgrade.Version, error) { return f.latest, nil }

func (f *fakeReleases) Confirm(_ context.Context, version upgrade.Version) error {
	if version.Compare(f.latest) > 0 {
		return fmt.Errorf("%w: %s", upgrade.ErrNoRelease, version)
	}
	return nil
}

func (f *fakeReleases) Swap(_ context.Context, path string, version upgrade.Version) error {
	f.swaps = append(f.swaps, path+" "+version.String())
	return f.err
}

func parse(t *testing.T, text string) upgrade.Version {
	t.Helper()
	version, ok := upgrade.ParseVersion(text)
	if !ok {
		t.Fatalf("%q did not parse", text)
	}
	return version
}

func newTestCommand(releases *fakeReleases, install upgrade.Install, holds int, asJSON bool) (*UpgradeCommand, *buffers) {
	out, global := &buffers{}, flags.NewGlobalFlags()
	global.OutputInJson = asJSON
	return &UpgradeCommand{
		formatter: output.NewRootFormatter(logging.NewLoggerRef(), out, global),
		releases:  releases,
		swapper:   releases,
		install:   func(string) (upgrade.Install, error) { return install, nil },
		openHolds: func(context.Context) int { return holds },
	}, out
}

func TestUpgrade(t *testing.T) {
	old := parse(t, "v0.1.28")
	binary := upgrade.Install{Method: upgrade.MethodBinary, Path: "/bin/port", Version: old}
	npm := upgrade.Install{Method: upgrade.MethodPackage, Path: "/lib/node_modules/@portpowered/cli-linux-x64/bin/port", Version: old}
	golang := upgrade.Install{Method: upgrade.MethodGo, Path: "/go/bin/port", Version: old}
	local := upgrade.Install{Method: upgrade.MethodDevelopment, Path: "/src/port"}
	newest := upgrade.Install{Method: upgrade.MethodBinary, Path: "/bin/port", Version: parse(t, "v0.1.29")}
	for name, tc := range map[string]struct {
		install upgrade.Install
		params  Params
		holds   int
		swap    string
		print   string
		err     string
		code    int
	}{
		"latest":           {install: binary, swap: "/bin/port v0.1.29", print: "Replaced port v0.1.28 with v0.1.29 at /bin/port"},
		"an older release": {install: binary, params: Params{Target: "0.1.27"}, swap: "/bin/port v0.1.27", print: "Replaced port v0.1.28 with v0.1.27"},
		"open hold":        {install: binary, holds: 1, swap: "/bin/port v0.1.29", print: "Open session holds: 1. They keep running on v0.1.28"},
		"check":            {install: binary, params: Params{Check: true}, print: "port v0.1.29 is available (you have v0.1.28). To install it, run: port upgrade"},
		"check unknown":    {install: binary, params: Params{Check: true, Target: "v9.9.9"}, err: "no such release: v9.9.9", code: exitcode.ExitInvalid},
		"up to date":       {install: newest, print: "port v0.1.29 is up to date"},
		"same version":     {install: binary, params: Params{Target: "v0.1.28"}, print: "port v0.1.28 is up to date"},
		"not a version":    {install: binary, params: Params{Target: "newest"}, err: `"newest" is not a release version`, code: exitcode.ExitInvalid},
		"npm":              {install: npm, err: "Run: npm install -g @portpowered/cli@latest", code: exitcode.ExitFailure},
		"npm check":        {install: npm, params: Params{Check: true}, print: "run: npm install -g @portpowered/cli@latest"},
		"go install":       {install: golang, err: "run: go install github.com/portpowered/portos-cli/cmd/port@latest", code: exitcode.ExitFailure},
		"local build":      {install: local, err: "development build", code: exitcode.ExitFailure},
		"local check":      {install: local, params: Params{Check: true}, print: "This is a development build of port. The release is v0.1.29."},
	} {
		t.Run(name, func(t *testing.T) {
			releases := &fakeReleases{latest: parse(t, "v0.1.29")}
			command, out := newTestCommand(releases, tc.install, tc.holds, false)
			err := command.Run(t.Context(), tc.params)
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("error %v, want %q", err, tc.err)
			}
			if got := exitcode.Code(err); got != tc.code {
				t.Errorf("exit code %d, want %d", got, tc.code)
			}
			if got := strings.Join(releases.swaps, ","); got != tc.swap {
				t.Errorf("swapped %q, want %q", got, tc.swap)
			}
			if !strings.Contains(out.out.String(), tc.print) {
				t.Errorf("printed %q, want %q", out.out.String(), tc.print)
			}
		})
	}
}

func TestCheckPrintsJSON(t *testing.T) {
	releases := &fakeReleases{latest: parse(t, "v0.1.29")}
	command, out := newTestCommand(releases, upgrade.Install{Method: upgrade.MethodBinary, Path: "/bin/port", Version: parse(t, "v0.1.28")}, 0, true)
	if err := command.Run(t.Context(), Params{Check: true}); err != nil {
		t.Fatal(err)
	}
	var got Result
	if err := json.Unmarshal([]byte(out.out.String()), &got); err != nil {
		t.Fatal(err)
	}
	want := Result{CurrentVersion: "v0.1.28", TargetVersion: "v0.1.29", UpdateAvailable: true, InstallMethod: upgrade.MethodBinary, Path: "/bin/port", Command: "port upgrade"}
	if got != want {
		t.Errorf("printed %+v, want %+v", got, want)
	}
}

func TestFailedSwapSaysWhatToDo(t *testing.T) {
	denied := "Run: sudo \"/bin/port\" upgrade v0.1.29"
	if runtime.GOOS == "windows" {
		denied = "opened as administrator"
	}
	for name, tc := range map[string]struct {
		err  error
		want string
		code int
	}{
		"no write access": {&fs.PathError{Op: "open", Path: "/bin", Err: fs.ErrPermission}, denied, exitcode.ExitFailure},
		"no such release": {fmt.Errorf("%w: v0.1.29", upgrade.ErrNoRelease), "no such release: v0.1.29", exitcode.ExitInvalid},
		"other":           {io.ErrUnexpectedEOF, "port was not changed: unexpected EOF", exitcode.ExitFailure},
	} {
		t.Run(name, func(t *testing.T) {
			releases := &fakeReleases{err: tc.err}
			command, _ := newTestCommand(releases, upgrade.Install{Method: upgrade.MethodBinary, Path: "/bin/port", Version: parse(t, "v0.1.28")}, 0, false)
			err := command.Run(t.Context(), Params{Target: "v0.1.29"})
			if err == nil || !strings.Contains(err.Error(), tc.want) || exitcode.Code(err) != tc.code {
				t.Errorf("error %v (exit %d), want %q (exit %d)", err, exitcode.Code(err), tc.want, tc.code)
			}
		})
	}
}

func TestNoticeIsForPeopleAtATerminal(t *testing.T) {
	const line = "port v0.1.29 is available (you have v0.1.28)"
	for name, tc := range map[string]struct {
		command string
		env     string
		flags   flags.GlobalFlags
		piped   bool
		want    bool
	}{
		"terminal":   {command: "status", want: true},
		"json":       {command: "status", flags: flags.GlobalFlags{OutputInJson: true}},
		"quiet":      {command: "status", flags: flags.GlobalFlags{QuietMode: true}},
		"script":     {command: "status", piped: true},
		"ci":         {command: "status", env: "CI"},
		"turned off": {command: "status", env: config.EnvNoUpdateCheck},
		"upgrade":    {command: "upgrade"},
		"host":       {command: "__host"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CI", "")
			t.Setenv(config.EnvNoUpdateCheck, "")
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			out, global := &buffers{}, tc.flags
			global.ConfigDirPath = t.TempDir()
			notifier := &Notifier{
				formatter:      output.NewRootFormatter(logging.NewLoggerRef(), out, &global),
				writer:         out,
				configProvider: config.NewManagerProvider(&global),
				releases:       &fakeReleases{latest: parse(t, "v0.1.29")},
				install: func(string) (upgrade.Install, error) {
					return upgrade.Install{Method: upgrade.MethodBinary, Version: parse(t, "v0.1.28")}, nil
				},
				isTerminal: func(io.Writer) bool { return !tc.piped },
				now:        time.Now,
			}
			notifier.Notify(t.Context(), &cobra.Command{Use: tc.command})
			if got := strings.Contains(out.err.String(), line); got != tc.want || out.out.Len() > 0 {
				t.Errorf("stderr %q, stdout %q; want a notice: %t", out.err.String(), out.out.String(), tc.want)
			}
		})
	}
}

func TestOpenHoldsLeavesOutEndedOnes(t *testing.T) {
	dir, err := os.MkdirTemp("", "port") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	provider := config.NewManagerProvider(&flags.GlobalFlags{ConfigDirPath: dir})
	if got := countHolds(t.Context(), provider); got != 0 {
		t.Errorf("%d open holds with no session host", got)
	}
	if err := os.MkdirAll(filepath.Dir(host.SocketPath(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", host.SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(host.ListHoldsResponse{Holds: []host.HoldStatus{{State: "active"}, {State: host.StateEnded}}})
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	if got := countHolds(t.Context(), provider); got != 1 {
		t.Errorf("%d open holds, want 1", got)
	}
}

func TestAHostThatNeverAnswersDoesNotHoldUpTheUpgrade(t *testing.T) {
	dir, err := os.MkdirTemp("", "port") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(filepath.Dir(host.SocketPath(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", host.SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	counted := make(chan int, 1)
	go func() {
		counted <- countHolds(t.Context(), config.NewManagerProvider(&flags.GlobalFlags{ConfigDirPath: dir}))
	}()
	select {
	case got := <-counted:
		if got != 0 {
			t.Errorf("%d open holds", got)
		}
	case <-time.After(5 * holdCountTimeout):
		t.Error("still waiting for the host")
	}
}

func TestAFileIsNotATerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(null) || isTerminal(io.Discard) {
		t.Error("output sent to a file or nowhere counts as a terminal")
	}
}
