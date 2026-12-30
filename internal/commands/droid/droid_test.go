package droid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	owner     = "port1/principals/01900000-0000-7000-8000-0000000000aa"
	device    = owner + "/endpoints/01900000-0000-7000-8000-000000000001"
	agentID   = owner + "/agents/01900000-0000-7000-8000-000000000020"
	sessionID = owner + "/agent-sessions/01900000-0000-7000-8000-000000000021"
	otherID   = owner + "/agent-sessions/01900000-0000-7000-8000-000000000022"
)

// step is one scripted answer: a JSON document or an error.
type step struct {
	body string
	err  error
}

type sent struct{ method, path, body, key string }

// fakeAPI answers each request with the next step and records it.
type fakeAPI struct {
	apiclient.Client
	apiclient.ResourcesClient
	t     *testing.T
	steps []step
	sent  []sent
}

func (f *fakeAPI) Resources() apiclient.ResourcesClient { return f }

func (f *fakeAPI) FullID(_ context.Context, ref string) (string, error) { return ref, nil }

func (f *fakeAPI) answer(call sent, out any) error {
	f.sent = append(f.sent, call)
	if len(f.steps) == 0 {
		f.t.Fatalf("unexpected request %+v", call)
	}
	next := f.steps[0]
	f.steps = f.steps[1:]
	if next.err != nil {
		return next.err
	}
	return json.Unmarshal([]byte(next.body), out)
}

func (f *fakeAPI) Read(_ context.Context, path string, query url.Values, out any) error {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return f.answer(sent{method: "GET", path: path}, out)
}

func (f *fakeAPI) Write(_ context.Context, path string, body any, options apiclient.WriteOptions, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.answer(sent{"POST", path, string(raw), options.IdempotencyKey}, out)
}

type textFormatter struct{ out strings.Builder }

func (f *textFormatter) Print(data any) error   { f.out.WriteString(data.(string)); return nil }
func (f *textFormatter) PrintError(error) error { return nil }
func (f *textFormatter) IsJSON() bool           { return false }
func (f *textFormatter) IsQuiet() bool          { return false }

func setup(t *testing.T, steps ...step) (*DroidCommand, *fakeAPI, *textFormatter) {
	t.Helper()
	fake, formatter := &fakeAPI{t: t, steps: steps}, &textFormatter{}
	command := NewDroidCommand(fake, formatter)
	command.pollEvery = time.Millisecond
	return command, fake, formatter
}

func session(status, extra string) step {
	return step{body: `{"id":"` + sessionID + `","agentId":"` + agentID + `","endpointId":"` + device + `","status":"` + status + `","startTime":"2026-12-28T00:00:00Z"` + extra + `}`}
}

func refusal(status int, code string, details *api.ErrorDetails) step {
	return step{err: &apiclient.APIError{StatusCode: status, Code: &code, Details: details, Err: errors.New(code)}}
}

func TestStartPrintsTheSessionAtOnceAndWaitsUntilItRuns(t *testing.T) {
	lost := step{err: errors.New("request failed: connection reset")}
	command, fake, formatter := setup(t, session("STARTING", ""), session("STARTING", ""), lost, session("RUNNING", ""))
	var progress bytes.Buffer
	instruction := "Look around"
	if err := command.Start(t.Context(), StartParams{Endpoint: device, Instruction: &instruction, Progress: &progress}); err != nil {
		t.Fatal(err)
	}
	if want := "Starting session " + sessionID + "\n"; progress.String() != want {
		t.Errorf("progress %q, want %q", progress.String(), want)
	}
	if want := `{"agentSession":{"endpointId":"` + device + `","instruction":"Look around"}}`; fake.sent[0].body != want || fake.sent[0].path != "/agent-sessions" {
		t.Errorf("sent %+v, want body %s", fake.sent[0], want)
	}
	if last := fake.sent[3]; last.path != "/"+sessionID {
		t.Errorf("polled %s", last.path)
	}
	if !strings.Contains(formatter.out.String(), "status:  RUNNING") {
		t.Errorf("printed %s", formatter.out.String())
	}
}

func TestStartRepeatsAnUnansweredRequestUnderOneKey(t *testing.T) {
	for name, first := range map[string]step{
		"no answer":      {err: errors.New("request failed: EOF")},
		"server failure": refusal(503, "UNAVAILABLE", nil),
		"still handled":  refusal(409, "IDEMPOTENCY_KEY_IN_FLIGHT", nil),
	} {
		t.Run(name, func(t *testing.T) {
			command, fake, _ := setup(t, first, session("RUNNING", ""))
			if err := command.Start(t.Context(), StartParams{Endpoint: device}); err != nil {
				t.Fatal(err)
			}
			if len(fake.sent) != 2 || fake.sent[0].key == "" || fake.sent[0] != fake.sent[1] {
				t.Errorf("sent %+v, want the same request twice", fake.sent)
			}
		})
	}
}

func TestStartSaysWhenNobodyKnowsWhetherItStarted(t *testing.T) {
	lost := step{err: errors.New("request failed: EOF")}
	command, _, _ := setup(t, lost, lost, lost)
	if err := command.Start(t.Context(), StartParams{Endpoint: device}); err == nil || !strings.Contains(err.Error(), "check with 'port droid status'") {
		t.Errorf("error %v", err)
	}
}

// JSON output and the not-found hint print only the API error's message, so the advice must be in it.
func TestStartAdviceIsInTheAPIErrorMessage(t *testing.T) {
	failed := refusal(503, "UNAVAILABLE", nil)
	for want, steps := range map[string][]step{
		"check with 'port droid status'": {failed, failed, failed},
		"port droid status " + sessionID: {session("STARTING", ""), refusal(404, "NOT_FOUND", nil)},
	} {
		command, _, _ := setup(t, steps...)
		err := command.Start(t.Context(), StartParams{Endpoint: device})
		var apiErr *apiclient.APIError
		if !errors.As(err, &apiErr) || apiErr.Message == nil || !strings.Contains(*apiErr.Message, want) {
			t.Errorf("error %v, want an API error whose message has %q", err, want)
		}
	}
}

func TestStartTakesADroidPausedWhileStartingAsStarted(t *testing.T) {
	command, _, formatter := setup(t, session("STARTING", ""), session("PAUSED", ""))
	if err := command.Start(t.Context(), StartParams{Endpoint: device}); err != nil || !strings.Contains(formatter.out.String(), "PAUSED") {
		t.Errorf("error %v, printed %s", err, formatter.out.String())
	}
}

func TestStartRefusals(t *testing.T) {
	open := otherID
	for name, tc := range map[string]struct {
		steps []step
		want  string
		exit  int
	}{
		"busy device":      {[]step{refusal(409, string(api.ErrorCodeAGENTSESSIONCONFLICT), &api.ErrorDetails{AgentSessionId: &open})}, otherID, exitcode.ExitBusy},
		"not enabled":      {[]step{refusal(403, "AGENT_NOT_ENABLED", nil)}, "AGENT_NOT_ENABLED", exitcode.ExitAuth},
		"too many droids":  {[]step{refusal(429, "AGENT_CAPACITY_REACHED", nil)}, "AGENT_CAPACITY_REACHED", exitcode.ExitBusy},
		"ends in starting": {[]step{session("STARTING", ""), session("ENDED", `,"error":{"reason":"RUNNER_START_FAILED","message":"Try again."}`)}, "session " + sessionID + " is ENDED, RUNNER_START_FAILED: Try again.", exitcode.ExitFailure},
	} {
		t.Run(name, func(t *testing.T) {
			command, fake, _ := setup(t, tc.steps...)
			err := command.Start(t.Context(), StartParams{Endpoint: device})
			if err == nil || !strings.Contains(err.Error(), tc.want) || exitcode.Code(err) != tc.exit {
				t.Errorf("error %v with exit code %d, want %q with %d", err, exitcode.Code(err), tc.want, tc.exit)
			}
			if len(fake.steps) != 0 {
				t.Errorf("%d answers unused", len(fake.steps))
			}
		})
	}
}

func TestStartInterruptedNamesTheSession(t *testing.T) {
	command, _, _ := setup(t, session("STARTING", ""))
	command.pollEvery = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	err := command.Start(ctx, StartParams{Endpoint: device, Progress: writerFunc(cancel)})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "port droid status "+sessionID) {
		t.Errorf("error %v", err)
	}
}

type writerFunc func()

func (f writerFunc) Write(p []byte) (int, error) { f(); return len(p), nil }

func TestStatusListsOpenSessions(t *testing.T) {
	command, fake, formatter := setup(t, step{body: `{"results":[` + session("STANDBY", "").body + `]}`})
	if err := command.List(t.Context(), ListParams{PageParams: apiresource.PageParams{MaxResults: 2}}); err != nil {
		t.Fatal(err)
	}
	if fake.sent[0].path != "/agent-sessions?maxResults=2&open=true" || !strings.Contains(formatter.out.String(), "STANDBY") {
		t.Errorf("sent %+v, printed %s", fake.sent, formatter.out.String())
	}
}

func TestStatusListsEverySessionOfOneDroid(t *testing.T) {
	ended := session("ENDED", `,"endTime":"2026-12-28T00:01:06Z","note":"A courier left a parcel."`)
	command, fake, formatter := setup(t, step{body: `{"results":[` + ended.body + `]}`})
	if err := command.List(t.Context(), ListParams{All: true, Droid: agentID}); err != nil {
		t.Fatal(err)
	}
	if want := "/agent-sessions?agentId=" + url.QueryEscape(agentID); fake.sent[0].path != want {
		t.Errorf("read %s, want %s", fake.sent[0].path, want)
	}
	end := time.Date(2026, 12, 28, 0, 1, 6, 0, time.UTC).Local().Format(time.RFC3339)
	if printed := formatter.out.String(); !strings.Contains(printed, "\n  ended:   "+end+"\n  note:    A courier left a parcel.") {
		t.Errorf("printed %s", printed)
	}
}

func TestStatusShowsOnlyTheTasksOfTheSession(t *testing.T) {
	tasks := step{body: `{"tasks":[{"sessionId":"` + otherID + `","text":"Old","status":"DONE"},{"sessionId":"` + sessionID + `","text":"Look around","status":"DONE","note":"The room is empty."}]}`}
	command, fake, formatter := setup(t, session("RUNNING", ""), tasks)
	if err := command.Show(t.Context(), sessionID); err != nil {
		t.Fatal(err)
	}
	printed := formatter.out.String()
	if fake.sent[1].path != "/"+agentID+"/metadump" || strings.Contains(printed, "Old") || !strings.Contains(printed, "DONE  Look around\n      note: The room is empty.") {
		t.Errorf("sent %+v, printed %s", fake.sent, printed)
	}
}

func TestTellWakesADroidButNeverTakesItFromAPerson(t *testing.T) {
	command, fake, _ := setup(t, session("STANDBY", ""), session("STARTING", ""))
	if err := command.Tell(t.Context(), sessionID, "Go back"); err != nil {
		t.Fatal(err)
	}
	if last := fake.sent[1]; last.path != "/"+sessionID+"/desired-state" || last.body != `{"desiredState":"RUNNING","instruction":"Go back"}` {
		t.Errorf("sent %+v", last)
	}
	command, fake, _ = setup(t, session("PAUSED", ""))
	if err := command.Tell(t.Context(), sessionID, "Go back"); err == nil || !strings.Contains(err.Error(), "paused") || len(fake.sent) != 1 {
		t.Errorf("error %v, sent %+v", err, fake.sent)
	}
}

func TestStopEndsTheSession(t *testing.T) {
	command, fake, formatter := setup(t, session("STOPPING", ""))
	if err := command.Stop(t.Context(), sessionID); err != nil {
		t.Fatal(err)
	}
	if fake.sent[0].path != "/"+sessionID+"/desired-state" || fake.sent[0].body != `{"desiredState":"ENDED"}` || !strings.Contains(formatter.out.String(), "STOPPING") {
		t.Errorf("sent %+v, printed %s", fake.sent, formatter.out.String())
	}
}

func TestAWrongIDOrEmptyInstructionSendsNothing(t *testing.T) {
	command, fake, _ := setup(t)
	empty := ""
	for name, err := range map[string]error{
		"status":      command.Show(t.Context(), device),
		"tell":        command.Tell(t.Context(), "abc", "Go"),
		"stop":        command.Stop(t.Context(), agentID),
		"empty start": command.Start(t.Context(), StartParams{Endpoint: device, Instruction: &empty}),
		"wrong droid": command.Start(t.Context(), StartParams{Endpoint: device, Droid: device}),
		"half second": command.Start(t.Context(), StartParams{Endpoint: device, MaxTime: 1500 * time.Millisecond}),
		"list droid":  command.List(t.Context(), ListParams{Droid: device}),
		"empty tell":  command.Tell(t.Context(), sessionID, " "),
	} {
		if exitcode.Code(err) != exitcode.ExitInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(fake.sent) != 0 {
		t.Errorf("sent %+v", fake.sent)
	}
}
