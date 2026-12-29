package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/wire"
)

const (
	self       = "port1/principals/01900000-0000-7000-8000-0000000000aa"
	lampID     = self + "/endpoints/01900000-0000-7000-8000-000000000001"
	lampShort  = "me/ep/AZAAAAAAcACAAAAAAAAAAQ"
	plugID     = self + "/endpoints/01900000-0000-7000-8000-000000000002"
	roomID     = self + "/endpoint-groups/01900000-0000-7000-8000-000000000003"
	roomShort  = "g/AZAAAAAAcACAAAAAAAAAAw"
	studyID    = self + "/endpoint-groups/01900000-0000-7000-8000-000000000004"
	routeID    = self + "/routes/01900000-0000-7000-8000-000000000005"
	routeShort = "me/r/AZAAAAAAcACAAAAAAAAABQ"
	simID      = self + "/endpoint-simulators/01900000-0000-7000-8000-000000000006"
	ruleID     = self + "/access-control-rules/01900000-0000-7000-8000-000000000007"
	ruleShort  = "acl/AZAAAAAAcACAAAAAAAAABw"
	tokenID    = self + "/tokens/01900000-0000-7000-8000-000000000008"
	appID      = self + "/oauth-clients/01900000-0000-7000-8000-000000000009"
	secretID   = self + "/secrets/01900000-0000-7000-8000-00000000000a"
	ownerJSON  = `"ownerId":"` + self + `"`
	batchOK    = `{"status":"SUCCEEDED","results":[],"errors":[]}`
)

// apiCall is one request the CLI made to a state-changing or query path.
type apiCall struct {
	method, path, body, etag, key string
}

// fakeAPI answers requests by "METHOD /path?query" and records every call.
type fakeAPI struct {
	responses map[string]string
	calls     []apiCall
}

func (f *fakeAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	body := ""
	if req.Body != nil {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body = string(raw)
	}
	path := req.URL.RequestURI()
	f.calls = append(f.calls, apiCall{req.Method, path, body, req.Header.Get("If-Match"), req.Header.Get("Idempotency-Key")})
	response, ok := f.responses[req.Method+" "+path]
	status := http.StatusOK
	if !ok {
		status, response = http.StatusNotFound, fmt.Sprintf(`{"code":"NOT_FOUND","message":"no answer for %s %s"}`, req.Method, req.URL.Path)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(response)), Request: req}, nil
}

// runCLI runs one command line against the fake API, signed in as self.
func runCLI(t *testing.T, fake *fakeAPI, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	token, signErr := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"sub": self, "exp": time.Now().Add(time.Hour).Unix()}).SignedString(testRSAKey(t))
	if signErr != nil {
		t.Fatal(signErr)
	}
	t.Setenv(config.EnvAccessToken, token)
	t.Setenv(config.EnvAPIBaseURL, testAPIBaseURL)
	writer := NewTestWriter()
	app, err := wire.InitializeMockCLI(&http.Client{Transport: fake}, writer)
	if err != nil {
		t.Fatal(err)
	}
	root := app.Generate()
	root.SetOut(writer.Stdout())
	root.SetErr(writer.Stderr())
	root.SetArgs(ArgsWithConfigDir(t.TempDir(), args...))
	err = root.ExecuteContext(t.Context())
	return writer.StdoutString(), writer.StderrString(), err
}

func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	if want == "" || got == "" {
		return got == want
	}
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("request body %q: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("expected body %q: %v", want, err)
	}
	return reflect.DeepEqual(g, w)
}

func endpointJSON(id, name, etag string) string {
	return fmt.Sprintf(`{"id":%q,%s,"name":{"type":"PLAIN","value":%q},"type":"LIGHT","enablement":"ENABLED","etag":%q,"interfaces":[]}`, id, ownerJSON, name, etag)
}

func groupPage(id, etag string) string {
	return fmt.Sprintf(`{"results":[{"id":%q,%s,"name":{"type":"PLAIN","value":"Room"},"enablement":"ENABLED","etag":%q,"interfaces":[]}]}`, id, ownerJSON, etag)
}

func groupRead(id string) string {
	return "GET /endpoint-groups?id=" + strings.ReplaceAll(id, "/", "%2F")
}

func manageBody(operation string) string {
	return `{"operations":[{"requestId":"change-group",` + operation + `}]}`
}

// requestCase is one changing command and the request it must end with.
type requestCase struct {
	name      string
	args      []string
	responses map[string]string
	method    string
	path      string
	etag      string
	body      string
}

func endpointCases() []requestCase {
	return []requestCase{
		{"endpoint rename", []string{"endpoint", "rename", lampShort, "Desk lamp"},
			map[string]string{"GET /endpoints/" + lampID: endpointJSON(lampID, "Lamp", "e1"), "POST /endpoints": endpointJSON(lampID, "Desk lamp", "e2")},
			"POST", "/endpoints", "e1", `{"id":"` + lampID + `","name":{"type":"PLAIN","value":"Desk lamp"},"type":"LIGHT","enablement":"ENABLED"}`},
		{"endpoint disable", []string{"endpoint", "disable", lampID, "--etag", "mine"},
			map[string]string{"GET /endpoints/" + lampID: endpointJSON(lampID, "Lamp", "e1"), "POST /endpoints": endpointJSON(lampID, "Lamp", "e2")},
			"POST", "/endpoints", "mine", `{"id":"` + lampID + `","name":{"type":"PLAIN","value":"Lamp"},"type":"LIGHT","enablement":"DISABLED"}`},
		{"endpoint merge", []string{"endpoint", "merge", lampShort, plugID, "--yes"},
			map[string]string{"GET /endpoints/" + lampID: endpointJSON(lampID, "Lamp", "e1"), "GET /endpoints/" + plugID: endpointJSON(plugID, "Plug", "e9"), "POST /endpoints-manage": batchOK},
			"POST", "/endpoints-manage", "", `{"operations":[{"requestId":"merge-endpoint","merge":{"id":"` + lampID + `","etag":"e1","targetId":"` + plugID + `","targetEtag":"e9"}}]}`},
		{"endpoint delete", []string{"endpoint", "delete", lampShort, "--yes"},
			map[string]string{"GET /endpoints/" + lampID: endpointJSON(lampID, "Lamp", "e1"), "DELETE /endpoints/" + lampID: ``},
			"DELETE", "/endpoints/" + lampID, "e1", ""},
	}
}

func groupCases() []requestCase {
	room, study := `"groupId":"`+roomID+`","etag":"g3"`, `"groupId":"`+studyID+`","etag":"g4"`
	groups := map[string]string{
		groupRead(roomID): groupPage(roomID, "g3"), groupRead(studyID): groupPage(studyID, "g4"),
		"POST /endpoint-groups-manage": batchOK,
	}
	return []requestCase{
		{"group create", []string{"group", "create", "Reading", lampShort, plugID, "--provider-sync", "PORTOS_ONLY"}, groups,
			"POST", "/endpoint-groups-manage", "", manageBody(`"operation":"CREATE_GROUP","name":{"type":"PLAIN","value":"Reading"},"memberEndpointIds":["` + lampID + `","` + plugID + `"],"providerSync":"PORTOS_ONLY"`)},
		{"group rename dry run", []string{"group", "rename", roomShort, "Study", "--dry-run"}, groups,
			"POST", "/endpoint-groups-manage", "", `{"validateOnly":true,"operations":[{"requestId":"change-group","operation":"SET_NAME",` + room + `,"name":{"type":"PLAIN","value":"Study"}}]}`},
		{"group add-members", []string{"group", "add-members", roomShort, lampShort}, groups,
			"POST", "/endpoint-groups-manage", "", manageBody(`"operation":"ADD_MEMBERS",` + room + `,"memberEndpointIds":["` + lampID + `"]`)},
		{"group remove-members", []string{"group", "remove-members", roomID, lampShort}, groups,
			"POST", "/endpoint-groups-manage", "", manageBody(`"operation":"REMOVE_MEMBERS",` + room + `,"memberEndpointIds":["` + lampID + `"]`)},
		{"group move-member", []string{"group", "move-member", lampShort, roomShort, studyID}, groups,
			"POST", "/endpoint-groups-manage", "", manageBody(`"operation":"MOVE_MEMBER","memberEndpointId":"` + lampID + `","source":{` + room + `},"target":{` + study + `}`)},
		{"group merge", []string{"group", "merge", roomShort, studyID, "--yes"}, groups,
			"POST", "/endpoint-groups-manage", "", manageBody(`"operation":"MERGE_INTO","sources":[{` + study + `}],"target":{` + room + `},"providerSync":"PORTOS_ONLY"`)},
		{"group disable", []string{"group", "disable", roomShort}, groups,
			"POST", "/endpoint-groups-manage", "", manageBody(`"operation":"SET_ENABLEMENT",` + room + `,"enablement":"DISABLED","providerSync":"PORTOS_ONLY"`)},
		{"group delete", []string{"group", "delete", roomShort, "--yes"}, groups,
			"POST", "/endpoint-groups-manage", "", manageBody(`"operation":"DELETE_GROUP",` + room)},
	}
}

func routeAndSimulatorCases() []requestCase {
	return []requestCase{
		{"route delete", []string{"route", "delete", routeShort, "--yes"},
			map[string]string{"GET /routes/" + routeID: `{"id":"` + routeID + `","etag":"rt1"}`, "DELETE /routes/" + routeID: ``},
			"DELETE", "/routes/" + routeID, "rt1", ""},
		{"simulator create", []string{"simulator", "create", "Test lamp", "light"},
			map[string]string{"POST /endpoint-simulators": `{"id":"` + simID + `","etag":"s1","device_type":"LIGHT","name":{"type":"PLAIN","value":"Test lamp"}}`},
			"POST", "/endpoint-simulators", "", `{"name":{"type":"PLAIN","value":"Test lamp"},"device_type":"LIGHT"}`},
		{"simulator delete", []string{"simulator", "delete", simID, "--yes", "--etag", "s1"},
			map[string]string{"DELETE /endpoint-simulators/" + simID: ``},
			"DELETE", "/endpoint-simulators/" + simID, "s1", ""},
	}
}

func tokenCases() []requestCase {
	return []requestCase{
		{"token create", []string{"token", "create", "--label", "ci", "--expires-in", "2h", "--scopes", "endpoint:read,group:read"},
			map[string]string{"POST /tokens": `{"id":"` + tokenID + `","etag":"t1","expires_at":"2026-12-24T00:00:00Z","token":"raw"}`},
			"POST", "/tokens", "", `{"purpose":"API","subject":"~self","label":"ci","expires_in":7200,"scope":"endpoint:read group:read"}`},
		{"token rename", []string{"token", "rename", tokenID, "nightly"},
			map[string]string{"GET /" + tokenID: `{"id":"` + tokenID + `","etag":"t1"}`, "POST /tokens": `{"id":"` + tokenID + `","etag":"t2"}`},
			"POST", "/tokens", "t1", `{"id":"` + tokenID + `","label":"nightly"}`},
		{"token revoke", []string{"token", "revoke", tokenID, "--yes"},
			map[string]string{"GET /" + tokenID: `{"id":"` + tokenID + `","etag":"t1"}`, "DELETE /" + tokenID: ``},
			"DELETE", "/" + tokenID, "t1", ""},
	}
}

func ruleCases() []requestCase {
	rule := `{"id":"` + ruleID + `","etag":"r1","owner":"` + self + `","resource":"` + lampID + `","operation":"port1/systems/zero/operations/endpoint-read","identity":"port1/principals/guest","effect":"ALLOW","conditions":[{"key":"AUTH_VARIANT","comparator":"EQUALS","value":"a"}]}`
	return []requestCase{
		{"rules create with a condition", []string{"rules", "create", "--resource", lampShort, "--operation", "endpoint-read", "--identity", "port1/principals/guest", "--conditions", "auth_variant=x", "--reason", "guest"},
			map[string]string{"POST /access-control-rules": rule},
			"POST", "/access-control-rules", "", `{"resource":"` + lampID + `","operation":"port1/systems/zero/operations/endpoint-read","identity":"port1/principals/guest","effect":"ALLOW","reason":"guest","conditions":[{"key":"port1/systems/zero/condition-keys/auth-variant","comparator":"EQUALS","value":"x"}]}`},
		{"rules update keeps the rest", []string{"rules", "update", ruleShort, "--identity", "port1/principals/other"},
			map[string]string{"GET /access-control-rules?id=" + strings.ReplaceAll(ruleID, "/", "%2F"): `{"results":[` + rule + `]}`, "POST /access-control-rules": rule},
			"POST", "/access-control-rules", "r1", `{"id":"` + ruleID + `","resource":"` + lampID + `","operation":"port1/systems/zero/operations/endpoint-read","identity":"port1/principals/other","effect":"ALLOW","conditions":[{"key":"AUTH_VARIANT","comparator":"EQUALS","value":"a"}]}`},
		{"rules check", []string{"rules", "check", "--identity", "port1/principals/guest", "--operation", "endpoint-read", "--resource", lampShort},
			map[string]string{"POST /access-control-rules/evaluate": `{"result":"DENY"}`},
			"POST", "/access-control-rules/evaluate", "", `{"requesterContext":{"requesterId":"port1/principals/guest"},"resourceContext":{"resourceId":"` + lampID + `"},"operation":"port1/systems/zero/operations/endpoint-read","entities":[{"id":"` + lampID + `","owner":"` + self + `","type":"endpoints"}]}`},
	}
}

func oauthAndSecretCases(t *testing.T) []requestCase {
	t.Helper()
	app := `{"id":"` + appID + `","clientId":"c","clientName":"App","etag":"o1","redirectUris":["https://a.example.com"],"policyUri":"https://p.example.com","requiresPkce":true,"createdAt":"2026-01-01T00:00:00Z"}`
	keyFile := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(keyFile, []byte("sk-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []requestCase{
		{"oauth-client update keeps the rest", []string{"oauth-client", "update", appID, "--name", "New", "--redirect-uris", ""},
			map[string]string{"GET /" + appID: app, "POST /oauth-clients": app},
			"POST", "/oauth-clients", "o1", `{"id":"` + appID + `","clientName":"New","redirectUris":[],"policyUri":"https://p.example.com","requiresPkce":true}`},
		{"oauth-client secret create", []string{"oauth-client", "secret", "create", appID},
			map[string]string{"POST /" + appID + "/secrets": `{"id":"k1","clientSecret":"shown-once"}`},
			"POST", "/" + appID + "/secrets", "", `{}`},
		{"oauth-client secret delete", []string{"oauth-client", "secret", "delete", appID, "k1", "--yes"},
			map[string]string{"GET /" + appID + "/secrets/k1": `{"id":"k1","etag":"k-etag"}`, "DELETE /" + appID + "/secrets/k1": ``},
			"DELETE", "/" + appID + "/secrets/k1", "k-etag", ""},
		{"secret create", []string{"secret", "create", "api_key", "--file", keyFile, "--endpoint-url", "https://api.example.com"},
			map[string]string{"POST /secrets": `{"id":"` + secretID + `","type":"API_KEY"}`},
			"POST", "/secrets", "", `{"secret":{"type":"API_KEY","apiKey":"sk-123","endpointUrl":"https://api.example.com"}}`},
		{"secret delete", []string{"secret", "delete", secretID, "--yes"},
			map[string]string{"GET /secrets?id=" + strings.ReplaceAll(secretID, "/", "%2F"): `{"results":[{"id":"` + secretID + `","type":"API_KEY","etag":"x1"}]}`, "DELETE /" + secretID: ``},
			"DELETE", "/" + secretID, "x1", ""},
	}
}

// TestResourceCommandsSendTheDocumentedRequest runs each changing command and checks the request it
// ends with: full IDs, the version read first, a key, and the whole body.
func TestResourceCommandsSendTheDocumentedRequest(t *testing.T) {
	for _, tc := range slices.Concat(endpointCases(), groupCases(), routeAndSimulatorCases(), tokenCases(), ruleCases(), droidCases(), oauthAndSecretCases(t)) {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeAPI{responses: tc.responses}
			if _, stderr, err := runCLI(t, fake, tc.args...); err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			last := fake.calls[len(fake.calls)-1]
			if last.method != tc.method || last.path != tc.path || last.etag != tc.etag {
				t.Fatalf("sent %s %s If-Match %q, want %s %s If-Match %q", last.method, last.path, last.etag, tc.method, tc.path, tc.etag)
			}
			if !sameJSON(t, last.body, tc.body) {
				t.Fatalf("sent body\n%s\nwant\n%s", last.body, tc.body)
			}
			if last.key == "" && !strings.HasSuffix(last.path, "/evaluate") {
				t.Fatal("a change must carry an Idempotency-Key")
			}
		})
	}
}

func TestDestructiveCommandsSendNothingWithoutYes(t *testing.T) {
	for _, args := range [][]string{
		{"endpoint", "delete", lampID}, {"endpoint", "merge", lampID, plugID}, {"group", "delete", roomID}, {"group", "merge", roomID, studyID},
		{"route", "delete", routeID}, {"simulator", "delete", simID}, {"token", "revoke", tokenID}, {"oauth-client", "delete", appID},
		{"oauth-client", "secret", "delete", appID, "k1"}, {"secret", "delete", secretID},
	} {
		fake := &fakeAPI{}
		_, _, err := runCLI(t, fake, args...)
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("%v: error %v, want one that names --yes", args, err)
		}
		if len(fake.calls) != 0 {
			t.Errorf("%v sent %v", args, fake.calls)
		}
	}
}

// byID is the query that matches two endpoints by ID.
func byID(first, second string) string {
	return `{"or":[{"match":{"key":"id","value":"` + first + `"}},{"match":{"key":"id","value":"` + second + `"}}]}`
}

func TestEndpointQueryBuildsTheQueryFromFlagsOrJSON(t *testing.T) {
	page := `{"results":[` + endpointJSON(lampID, "Lamp", "e1") + `],"paginationContext":{"nextToken":"n2"}}`
	power := `{"match":{"key":"interfaces","value":"port1/systems/zero/capability-interfaces/power"}}`
	inRoom := `{"match":{"key":"groupId","value":"` + roomID + `"}}`
	for _, tc := range []struct {
		args []string
		body string
	}{
		{nil, `{"query":{}}`},
		{[]string{"--type", "LIGHT"}, `{"query":{"match":{"key":"type","value":"LIGHT"}}}`},
		{[]string{"--interface", "power", "--group", roomShort, "--force", "--max-results", "5"},
			`{"query":{"and":[` + power + `,` + inRoom + `]},"expand":["interfaces.attributes"],"forceDeviceQuery":true,"paginationContext":{"maxResults":5}}`},
		{[]string{`{"or":[{"match":{"key":"interfaces","value":"power"}},{"not":{"match":{"key":"groupId","value":"` + roomShort + `"}}}]}`},
			`{"query":{"or":[` + power + `,{"not":` + inRoom + `}]}}`},
		{[]string{byID(lampShort, plugID), "--force"},
			`{"query":` + byID(lampID, plugID) + `,"expand":["interfaces.attributes"],"forceDeviceQuery":true}`},
	} {
		fake := &fakeAPI{responses: map[string]string{"POST /endpoint-query": page}}
		stdout, _, err := runCLI(t, fake, append([]string{"endpoint", "query", "--json"}, tc.args...)...)
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if !sameJSON(t, fake.calls[0].body, tc.body) {
			t.Errorf("%v sent %s, want %s", tc.args, fake.calls[0].body, tc.body)
		}
		if !strings.Contains(stdout, `"short_id": "`+lampShort+`"`) || !strings.Contains(stdout, `"next_token": "n2"`) {
			t.Errorf("output %s", stdout)
		}
	}
}

func TestEndpointQuerySaysWhatCouldNotBeRead(t *testing.T) {
	attribute := func(name, rest string) string {
		return `{"namespace":"port1/systems/zero/capability-interfaces/` + name + `","name":"` + name + `","autoUpdateFrequency":"NONE","retrievability":"RETRIEVABLE",` + rest + `}`
	}
	withState := func(endpoint, attributes string) string {
		return strings.TrimSuffix(endpoint, "}") + `,"attributes":[` + attributes + `]}`
	}
	page := `{"results":[` +
		withState(endpointJSON(lampID, "Lamp", "e1"), attribute("power", `"value":{"value":"ON"}`)) + `,` +
		withState(endpointJSON(plugID, "Plug", "e2"), attribute("power", `"error":{"code":"ENDPOINT_UNREACHABLE","family":"ENDPOINT_NOT_FOUND","message":"The plug is gone."}`)) +
		`],"errors":[{"code":"PROVIDER_UNAVAILABLE","family":"PROVIDER","message":"Hue did not answer.","location":"endpoints/` + plugID + `"}]}`

	run := func(args ...string) (string, string) {
		t.Helper()
		fake := &fakeAPI{responses: map[string]string{"POST /endpoint-query": page}}
		stdout, stderr, err := runCLI(t, fake, append([]string{"endpoint", "query", byID(lampShort, plugID), "--force"}, args...)...)
		if err != nil {
			t.Fatalf("one unreadable device failed the batch: %v", err)
		}
		return stdout, stderr
	}

	stdout, _ := run("--json")
	var document struct {
		Endpoints []struct {
			State       map[string]any               `json:"state"`
			StateErrors map[string]map[string]string `json:"state_errors"`
		} `json:"endpoints"`
		Errors []map[string]string `json:"errors"`
	}
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		t.Fatalf("%v in %s", err, stdout)
	}
	if lamp := document.Endpoints[0]; lamp.State["power"] != "ON" || len(lamp.StateErrors) != 0 {
		t.Errorf("lamp %+v, want its power and no error", lamp)
	}
	if plug := document.Endpoints[1]; len(plug.State) != 0 || plug.StateErrors["power"]["code"] != "ENDPOINT_UNREACHABLE" {
		t.Errorf("plug %+v, want no state and why", plug)
	}
	if len(document.Errors) != 1 || document.Errors[0]["location"] != "endpoints/"+plugID || document.Errors[0]["code"] != "PROVIDER_UNAVAILABLE" {
		t.Errorf("errors %v, want the failed live read", document.Errors)
	}

	stdout, _ = run()
	if !strings.Contains(stdout, "power: The plug is gone. (ENDPOINT_UNREACHABLE)") {
		t.Errorf("output does not say why the plug has no state:\n%s", stdout)
	}
}

func TestEndpointQueryRefusesAnUnclearQuery(t *testing.T) {
	for _, args := range [][]string{
		{lampID}, {lampID, plugID},
		{`{"match":{"key":"type","value":"LIGHT"}}`, "--type", "LIGHT"}, {`{"mach":{}}`}, {"lights"}, {"--group", "g/short"}, {"--max-results", "-1"},
	} {
		fake := &fakeAPI{}
		if _, _, err := runCLI(t, fake, append([]string{"endpoint", "query"}, args...)...); err == nil || len(fake.calls) != 0 {
			t.Errorf("%v: err %v, calls %v", args, err, fake.calls)
		}
	}
}

func TestMessagesTakeShortIDsAndQueriesOfThem(t *testing.T) {
	request := `{"id":"req","status":"QUEUED","deadline":"2026-12-24T00:00:00Z","syncDeadlineSeconds":30,"results":[],"errors":[]}`
	for _, tc := range []struct {
		args   []string
		target string
	}{
		{[]string{"message", "power/turn-on", lampShort}, `"id":"` + lampID + `"`},
		{[]string{"message", "query", "power/turn-on", `{"match":{"key":"groupId","value":"` + roomShort + `"}}`}, `"value":"` + roomID + `"`},
	} {
		fake := &fakeAPI{responses: map[string]string{"POST /message-requests": request}}
		if _, stderr, err := runCLI(t, fake, tc.args...); err != nil {
			t.Fatalf("%v: %v\n%s", tc.args, err, stderr)
		}
		if body := fake.calls[len(fake.calls)-1].body; !strings.Contains(body, tc.target) {
			t.Errorf("%v sent %s, want %s", tc.args, body, tc.target)
		}
	}
}

func TestListsSendTheirFiltersAndPrintThePage(t *testing.T) {
	escaped := func(id string) string { return strings.ReplaceAll(id, "/", "%2F") }
	for _, tc := range []struct {
		args []string
		path string
		key  string
	}{
		{[]string{"route", "list", "--max-results", "2"}, "/routes?maxResults=2", "routes"},
		{[]string{"relationship", "list", "--group", roomShort, "--type", "MEMBER_OF"}, "/relationships?groupId=" + escaped(roomID) + "&type=MEMBER_OF", "relationships"},
		{[]string{"simulator", "list", "--next-token", "n"}, "/endpoint-simulators?nextToken=n", "simulators"},
		{[]string{"token", "list"}, "/tokens", "tokens"},
		{[]string{"oauth-client", "list"}, "/oauth-clients", "oauthClients"},
		{[]string{"oauth-client", "secret", "list", appID}, "/" + appID + "/secrets", "secrets"},
		{[]string{"secret", "list"}, "/secrets", "secrets"},
		{[]string{"rules", "list", "--operation", "endpoint-read"}, "/access-control-rules?operation=" + escaped("port1/systems/zero/operations/endpoint-read"), "rules"},
		{[]string{"rules", "audit", "--rule", ruleShort, "--since", "2026-01-31T00:00:00Z"}, "/access-control-rule-audit-entries?ruleId=" + escaped(ruleID) + "&since=2026-01-31T00%3A00%3A00Z", "entries"},
	} {
		fake := &fakeAPI{responses: map[string]string{"GET " + tc.path: `{"results":[],"paginationContext":{"nextToken":"more"}}`}}
		stdout, _, err := runCLI(t, fake, append(tc.args, "--json")...)
		if err != nil {
			t.Errorf("%v: %v (sent %v)", tc.args, err, fake.calls)
			continue
		}
		var page map[string]any
		if err := json.Unmarshal([]byte(stdout), &page); err != nil {
			t.Fatalf("%v printed %q", tc.args, stdout)
		}
		if items, ok := page[tc.key].([]any); !ok || len(items) != 0 || page["next_token"] != "more" {
			t.Errorf("%v printed %s", tc.args, stdout)
		}
	}
}

func TestAnEmptyAccountPrintsTheFirstSteps(t *testing.T) {
	const firstStep = `port simulator create "Desk lamp" LIGHT`
	for _, tc := range []struct {
		name  string
		args  []string
		query string
		page  string
		guide bool
	}{
		{"whole account", nil, "owner=~caller", `{"results":[]}`, true},
		{"page size is no filter", []string{"--max-results", "5"}, "maxResults=5&owner=~caller", `{"results":[]}`, true},
		{"type filter", []string{"--type", "camera"}, "owner=~caller&type=camera", `{"results":[]}`, false},
		{"later page", []string{"--next-token", "n"}, "nextToken=n&owner=~caller", `{"results":[]}`, false},
		{"empty page before more", nil, "owner=~caller", `{"results":[],"paginationContext":{"nextToken":"more"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeAPI{responses: map[string]string{"GET /endpoints?" + tc.query: tc.page}}
			stdout, _, err := runCLI(t, fake, append([]string{"endpoint", "list"}, tc.args...)...)
			if err != nil {
				t.Fatalf("%v (sent %v)", err, fake.calls)
			}
			guided := strings.Contains(stdout, firstStep) && strings.Contains(stdout, "https://portoperatingsystem.com/plugins/")
			if guided != tc.guide || strings.Contains(stdout, "No endpoints found.") == tc.guide {
				t.Errorf("first steps wanted: %v, printed:\n%s", tc.guide, stdout)
			}
		})
	}

	fake := &fakeAPI{responses: map[string]string{"GET /endpoints?owner=~caller": `{"results":[]}`}}
	stdout, _, err := runCLI(t, fake, "endpoint", "list", "--json")
	if err != nil || !sameJSON(t, stdout, `{"endpoints":[]}`) {
		t.Errorf("err %v, JSON output %s", err, stdout)
	}
}

func TestSimulatorCreatePrintsTheTurnOnCommandForPoweredDevices(t *testing.T) {
	for deviceType, want := range map[string]bool{"LIGHT": true, "PLUG": true, "VACUUM": true, "SENSOR": true, "LOCK": false} {
		fake := &fakeAPI{responses: map[string]string{
			"POST /endpoint-simulators": `{"id":"` + simID + `","etag":"s1","device_type":"` + deviceType + `","name":{"type":"PLAIN","value":"Test"},"associatedEndpointId":"` + lampID + `"}`,
		}}
		stdout, _, err := runCLI(t, fake, "simulator", "create", "Test", deviceType)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(stdout, "Turn it on: port message turn-on "+lampShort+"\n"); got != want {
			t.Errorf("%s: turn-on command printed: %v, want %v\n%s", deviceType, got, want, stdout)
		}
	}
}

func TestADryRunSaysNothingChanged(t *testing.T) {
	fake := &fakeAPI{responses: map[string]string{groupRead(roomID): groupPage(roomID, "g3"), "POST /endpoint-groups-manage": batchOK}}
	stdout, _, err := runCLI(t, fake, "group", "delete", roomID, "--dry-run")
	if err != nil || !strings.Contains(stdout, "nothing was changed") || !strings.Contains(fake.calls[len(fake.calls)-1].body, `"validateOnly":true`) {
		t.Fatalf("err %v, output %s", err, stdout)
	}
}

func TestAFailedGroupBatchIsAnError(t *testing.T) {
	fake := &fakeAPI{responses: map[string]string{
		groupRead(roomID):              groupPage(roomID, "g3"),
		"POST /endpoint-groups-manage": `{"status":"FAILED","results":[],"errors":[{"requestId":"change-group","code":"CONFLICT","family":"CLIENT_ERROR","status":409,"message":"stale"}]}`,
	}}
	stdout, _, err := runCLI(t, fake, "group", "rename", roomID, "Study")
	if err == nil || !strings.Contains(stdout, "stale") {
		t.Fatalf("err %v, output %s", err, stdout)
	}
}

func TestSecretValuesStayOutOfVerboseLogs(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(keyFile, []byte("sk-very-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeAPI{responses: map[string]string{"POST /secrets": `{"id":"` + secretID + `","type":"API_KEY"}`}}
	stdout, stderr, err := runCLI(t, fake, "secret", "create", "API_KEY", "--file", keyFile, "--verbose")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout+stderr, "sk-very-secret") {
		t.Fatalf("the value was printed: %s%s", stdout, stderr)
	}
}
