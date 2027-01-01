package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	tuyaPluginID   = "port1/systems/zero/plugins/a753ea8d-5d41-468f-8fda-bc193b2e3bc5"
	ringPluginID   = "port1/systems/zero/plugins/8f3c2a1b-4e5d-4c6b-9a8b-7c6d5e4f3a2b"
	devicePluginID = "port1/systems/zero/plugins/ba3ab3a3-c7ea-4eaa-90a7-4ecd28fe856f"
	otherPluginID  = "port1/systems/zero/plugins/hue"
	accountID      = self + "/auth-links/01900000-0000-7000-8000-00000000000d"
	accountShort   = "al/AZAAAAAAcACAAAAAAAAADQ"
)

// accountJSON carries what the API returns, including the secret references the CLI must not repeat.
func accountJSON(plugin string, on bool) string {
	return fmt.Sprintf(`{"id":%q,"associatedPluginId":%q,"eventsEnabled":%t,"etag":"\"7\"","status":"CONNECTED","associatedSecrets":[{"id":"%s","role":"PROVIDER_TOKEN"}],"providerConfiguration":{}}`, accountID, plugin, on, secretID)
}

func TestAccountEventsChangeOnlyThePreference(t *testing.T) {
	f := &fakeAPI{responses: map[string]string{
		"GET /auth-links/" + accountID: accountJSON(tuyaPluginID, false),
		"POST /auth-links":             accountJSON(tuyaPluginID, true),
		"GET /auth-links":              `{"results":[` + accountJSON(tuyaPluginID, false) + `]}`,
	}}
	out, _, err := runCLI(t, f, "account", "enable-events", accountShort, "--idempotency-key", "one")
	if err != nil || !strings.Contains(out, "live events: on") {
		t.Fatalf("%v: %s", err, out)
	}
	write := f.calls[1]
	if write.method != http.MethodPost || write.etag != `"7"` || write.key != "one" ||
		!sameJSON(t, write.body, `{"authLink":{"id":"`+accountID+`","associatedPluginId":"`+tuyaPluginID+`","eventsEnabled":true}}`) {
		t.Fatalf("write = %+v", write)
	}
	for _, mode := range []string{"--json", "--verbose"} {
		out, stderr, err := runCLI(t, f, "account", "list", mode)
		if err != nil || !strings.Contains(out, accountID) || strings.Contains(out+stderr, "/secrets/") {
			t.Fatalf("%s: %v: %s%s", mode, err, out, stderr)
		}
	}

	f.calls = nil
	if out, _, err := runCLI(t, f, "account", "disable-events", accountShort); err != nil || !strings.Contains(out, "live events: off") {
		t.Fatalf("%v: %s", err, out)
	}
	f.responses["GET /auth-links/"+accountID] = accountJSON(otherPluginID, false)
	if _, _, err := runCLI(t, f, "account", "enable-events", accountShort); exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), "Tuya switches and plugs") {
		t.Fatalf("unsupported integration: %v", err)
	}
	if _, _, err := runCLI(t, f, "account", "enable-events", lampID); err == nil {
		t.Fatal("accepted an endpoint ID")
	}
	for _, call := range f.calls {
		if call.method != http.MethodGet {
			t.Fatalf("wrote without a change to make: %+v", call)
		}
	}
}

func TestSubscriptionCreateSaysWhyItCannotFire(t *testing.T) {
	saved := `{"id":"` + self + `/subscriptions/01900000-0000-7000-8000-000000000005","etag":"v1","query":{},"target":{"type":"ENDPOINT","id":"` + plugID + `"}}`
	routes := "GET /routes?maxResults=100&owner=" + strings.ReplaceAll(self, "/", "%2F")
	route := func(plugin string) string {
		return fmt.Sprintf(`{"results":[{"id":%q,"associatedEndpointId":%q,"associatedPluginId":%q,"associatedAuthLinkId":%q}]}`, routeID, lampID, plugin, accountID)
	}
	enable := "port account enable-events " + accountID
	t.Setenv("PORTOS_LISTENER_ID", plugID)
	for _, test := range []struct{ name, event, routes, account, want string }{
		{"on", "power.changed", route(tuyaPluginID), accountJSON(tuyaPluginID, true), ""},
		{"off", "power.changed", route(tuyaPluginID), accountJSON(tuyaPluginID, false), "Warning: live events are off"},
		{"not readable by a paired login", "power.changed", route(tuyaPluginID), "", "This login cannot check that"},
		{"unsupported", "power.changed", route(otherPluginID), "", "cannot send live events"},
		{"custom device", "power.changed", route(devicePluginID), "", ""},
		{"button on a custom device", "button.pressed", route(devicePluginID), "", "cannot send live events"},
		{"routes not readable", "power.changed", "", "", ""},
		{"Ring press", "doorbell.chime", route(ringPluginID), accountJSON(ringPluginID, true), ""},
		{"Ring motion", "motion.detected", route(ringPluginID), accountJSON(ringPluginID, true), ""},
		{"off for Ring", "doorbell.chime", route(ringPluginID), accountJSON(ringPluginID, false), "Warning: live events are off"},
		{"Tuya button", "button.pressed", route(tuyaPluginID), accountJSON(tuyaPluginID, true), ""},
		{"button not on Ring", "button.pressed", route(ringPluginID), accountJSON(ringPluginID, true), "cannot send live events"},
		{"power not on Ring", "power.changed", route(ringPluginID), accountJSON(ringPluginID, true), "cannot send live events"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := &fakeAPI{responses: map[string]string{"POST /subscriptions": saved}}
			if test.routes != "" {
				f.responses[routes] = test.routes
			}
			if test.account != "" {
				f.responses["GET /auth-links/"+accountID] = test.account
			}
			_, stderr, err := runCLI(t, f, "subscriptions", "create", lampShort, "--event", test.event, "--json")
			if err != nil {
				t.Fatal(err)
			}
			if test.want == "" && stderr != "" || !strings.Contains(stderr, test.want) {
				t.Fatalf("stderr = %q", stderr)
			}
			if (strings.HasPrefix(test.name, "off") || strings.HasPrefix(test.name, "not readable")) && !strings.Contains(stderr, enable) {
				t.Fatalf("no command to run next: %q", stderr)
			}
		})
	}
}

// One computer holds both logins in two config directories: the normal one turns live events on and sends
// commands, the paired one listens. Neither replaces the other.
func TestNormalAndPairedLoginsShareAComputer(t *testing.T) {
	const paired = self + "/endpoints/cli-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const scopes = "endpoint:read message:read subscription:read subscription:write"
	sign := func(id string) string {
		token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"sub": self, "jti": id, "exp": time.Now().Add(time.Hour).Unix()}).SignedString(testRSAKey(t))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	normal, events := sign("normal"), sign("events")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		answer := ""
		switch {
		case r.URL.Path == "/auth/device-authorization":
			answer = `{"device_code":"dc","user_code":"ABCD-1234","verification_uri":"https://www.example.test/authorize","expires_in":600,"interval":5}`
		case r.URL.Path == "/auth/token":
			answer = fmt.Sprintf(`{"access_token":%q,"refresh_token":"refresh","scope":%q,"listener_endpoint_id":%q,"token_type":"Bearer","expires_in":3600}`, events, scopes, paired)
		case strings.HasPrefix(r.URL.Path, "/auth-links") && bearer == normal:
			answer = accountJSON(tuyaPluginID, r.Method == http.MethodPost)
		case r.URL.Path == "/subscriptions" && bearer == events:
			answer = `{"id":"` + self + `/subscriptions/one","etag":"v1","query":{},"target":{"type":"ENDPOINT","id":"` + paired + `"}}`
		default:
			w.WriteHeader(http.StatusForbidden)
			answer = `{"code":"FORBIDDEN","message":"Forbidden"}`
		}
		_, _ = fmt.Fprint(w, answer)
	}))
	defer server.Close()
	useStoredLogin(t, server.URL)
	mainDir, eventsDir := t.TempDir(), t.TempDir()
	run := func(dir string, args ...string) error {
		_, _, err := runAt(t.Context(), t, server, dir, "", args...)
		return err
	}
	for _, step := range []struct {
		dir  string
		args []string
	}{
		{mainDir, []string{"auth", "set-token", normal}},
		{mainDir, []string{"account", "enable-events", accountShort}},
		{eventsDir, []string{"auth", "login", "--device", "--events"}},
		{eventsDir, []string{"subscriptions", "create", lampShort, "--event", "power.changed"}},
		{mainDir, []string{"account", "enable-events", accountShort}},
	} {
		if err := run(step.dir, step.args...); err != nil {
			t.Fatalf("%v: %v", step.args, err)
		}
	}
	err := run(eventsDir, "account", "enable-events", accountShort)
	if exitcode.Code(err) != exitcode.ExitAuth || !strings.Contains(err.Error(), "normal login") {
		t.Fatalf("a paired login must be told to use the normal one: %v", err)
	}
	// A token in the environment would silently replace the pairing.
	t.Setenv(config.EnvAccessToken, normal)
	if err := run(eventsDir, "serve"); err == nil || !strings.Contains(err.Error(), "Unset it") {
		t.Fatalf("serve ignored its pairing: %v", err)
	}
}
