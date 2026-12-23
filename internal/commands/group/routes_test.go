package group

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/flags"
)

const (
	staleRouteID   = "port1/principals/p1/endpoint-group-routes/kitchen"
	staleRoutePath = "/port1/principals/p1/group-routes/kitchen"
	kitchenGroupID = "port1/principals/p1/endpoint-groups/kitchen"
)

// newGroupRoutesHarness runs a GroupCommand through the real API client against handler.
func newGroupRoutesHarness(t *testing.T, json bool, handler http.HandlerFunc) (*GroupCommand, *commandtest.RecordingFormatter) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	for _, name := range []string{config.EnvAPIBaseURL, config.EnvAuthBaseURL, config.EnvBrowserAuthorizationBaseURL} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	provider := config.NewManagerProvider(&flags.GlobalFlags{ConfigDirPath: t.TempDir()})
	manager, err := provider.GetManager()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveConfig(&config.Config{APIBaseURL: server.URL}); err != nil {
		t.Fatal(err)
	}
	client := apiclient.NewClient(provider, &commandtest.SignedInAuth{}, commandtest.NewLogger(), server.Client())
	formatter := &commandtest.RecordingFormatter{JSON: json}
	return NewGroupCommand(client, formatter), formatter
}

func writeJSON(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

const kitchenRouteJSON = `{"id":"` + staleRouteID + `","etag":"\"3\"","name":"Kitchen","associatedGroupId":"` + kitchenGroupID + `",
"associatedPluginId":"port1/systems/zero/plugins/hue","associatedPluginRouteId":"room-1",
"associatedAuthLinkId":"port1/principals/p1/auth-links/dead","ownerId":"port1/principals/p1","enablement":"ENABLED","interfaces":[]}`

func TestGroupRoutesListSendsFiltersAndPrintsEveryField(t *testing.T) {
	cmd, formatter := newGroupRoutesHarness(t, false, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/group-routes" || q.Get("owner") != "~caller" || q.Get("maxResults") != "2" || q.Get("nextToken") != "t1" || q.Get("expand") != "a,b" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		orphan := `{"id":"port1/principals/p1/endpoint-group-routes/map","etag":"\"1\"","associatedPluginId":"port1/systems/zero/plugins/roborock","associatedPluginRouteId":"map","associatedAuthLinkId":"port1/principals/p1/auth-links/old","ownerId":"port1/principals/p1","enablement":"DISABLED","interfaces":[]}`
		writeJSON(t, w, `{"results":[`+kitchenRouteJSON+`,`+orphan+`],"paginationContext":{"nextToken":"t2"}}`)
	})
	owner, max, next := "~caller", 2, "t1"
	if err := cmd.ListRoutes(t.Context(), GroupRouteListParams{Owner: &owner, MaxResults: &max, NextToken: &next, Expand: []string{"a", "b"}}); err != nil {
		t.Fatal(err)
	}
	text := formatter.Printed[0].(string)
	for _, want := range []string{
		"Kitchen  ENABLED", "id:         " + staleRouteID, "group:      " + kitchenGroupID,
		"plugin:     port1/systems/zero/plugins/hue", "auth link:  port1/principals/p1/auth-links/dead", `etag:       "3"`,
		"(unnamed)  DISABLED", "group:      none (orphaned)", "--next-token t2",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

func TestGroupRoutesListJSONIsTheAPIRoutes(t *testing.T) {
	cmd, formatter := newGroupRoutesHarness(t, true, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("query %q, want none", r.URL.RawQuery)
		}
		writeJSON(t, w, `{"results":[`+kitchenRouteJSON+`]}`)
	})
	if err := cmd.ListRoutes(t.Context(), GroupRouteListParams{}); err != nil {
		t.Fatal(err)
	}
	result := formatter.Printed[0].(GroupRouteListResult)
	if len(result.GroupRoutes) != 1 || result.GroupRoutes[0].AssociatedAuthLinkId != "port1/principals/p1/auth-links/dead" || result.NextToken != nil {
		t.Fatalf("result %+v", result)
	}
}

// manageCall records the one POST /endpoint-groups-manage a test expects.
type manageCall struct {
	key       string
	operation map[string]interface{}
}

func manageHandler(t *testing.T, call *manageCall, response string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/endpoint-groups-manage" || r.Header.Get("If-Match") != "" {
			t.Errorf("manage request %s %s", r.Method, r.URL)
		}
		call.key = r.Header.Get("Idempotency-Key")
		var body struct {
			Operations   []map[string]interface{} `json:"operations"`
			ValidateOnly *bool                    `json:"validateOnly"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Operations) != 1 || body.ValidateOnly != nil {
			t.Errorf("body %+v err %v", body, err)
		} else {
			call.operation = body.Operations[0]
		}
		writeJSON(t, w, response)
	}
}

const committed = `{"status":"COMMITTED","errors":[],"results":[{"requestId":"set-group-route-enablement","operation":"SET_GROUP_ROUTE_ENABLEMENT","status":"APPLIED","providerDispatches":[],"group":{"groupId":"` + kitchenGroupID + `","etag":"\"9\""}}]}`

func TestGroupRoutesDisableReadsBothEtagsAndSendsOneOperation(t *testing.T) {
	call := &manageCall{}
	manage := manageHandler(t, call, committed)
	cmd, formatter := newGroupRoutesHarness(t, false, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == staleRoutePath:
			writeJSON(t, w, kitchenRouteJSON)
		case r.Method == http.MethodGet && r.URL.Path == "/endpoint-groups" && r.URL.Query().Get("id") == kitchenGroupID:
			writeJSON(t, w, `{"results":[{"id":"`+kitchenGroupID+`","etag":"\"8\"","name":{"type":"PLAIN","value":"Kitchen"},"ownerId":"p","enablement":"ENABLED","interfaces":[]}]}`)
		default:
			manage(w, r)
		}
	})
	if err := cmd.SetRouteEnablement(t.Context(), GroupRouteEnablementParams{GroupRouteID: staleRouteID, Enablement: api.EnablementDISABLED}); err != nil {
		t.Fatal(err)
	}
	if call.key == "" {
		t.Fatal("no Idempotency-Key")
	}
	want := map[string]interface{}{
		"requestId": "set-group-route-enablement", "operation": "SET_GROUP_ROUTE_ENABLEMENT", "groupRouteId": staleRouteID,
		"etag": `"3"`, "groupEtag": `"8"`, "enablement": "DISABLED", "providerSync": "PORTOS_ONLY",
	}
	if len(call.operation) != len(want) {
		t.Fatalf("operation %v", call.operation)
	}
	for k, v := range want {
		if call.operation[k] != v {
			t.Errorf("operation[%s] = %v, want %v", k, call.operation[k], v)
		}
	}
	text := formatter.Printed[0].(string)
	if !strings.Contains(text, "Batch COMMITTED") || !strings.Contains(text, "set-group-route-enablement  SET_GROUP_ROUTE_ENABLEMENT  APPLIED  group "+kitchenGroupID+` etag "9"`) {
		t.Fatalf("text %q", text)
	}
}

func TestGroupRoutesEnableWithBothEtagsReadsNothing(t *testing.T) {
	call := &manageCall{}
	manage := manageHandler(t, call, committed)
	cmd, formatter := newGroupRoutesHarness(t, true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			t.Errorf("unexpected read %s", r.URL)
		}
		manage(w, r)
	})
	err := cmd.SetRouteEnablement(t.Context(), GroupRouteEnablementParams{GroupRouteID: staleRouteID, Enablement: api.EnablementENABLED, Etag: `"5"`, GroupEtag: `"6"`, IdempotencyKey: "retry-1"})
	if err != nil {
		t.Fatal(err)
	}
	if call.key != "retry-1" || call.operation["etag"] != `"5"` || call.operation["groupEtag"] != `"6"` || call.operation["enablement"] != "ENABLED" {
		t.Fatalf("key %q operation %v", call.key, call.operation)
	}
	if response := formatter.Printed[0].(*api.EndpointGroupsManageResponse); response.Status != api.BatchResponseStatusCommitted {
		t.Fatalf("printed %+v", response)
	}
}

func TestGroupRoutesDisableOrphanSendsNoGroupEtag(t *testing.T) {
	call := &manageCall{}
	manage := manageHandler(t, call, `{"status":"COMMITTED","errors":[],"results":[{"requestId":"set-group-route-enablement","operation":"SET_GROUP_ROUTE_ENABLEMENT","status":"APPLIED","providerDispatches":[]}]}`)
	cmd, _ := newGroupRoutesHarness(t, false, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == staleRoutePath:
			writeJSON(t, w, strings.Replace(kitchenRouteJSON, `"associatedGroupId":"`+kitchenGroupID+`",`, "", 1))
		case r.Method == http.MethodGet:
			t.Errorf("unexpected read %s", r.URL)
		default:
			manage(w, r)
		}
	})
	if err := cmd.SetRouteEnablement(t.Context(), GroupRouteEnablementParams{GroupRouteID: staleRouteID, Enablement: api.EnablementDISABLED}); err != nil {
		t.Fatal(err)
	}
	if _, ok := call.operation["groupEtag"]; ok || call.operation["etag"] != `"3"` {
		t.Fatalf("operation %v", call.operation)
	}
}

func TestGroupRoutesFailedBatchPrintsItsErrorsAndFails(t *testing.T) {
	call := &manageCall{}
	failed := `{"status":"FAILED","results":[],"errors":[{"requestId":"set-group-route-enablement","code":"PRECONDITION_FAILED","family":"PRECONDITION_FAILED","message":"the group changed","status":412}]}`
	cmd, formatter := newGroupRoutesHarness(t, false, manageHandler(t, call, failed))
	err := cmd.SetRouteEnablement(t.Context(), GroupRouteEnablementParams{GroupRouteID: staleRouteID, Enablement: api.EnablementDISABLED, Etag: `"3"`, GroupEtag: `"7"`})
	if err == nil || !strings.Contains(err.Error(), "FAILED") {
		t.Fatalf("err %v", err)
	}
	text := formatter.Printed[0].(string)
	if !strings.Contains(text, "Batch FAILED") || !strings.Contains(text, "error PRECONDITION_FAILED (412): the group changed") {
		t.Fatalf("text %q", text)
	}
}

func TestGroupRoutesDeleteWithoutYesSendsNothing(t *testing.T) {
	cmd, _ := newGroupRoutesHarness(t, false, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
	})
	err := cmd.DeleteRoute(t.Context(), GroupRouteDeleteParams{GroupRouteID: staleRouteID})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err %v", err)
	}
}

func TestGroupRoutesDeleteReadsTheEtagAndDeletes(t *testing.T) {
	var deleted bool
	cmd, formatter := newGroupRoutesHarness(t, false, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path != staleRoutePath {
				t.Errorf("read %s", r.URL)
			}
			writeJSON(t, w, kitchenRouteJSON)
		case http.MethodDelete:
			body, _ := io.ReadAll(r.Body)
			if r.URL.Path != staleRoutePath || r.Header.Get("If-Match") != `"3"` || r.Header.Get("Idempotency-Key") == "" || len(body) != 0 {
				t.Errorf("delete %s if-match %q key %q body %q", r.URL, r.Header.Get("If-Match"), r.Header.Get("Idempotency-Key"), body)
			}
			deleted = true
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	if err := cmd.DeleteRoute(t.Context(), GroupRouteDeleteParams{GroupRouteID: staleRouteID, Yes: true}); err != nil {
		t.Fatal(err)
	}
	if !deleted || formatter.Printed[0] != "Deleted group route "+staleRouteID+".\n" {
		t.Fatalf("deleted %v printed %v", deleted, formatter.Printed)
	}
}

func TestGroupRoutesDeleteWithEtagSkipsTheRead(t *testing.T) {
	cmd, formatter := newGroupRoutesHarness(t, true, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.Header.Get("If-Match") != `"4"` || r.Header.Get("Idempotency-Key") != "del-1" {
			t.Errorf("request %s %s if-match %q key %q", r.Method, r.URL, r.Header.Get("If-Match"), r.Header.Get("Idempotency-Key"))
		}
	})
	if err := cmd.DeleteRoute(t.Context(), GroupRouteDeleteParams{GroupRouteID: staleRouteID, Yes: true, Etag: `"4"`, IdempotencyKey: "del-1"}); err != nil {
		t.Fatal(err)
	}
	if result := formatter.Printed[0].(GroupRouteDeleteResult); result.DeletedGroupRouteID != staleRouteID {
		t.Fatalf("result %+v", result)
	}
}

func TestGroupRoutesRejectAMalformedRouteIDBeforeSending(t *testing.T) {
	cmd, _ := newGroupRoutesHarness(t, false, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
	})
	for _, id := range []string{kitchenGroupID, "kitchen", "port1/principals/p1/endpoint-group-routes/"} {
		if err := cmd.DeleteRoute(t.Context(), GroupRouteDeleteParams{GroupRouteID: id, Yes: true}); err == nil {
			t.Errorf("%q: no error", id)
		}
		if err := cmd.SetRouteEnablement(t.Context(), GroupRouteEnablementParams{GroupRouteID: id, Enablement: api.EnablementDISABLED, Etag: `"1"`}); err == nil {
			t.Errorf("%q: no error", id)
		}
	}
}
