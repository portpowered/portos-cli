package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/wire"
)

func TestSubscriptionCommands(t *testing.T) {
	const id = self + "/subscriptions/01900000-0000-7000-8000-000000000005"
	const short = "sub/AZAAAAAAcACAAAAAAAAABQ"
	const query = `{"and":[{"match":{"key":"endpoint.id","value":"` + lampID + `"}},{"match":{"key":"header.namespace","value":"port1/systems/zero/capability-interfaces/power"}},{"match":{"key":"header.name","value":"power"}},{"match":{"key":"header.version","value":"1.0"}}]}`
	const target = `"target":{"type":"ENDPOINT","id":"` + plugID + `"}`
	const row = `{"id":"` + id + `","etag":"v1","query":` + query + `,` + target + `}`
	f := &fakeAPI{responses: map[string]string{
		"POST /subscriptions": row, "GET /" + id: row, "DELETE /" + id: "{}",
		"GET /subscriptions?maxResults=1&nextToken=after": `{"results":[` + row + `],"paginationContext":{"nextToken":"more"}}`,
	}}
	t.Setenv("PORTOS_LISTENER_ID", plugID)
	// Saving also reads the endpoint and the device's route, to refuse or warn when the subscription cannot fire.
	calls := func() []apiCall {
		return slices.DeleteFunc(slices.Clone(f.calls), func(call apiCall) bool {
			return strings.HasPrefix(call.path, "/routes?") || strings.HasPrefix(call.path, "/endpoints?")
		})
	}
	run := func(args ...string) string {
		t.Helper()
		out, _, err := runCLI(t, f, append([]string{"subscriptions", "--json"}, args...)...)
		if err != nil || !json.Valid([]byte(out)) {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return out
	}
	run("create", lampShort, "--event", "power.changed", "--name", "Lamp", "--idempotency-key", "one")
	expected := `{"subscription":{"name":{"type":"PLAIN","value":"Lamp"},"query":` + query + `,` + target + `}}`
	if len(calls()) != 1 || calls()[0].etag != "" || calls()[0].key != "one" || !sameJSON(t, calls()[0].body, expected) {
		t.Fatal(calls())
	}
	if !strings.Contains(run("list", "--max-results", "1", "--next-token", "after"), "more") {
		t.Fatal("lost pagination")
	}
	run("show", short)
	file := filepath.Join(t.TempDir(), "query.json")
	if err := os.WriteFile(file, []byte(query), 0600); err != nil {
		t.Fatal(err)
	}
	run("replace", short, "--query-file", file, "--target", plugID, "--etag", "v1")
	call := calls()[3]
	if call.etag != "v1" || call.key == "" || !sameJSON(t, call.body, `{"subscription":{"id":"`+id+`","query":`+query+`,`+target+`}}`) {
		t.Fatal(call)
	}
	run("delete", short, "--yes")
	if len(calls()) != 6 || calls()[4].method != "GET" || calls()[5].method != "DELETE" || calls()[5].etag != "v1" || calls()[5].key == "" {
		t.Fatal(calls())
	}
	if err := os.WriteFile(file, []byte(`{"typo":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PORTOS_LISTENER_ID", "")
	for _, args := range [][]string{{"delete", short}, {"show", lampID}, {"show", "port1/principals/../subscriptions/x"}, {"create", lampID, "--event", "power.changed"}, {"create", lampID, "--event", "wrong"}, {"create", "--query-file", file}, {"create", lampID, "--query-file", file}, {"replace", short, lampID, "--event", "power.changed"}, {"create", lampID, "--event", "power.changed", "--target", id}} {
		if _, _, err := runCLI(t, f, append([]string{"subscriptions"}, args...)...); err == nil || len(calls()) != 6 {
			t.Errorf("unsafe args %v: %v, calls %v", args, err, calls())
		}
	}
}

func TestServePairedMessages(t *testing.T) {
	const press = `{"name":"button.pressed.1.0","subscriptionId":"` + self + `/subscriptions/one","timestamp":"2026-12-29T18:04:05.120Z","data":{"header":{"id":"e2","namespace":"port1/systems/zero/capability-interfaces/button","name":"pressed","version":"1.0"},"endpoint":{"id":"` + lampID + `"},"body":{"value":"DOUBLE_PRESS","button":2}}}`
	const msg = `{"name":"speaker.set-mute.1.0","data":{"header":{"id":"m1","namespace":"port1/systems/zero/capability-interfaces/speaker","name":"set-mute","version":"1.0"},"endpoint":{"id":"` + plugID + `"},"body":{"mute":true}}}`
	const event = `{"name":"power.power.1.0.changed","data":{"header":{"id":"e1","namespace":"port1/systems/zero/capability-interfaces/power","name":"power","version":"1.0"},"endpoint":{"id":"` + lampID + `"},"body":{"value":"ON"}}}`
	const paired = self + "/endpoints/cli-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const scopes = "endpoint:read message:read subscription:read subscription:write message:send"
	token := generateTestJWT(t)
	dir := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/device-authorization":
			if r.FormValue("scope") != scopes || r.Header.Get("DPoP") == "" {
				t.Error("unexpected event login")
			}
			_, _ = fmt.Fprint(w, `{"device_code":"dc","user_code":"ABCD-1234","verification_uri":"https://www.example.test/authorize","verification_uri_complete":"https://www.example.test/authorize?user_code=ABCD-1234","expires_in":600,"interval":5}`)
			return
		case "/auth/token":
			if r.Header.Get("DPoP") == "" || r.FormValue("device_code") != "dc" {
				t.Error("unexpected token request")
			}
			_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"refresh","scope":%q,"listener_endpoint_id":%q,"token_type":"DPoP","expires_in":3600}`, token, scopes, paired)
			return
		}
		if r.URL.RequestURI() != "/websockets" || r.Header.Get("X-Portos-Listener") != paired || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("incorrect upgrade")
			w.WriteHeader(403)
			return
		}
		up := websocket.Upgrader{Subprotocols: []string{"port.messages.v1"}}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Error(err)
			return
		}
		kind, raw, err := conn.ReadMessage()
		if err != nil || kind != websocket.TextMessage || string(raw) != msg {
			t.Errorf("stdin: %v %s", err, raw)
			return
		}
		for _, record := range []string{event, event, press, press} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(strings.Replace(record, ",", ",\n", 1))); err != nil {
				t.Error(err)
				return
			}
		}
		if err := conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "revoked"), time.Now().Add(time.Second)); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	useStoredLogin(t, server.URL)
	if _, _, err := runAt(t.Context(), t, server, dir, "", "auth", "login", "--device", "--events", "--allow-send"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stdout, _, err := runAt(ctx, t, server, dir, msg+"\n", "serve", "--json")
	if err == nil || ctx.Err() != nil || stdout != strings.Join([]string{event, event, press, press, ""}, "\n") {
		t.Fatalf("expected every message, unchanged, after EOF then policy close, got %q %v", stdout, err)
	}
}

// useStoredLogin points the CLI at the server and clears any login the environment carries.
func useStoredLogin(t *testing.T, url string) {
	t.Helper()
	t.Setenv(config.EnvAccessToken, "")
	t.Setenv(config.EnvAPIBaseURL, url)
	t.Setenv(config.EnvAuthBaseURL, url)
	t.Setenv("PORTOS_LISTENER_ID", "")
	if err := os.Unsetenv("PORTOS_LISTENER_ID"); err != nil {
		t.Fatal(err)
	}
}

// runAt runs one command line with the login and settings stored in dir, against a real server.
func runAt(ctx context.Context, t *testing.T, server *httptest.Server, dir, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	writer := NewTestWriter()
	app, err := wire.InitializeMockCLI(server.Client(), writer)
	if err != nil {
		t.Fatal(err)
	}
	root := app.Generate()
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(writer.Stdout())
	root.SetErr(writer.Stderr())
	root.SetArgs(ArgsWithConfigDir(dir, args...))
	err = root.ExecuteContext(ctx)
	return writer.StdoutString(), writer.StderrString(), err
}
