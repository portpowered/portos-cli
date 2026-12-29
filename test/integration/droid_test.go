package integration

import (
	"encoding/json"
	"strings"
	"testing"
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
		{"droid tell", []string{"droid", "tell", droidSessionID, "Look left"},
			map[string]string{"GET " + sessionPath: droidSession, "POST " + sessionPath + "/desired-state": droidSession},
			"POST", sessionPath + "/desired-state", "", `{"desiredState":"RUNNING","instruction":"Look left"}`},
		{"droid stop", []string{"droid", "stop", droidSessionID},
			map[string]string{"POST " + sessionPath + "/desired-state": droidSession},
			"POST", sessionPath + "/desired-state", "", `{"desiredState":"ENDED"}`},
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
