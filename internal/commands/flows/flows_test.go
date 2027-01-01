package flows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	flowID   = "port1/principals/a/flows/f"
	flowPath = "/" + flowID
	agentID  = "port1/principals/a/agents/g"
	flowDoc  = `{"id":"` + flowID + `","etag":"1","enabled":true,"name":{"type":"PLAIN","value":"Receptionist"},"nodes":[]}`
)

// answer is one scripted answer: a JSON document or an error.
type answer struct {
	body string
	err  error
}

type sent struct{ path, body, etag, key string }

// scripted answers each path with its next answer, and repeats the last one.
type scripted struct {
	client.Client
	client.ResourcesClient
	answers map[string][]answer
	writes  []sent
}

func (s *scripted) Resources() client.ResourcesClient { return s }
func (s *scripted) Endpoints() client.EndpointsClient { return noEndpoints{} }

func (s *scripted) FullID(_ context.Context, ref string) (string, error) { return ref, nil }

func (s *scripted) next(call string, out any) error {
	left := s.answers[call]
	if len(left) == 0 {
		return &client.APIError{StatusCode: http.StatusNotFound, Err: errors.New("no answer for " + call)}
	}
	if len(left) > 1 {
		s.answers[call] = left[1:]
	}
	if left[0].err != nil {
		return left[0].err
	}
	return json.Unmarshal([]byte(left[0].body), out)
}

func (s *scripted) Read(_ context.Context, path string, _ url.Values, out any) error {
	return s.next("GET "+path, out)
}

func (s *scripted) Write(_ context.Context, path string, body any, options client.WriteOptions, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	s.writes = append(s.writes, sent{path, string(raw), options.Etag, options.IdempotencyKey})
	return s.next("POST "+path, out)
}

type noEndpoints struct{ client.EndpointsClient }

func (noEndpoints) GetByIDWithExpand(context.Context, string, string, bool) (*api.EndpointQueryResponse, error) {
	return nil, errors.New("unavailable")
}

type text struct{ out strings.Builder }

func (f *text) Print(data any) error   { f.out.WriteString(data.(string)); return nil }
func (f *text) PrintError(error) error { return nil }
func (f *text) IsJSON() bool           { return false }
func (f *text) IsQuiet() bool          { return false }

func setup(answers map[string][]answer) (*Command, *scripted, *text) {
	fake, out := &scripted{answers: answers}, &text{}
	command := NewCommand(fake, out)
	command.repeatEvery = time.Millisecond
	command.timezone = func() (string, error) { return "Asia/Tokyo", nil }
	return command, fake, out
}

func refusal(status int) answer {
	return answer{err: &client.APIError{StatusCode: status, Err: errors.New(http.StatusText(status))}}
}

func TestAnUnansweredSaveIsRepeatedUnderOneKey(t *testing.T) {
	lost := answer{err: errors.New("connection reset")}
	command, fake, _ := setup(map[string][]answer{"GET " + flowPath: {{body: flowDoc}}, "POST /flows": {lost, refusal(http.StatusBadGateway), {body: flowDoc}}})
	if err := command.Switch(t.Context(), SwitchParams{ID: flowID, IdempotencyKey: "mine"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.writes) != 3 || fake.writes[0].key != "mine" || fake.writes[2] != fake.writes[0] {
		t.Fatalf("sent %v", fake.writes)
	}
	command, _, _ = setup(map[string][]answer{"GET " + flowPath: {{body: flowDoc}}, "POST /flows": {lost}})
	err := command.Switch(t.Context(), SwitchParams{ID: flowID})
	if exitcode.Code(err) != exitcode.ExitFailure || !strings.Contains(err.Error(), "no answer says whether the flow was saved") {
		t.Fatalf("error %v", err)
	}
}

func TestAFlowThatSomebodyElseSavedIsReadAgainOnce(t *testing.T) {
	newer := strings.Replace(flowDoc, `"etag":"1"`, `"etag":"2"`, 1)
	reads := []answer{{body: flowDoc}, {body: newer}}
	command, fake, _ := setup(map[string][]answer{"GET " + flowPath: reads, "POST /flows": {refusal(http.StatusPreconditionFailed), {body: newer}}})
	if err := command.Switch(t.Context(), SwitchParams{ID: flowID, IdempotencyKey: "mine"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.writes) != 2 || fake.writes[1].etag != "2" || fake.writes[1].key == "mine" {
		t.Fatalf("sent %v", fake.writes)
	}
	command, fake, _ = setup(map[string][]answer{"GET " + flowPath: reads, "POST /flows": {refusal(http.StatusPreconditionFailed)}})
	if err := command.Switch(t.Context(), SwitchParams{ID: flowID}); exitcode.Code(err) != exitcode.ExitInvalid || len(fake.writes) != 2 {
		t.Fatalf("error %v, sent %v", err, fake.writes)
	}
}

func TestNotSignedInOrNotEnabledExitsWith3(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		command, fake, _ := setup(map[string][]answer{"GET /" + agentID: {refusal(status)}})
		err := command.Create(t.Context(), CreateParams{Name: "Door", Cron: "0 8 * * *", On: "port1/principals/a/endpoints/e", Tell: "Hello", RunDroid: agentID, Cooldown: "5m"})
		if exitcode.Code(err) != exitcode.ExitAuth || len(fake.writes) != 0 {
			t.Errorf("%d: error %v, sent %v", status, err, fake.writes)
		}
	}
}

func TestAScheduleUsesTheZoneOfTheComputer(t *testing.T) {
	command, fake, _ := setup(map[string][]answer{"GET /" + agentID: {{body: `{"modelRuntime":"SKYDIVE"}`}}, "POST /flows": {{body: flowDoc}}})
	if err := command.Create(t.Context(), CreateParams{Name: "Door", Cron: "0 8 * * *", On: "port1/principals/a/endpoints/e", Tell: "Hello", RunDroid: agentID, Cooldown: "5m"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.writes) != 1 || !strings.Contains(fake.writes[0].body, `"timezone":"Asia/Tokyo"`) {
		t.Fatalf("sent %v", fake.writes)
	}
}

func TestRunsSayWhatEachOneDid(t *testing.T) {
	defer func(zone *time.Location) { time.Local = zone }(time.Local)
	time.Local = time.UTC
	run := func(id, rest string) string {
		return `{"id":"port1/principals/a/flow-runs/` + id + `","startTime":"2026-12-29T15:20:03Z",` + rest + `}`
	}
	message := func(name, body string) string {
		return `{"id":"m","target":{},"message":{"header":{"namespace":"port1/systems/zero/capability-interfaces/agent-session","name":"` + name + `","version":"1.0"},"body":` + body + `}}`
	}
	command, _, out := setup(map[string][]answer{
		"GET " + flowPath + "/runs": {{body: `{"results":[` + strings.Join([]string{
			run("two", `"status":"COMPLETED"`), run("broken", `"status":"FAILED","error":"step \"droid\": the droid was deleted"`), run("other", `"status":"RUNNING"`),
		}, ",") + `]}`}},
		"GET " + flowPath + "/runs/two/messages":    {{body: `{"results":[` + message("started", `{"sessionId":"s"}`) + `,` + message("skipped", `{"reason":"LATE"}`) + `]}`}},
		"GET " + flowPath + "/runs/broken/messages": {{body: `{"results":[]}`}},
		"GET " + flowPath + "/runs/other/messages":  {{body: `{}`}},
	})
	if err := command.Runs(t.Context(), flowID, resource.PageParams{}); err != nil {
		t.Fatal(err)
	}
	const at = "2026-12-29 15:20:03  "
	want := at + "started  s\n" + at + "skipped  LATE\n" + at + `failed   step "droid": the droid was deleted` + "\n" + at + "running\n"
	if out.out.String() != want {
		t.Errorf("printed\n%s\nwant\n%s", out.out.String(), want)
	}
}

func TestRunWaitsForTheEnd(t *testing.T) {
	const run = flowPath + "/runs/r"
	page := func(status string) answer {
		return answer{body: `{"results":[{"id":"runs/r","status":"` + status + `","startTime":"2026-12-29T15:20:03Z"}]}`}
	}
	flow := `{"id":"` + flowID + `","enabled":true,"name":{"type":"PLAIN","value":"Evening"},"nodes":[{"type":"message-source","properties":{"query":{"and":[` +
		`{"match":{"key":"header.namespace","value":"n"}},{"match":{"key":"header.name","value":"m"}}]}}}]}`
	body := "{}"
	for name, tc := range map[string]struct {
		pages    []answer
		ended    answer
		watchFor time.Duration
		printed  string
		notice   string
	}{
		"ends later":           {[]answer{page("RUNNING"), page("RUNNING"), page("COMPLETED")}, answer{body: "{}"}, time.Minute, "completed", ""},
		"was over already":     {[]answer{page("COMPLETED")}, refusal(http.StatusConflict), time.Minute, "completed", ""},
		"goes on for too long": {[]answer{page("RUNNING")}, answer{body: "{}"}, 0, "running", "port flows runs " + flowID},
		"refuses to end":       {[]answer{page("RUNNING")}, refusal(http.StatusBadRequest), 0, "running", "its run stays open"},
	} {
		command, _, out := setup(map[string][]answer{
			"GET " + flowPath: {{body: flow}}, "POST " + flowPath + "/runs": {{body: `{"id":"runs/r","status":"RUNNING"}`}},
			"POST " + run + "/messages": {tc.ended}, "GET " + flowPath + "/runs": tc.pages, "GET " + run + "/messages": {{body: `{}`}},
		})
		command.watchFor = tc.watchFor
		var notices strings.Builder
		if err := command.Run(t.Context(), RunParams{ID: flowID, Body: &body, Notices: &notices}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !strings.Contains(out.out.String(), tc.printed) || !strings.Contains(notices.String(), tc.notice) || (tc.notice == "") != (notices.Len() == 0) {
			t.Errorf("%s: printed %q, noticed %q", name, out.out.String(), notices.String())
		}
	}
}

func TestDurations(t *testing.T) {
	for iso, short := range map[string]string{"PT3M": "3m", "PT24H": "24h", "PT1M30S": "1m30s", "PT0S": "0s", "PT1H0M5S": "1h0m5s"} {
		d, err := parseISODuration(iso)
		if err != nil || shortDuration(d) != short || isoDuration(d) != iso {
			t.Errorf("%s: %v %s %s", iso, err, shortDuration(d), isoDuration(d))
		}
	}
	if d, err := parseISODuration("P1DT1H"); err != nil || d != 25*time.Hour {
		t.Errorf("P1DT1H: %v %v", d, err)
	}
	for _, wrong := range []string{"", "P", "PT", "P1DT", "5m", "PT1.5S"} {
		if _, err := parseISODuration(wrong); err == nil {
			t.Errorf("%q was accepted", wrong)
		}
	}
}

func TestTheComputersTimezone(t *testing.T) {
	for value, want := range map[string]string{"": "UTC", "Europe/Paris": "Europe/Paris", ":Asia/Tokyo": "Asia/Tokyo"} {
		t.Setenv("TZ", value)
		if got, err := computerTimezone(); err != nil || got != want {
			t.Errorf("TZ=%q: %q %v", value, got, err)
		}
	}
}
