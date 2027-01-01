package integration

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	droidAgentID   = self + "/agents/01900000-0000-7000-8000-000000000020"
	droidSessionID = self + "/agent-sessions/01900000-0000-7000-8000-000000000021"
	sessionPath    = "/" + droidSessionID
)

// droidSession is the running session of a droid on the lamp.
const droidSession = `{"id":"` + droidSessionID + `","agentId":"` + droidAgentID + `","endpointId":"` + lampID + `","status":"RUNNING","startTime":"2026-12-28T00:00:00Z"}`

func droidCases() []requestCase {
	return []requestCase{
		{"droid start", []string{"droid", "start", lampShort, "--tell", "Nod to a beat"},
			map[string]string{"POST /agent-sessions": droidSession},
			"POST", "/agent-sessions", "", `{"agentSession":{"endpointId":"` + lampID + `","instruction":"Nod to a beat"}}`},
		{"droid start without an instruction", []string{"droid", "start", lampID},
			map[string]string{"POST /agent-sessions": droidSession},
			"POST", "/agent-sessions", "", `{"agentSession":{"endpointId":"` + lampID + `"}}`},
		{"droid start with a droid and a time limit", []string{"droid", "start", lampID, "--droid", droidAgentID, "--max-time", "3m"},
			map[string]string{"POST /agent-sessions": droidSession},
			"POST", "/agent-sessions", "", `{"agentSession":{"agentId":"` + droidAgentID + `","endpointId":"` + lampID + `","maxSeconds":180}}`},
		{"droid tell", []string{"droid", "tell", droidSessionID, "Look left"},
			map[string]string{"GET " + sessionPath: droidSession, "POST " + sessionPath + "/desired-state": droidSession},
			"POST", sessionPath + "/desired-state", "", `{"desiredState":"RUNNING","instruction":"Look left"}`},
		{"droid pause", []string{"droid", "pause", droidSessionID},
			map[string]string{"POST " + sessionPath + "/desired-state": droidSession},
			"POST", sessionPath + "/desired-state", "", `{"desiredState":"PAUSED"}`},
		{"droid resume", []string{"droid", "resume", droidSessionID},
			map[string]string{"POST " + sessionPath + "/desired-state": droidSession},
			"POST", sessionPath + "/desired-state", "", `{"desiredState":"RUNNING"}`},
		{"droid stop", []string{"droid", "stop", droidSessionID},
			map[string]string{"POST " + sessionPath + "/desired-state": droidSession},
			"POST", sessionPath + "/desired-state", "", `{"desiredState":"ENDED"}`},
	}
}

// TestDroidSessionsPrintAsDocumented runs the two examples of docs/design/agent-runs/cli.md.
func TestDroidSessionsPrintAsDocumented(t *testing.T) {
	local := func(at string) string {
		parsed, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		return parsed.Local().Format(time.RFC3339)
	}
	ended := strings.Replace(droidSession, `"RUNNING"`, `"ENDED","endTime":"2026-12-28T00:01:06Z","note":"A courier left a parcel."`, 1)
	text := droidSessionID + "\n  status:  %s\n  device:  " + lampID + "\n  started: " + local("2026-12-28T00:00:00Z") + "\n"
	for _, tc := range []struct {
		args      []string
		responses map[string]string
		want      string
	}{
		{[]string{"droid", "start", lampID, "--droid", droidAgentID, "--tell", "Greet me."},
			map[string]string{"POST /agent-sessions": droidSession}, fmt.Sprintf(text, "RUNNING")},
		{[]string{"droid", "status", "--all", "--droid", droidAgentID},
			map[string]string{"GET /agent-sessions?agentId=" + url.QueryEscape(droidAgentID): `{"results":[` + ended + `]}`},
			fmt.Sprintf(text, "ENDED") + "  ended:   " + local("2026-12-28T00:01:06Z") + "\n  note:    A courier left a parcel.\n\n"},
	} {
		stdout, stderr, err := runCLI(t, &fakeAPI{responses: tc.responses}, tc.args...)
		if err != nil || stdout != tc.want {
			t.Errorf("%v: error %v, printed\n%s%s\nwant\n%s", tc.args, err, stdout, stderr, tc.want)
		}
	}
}

func TestDroidStartRefusesAWrongTimeLimit(t *testing.T) {
	for _, value := range []string{"3", "-1m", "0s", "1500ms"} {
		fake := &fakeAPI{}
		_, _, err := runCLI(t, fake, "droid", "start", lampID, "--max-time", value)
		if exitcode.Code(err) != exitcode.ExitInvalid || len(fake.calls) != 0 {
			t.Errorf("%s: error %v, sent %v", value, err, fake.calls)
		}
	}
}

// TestDroidCommandsPrintOneJSONDocument runs every droid command with --json. Progress stays off
// standard output, so a script can parse it.
func TestDroidCommandsPrintOneJSONDocument(t *testing.T) {
	responses := map[string]string{
		"GET /agent-sessions?open=true":          `{"results":[` + droidSession + `]}`,
		"GET " + sessionPath:                     droidSession,
		"GET /" + droidAgentID + "/metadump":     `{"tasks":[{"id":"t1","sessionId":"` + droidSessionID + `","text":"Look left","status":"DONE","note":"Looked."}]}`,
		"POST /agent-sessions":                   droidSession,
		"POST " + sessionPath + "/desired-state": droidSession,
	}
	for _, tc := range []struct {
		args []string
		key  string
	}{
		{[]string{"droid", "start", lampShort}, "status"},
		{[]string{"droid", "status"}, "sessions"},
		{[]string{"droid", "status", droidSessionID}, "tasks"},
		{[]string{"droid", "tell", droidSessionID, "Look left"}, "status"},
		{[]string{"droid", "pause", droidSessionID}, "status"},
		{[]string{"droid", "resume", droidSessionID}, "status"},
		{[]string{"droid", "stop", droidSessionID}, "status"},
	} {
		t.Run(strings.Join(tc.args[:2], " "), func(t *testing.T) {
			stdout, stderr, err := runCLI(t, &fakeAPI{responses: responses}, append(tc.args, "--json")...)
			if err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			var document map[string]json.RawMessage
			if err := json.Unmarshal([]byte(stdout), &document); err != nil {
				t.Fatalf("%v in %s", err, stdout)
			}
			if _, ok := document[tc.key]; !ok {
				t.Errorf("no %q in %s", tc.key, stdout)
			}
		})
	}
}
