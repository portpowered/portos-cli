package integration

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	flowID    = self + "/flows/01900000-0000-7000-8000-000000000030"
	flowShort = "fl/AZAAAAAAcACAAAAAAAAAMA"

	motionQuery = `{"and":[{"match":{"key":"endpoint.id","value":"` + lampID + `"}},{"match":{"key":"header.namespace","value":"port1/systems/zero/capability-interfaces/motion-sensor"}},{"match":{"key":"header.name","value":"motion-detected"}},{"match":{"key":"header.version","value":"1.0"}}]}`
	stepPorts   = `[{"id":"ingress-0","label":"ingress-0","directionality":"in"},{"id":"egress-0","label":"egress-0","directionality":"out"}]`
	motionNode  = `{"label":"event","type":"message-source","nodePorts":` + stepPorts + `,"properties":{"query":` + motionQuery + `}}`
	motionLinks = `[{"id":"event-to-droid","source":{"nodeLabel":"event","portLabel":"egress-0"},"target":{"nodeLabel":"droid","portLabel":"ingress-0"}}]`
	flowDroid   = `{"id":"` + droidAgentID + `","name":{"type":"PLAIN","value":"Front door"},"modelRuntime":"GPT_LIVE","maxSessionSeconds":180}`
)

func droidNode(settings string) string {
	return `{"label":"droid","type":"run-agent","nodePorts":` + stepPorts + `,"properties":{"agentId":"` + droidAgentID + `",` + settings + `}}`
}

func motionFlow(enabled string) string {
	return `"name":{"type":"PLAIN","value":"Receptionist"},"enabled":` + enabled + `,"nodes":[` + motionNode + `,` +
		droidNode(`"endpointId":"`+lampID+`","instruction":"Look first. If somebody is waiting, greet them and help them.","cooldown":"PT5M"`) + `],"links":` + motionLinks
}

func savedFlow(enabled string) string {
	return `{"id":"` + flowID + `",` + ownerJSON + `,"etag":"f1",` + motionFlow(enabled) + `}`
}

func flowAnswers() map[string]string {
	return map[string]string{
		"GET /" + droidAgentID:                         flowDroid,
		"GET /" + flowID:                               savedFlow("true"),
		"POST /flows":                                  savedFlow("true"),
		"DELETE /" + flowID:                            `{}`,
		"GET /flows":                                   `{"results":[` + savedFlow("true") + `]}`,
		"GET /" + flowID + "/runs":                     `{"results":[]}`,
		"GET /" + flowID + "/runs?maxResults=1":        `{"results":[]}`,
		"GET /endpoints?id=" + url.QueryEscape(lampID): `{"results":[{"id":"` + lampID + `","name":{"type":"PLAIN","value":"Porch"},"type":"CAMERA","interfaces":[{"name":"port1/systems/zero/capability-interfaces/motion-sensor","version":"1.0"}]}]}`,
		"GET /routes?maxResults=100&owner=" + url.QueryEscape(self): `{"results":[]}`,
	}
}

func saves(fake *fakeAPI) []apiCall {
	return slices.DeleteFunc(slices.Clone(fake.calls), func(call apiCall) bool { return call.method == "GET" })
}

func TestFlowsCreateSendsTheWholeFlow(t *testing.T) {
	file := filepath.Join(t.TempDir(), "flow.json")
	if err := os.WriteFile(file, []byte(`{"flow":{"name":{"type":"PLAIN","value":"By hand"},"nodes":[],"future":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	create := []string{"flows", "create", "--name", "Receptionist", "--run-droid", droidAgentID}
	motion := append(slices.Clone(create), "--when", lampShort, "--event", "camera.motion_detected")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"defaults", motion, `{` + motionFlow("true") + `}`},
		{"turned off", append(slices.Clone(motion), "--disabled"), `{` + motionFlow("false") + `}`},
		{"every setting", append(slices.Clone(motion), "--on", plugID, "--tell", "Say hello", "--max-time", "90s", "--cooldown", "1h"),
			`{"name":{"type":"PLAIN","value":"Receptionist"},"enabled":true,"nodes":[` + motionNode + `,` +
				droidNode(`"endpointId":"`+plugID+`","instruction":"Say hello","maxDuration":"PT1M30S","cooldown":"PT1H"`) + `],"links":` + motionLinks + `}`},
		{"a schedule", append(slices.Clone(create), "--cron", "0 8 * * *", "--timezone", "Europe/Paris", "--on", lampID, "--tell", "Say hello", "--cooldown", "0s"),
			`{"name":{"type":"PLAIN","value":"Receptionist"},"enabled":true,"nodes":[{"label":"schedule","type":"scheduler","nodePorts":[{"id":"schedule-out","label":"schedule-out","directionality":"out"}],"properties":{"cron":"0 8 * * *","timezone":"Europe/Paris"}},` +
				droidNode(`"endpointId":"`+lampID+`","instruction":"Say hello","cooldown":"PT0S"`) + `],"links":[{"id":"schedule-to-droid","source":{"nodeLabel":"schedule","portLabel":"schedule-out"},"target":{"nodeLabel":"droid","portLabel":"ingress-0"}}]}`},
		{"a file", []string{"flows", "create", "--file", file}, `{"name":{"type":"PLAIN","value":"By hand"},"nodes":[],"future":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeAPI{responses: flowAnswers()}
			if _, stderr, err := runCLI(t, fake, append(tc.args, "--idempotency-key", "one")...); err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			sent := saves(fake)
			if len(sent) != 1 || sent[0].path != "/flows" || sent[0].key != "one" || sent[0].etag != "" {
				t.Fatalf("sent %v", sent)
			}
			if !sameJSON(t, sent[0].body, `{"flow":`+tc.want+`}`) {
				t.Errorf("sent\n%s\nwant\n%s", sent[0].body, tc.want)
			}
		})
	}
}

func TestFlowsCreateRefusesWrongFlagsBeforeItSaves(t *testing.T) {
	saved := filepath.Join(t.TempDir(), "saved.json")
	if err := os.WriteFile(saved, []byte(savedFlow("true")), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	named := []string{"--name", "Receptionist", "--run-droid", droidAgentID}
	motion := append(slices.Clone(named), "--when", lampID, "--event", "motion.detected")
	for want, args := range map[string][]string{
		"--name and either --run-droid or --send are required":      {"--when", lampID, "--event", "motion.detected"},
		"say what starts the flow":                                  named,
		"unknown event \"motion\"":                                  append(slices.Clone(named), "--when", lampID, "--event", "motion"),
		"could start each other forever":                            append(slices.Clone(named), "--when", lampID, "--event", "agent.session_finished"),
		"--tell is required for button.pressed":                     append(slices.Clone(named), "--when", lampID, "--event", "button.pressed"),
		"does not offer button.pressed. It offers: motion.detected": append(slices.Clone(named), "--when", lampID, "--event", "button.pressed", "--tell", "Hello"),
		"use --cron, or --when with --event":                        append(slices.Clone(motion), "--cron", "0 8 * * *"),
		"a schedule needs --on":                                     append(slices.Clone(named), "--cron", "0 8 * * *", "--tell", "Hello"),
		"--timezone needs --cron":                                   append(slices.Clone(motion), "--timezone", "UTC"),
		"--max-time can be at most 3m for gpt-live":                 append(slices.Clone(motion), "--max-time", "4m"),
		"--max-time must be a duration":                             append(slices.Clone(motion), "--max-time", "0s"),
		"--cooldown must be a duration":                             append(slices.Clone(motion), "--cooldown", "5"),
		"is not a full ID of the kind endpoints":                    append(slices.Clone(named), "--when", droidAgentID, "--event", "motion.detected"),
		"use --file alone, without --cooldown, --name":              {"--file", saved, "--name", "Receptionist", "--cooldown", "5m"},
		"holds a saved flow. To change it, use port flows edit. To create a copy, remove its id, etag and ownerId": {"--file", saved},
		"no such file":                        {"--file", saved + ".missing"},
		"must hold one flow as a JSON object": {"--file", broken},
	} {
		fake := &fakeAPI{responses: flowAnswers()}
		_, _, err := runCLI(t, fake, append([]string{"flows", "create"}, args...)...)
		if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: error %v, want %q", args, err, want)
		}
		if sent := saves(fake); len(sent) != 0 {
			t.Errorf("%v sent %v", args, sent)
		}
	}
}

func TestFlowsEnableAndDisableKeepTheRest(t *testing.T) {
	for _, tc := range []struct{ command, saved, sent, want string }{
		{"disable", "true", "false", "Receptionist is off. Motion no longer starts it.\n"},
		{"enable", "false", "true", "Receptionist is on. Motion starts it.\n"},
		{"disable", "false", "", "Receptionist is off. Motion no longer starts it.\n"},
	} {
		answers := flowAnswers()
		answers["GET /"+flowID] = strings.Replace(savedFlow(tc.saved), `"links"`, `"future":{"kept":true},"links"`, 1)
		answers["POST /flows"] = savedFlow(tc.sent)
		fake := &fakeAPI{responses: answers}
		stdout, stderr, err := runCLI(t, fake, "flows", tc.command, flowShort)
		if err != nil || stdout != tc.want {
			t.Fatalf("%s: %v, printed %q %s", tc.command, err, stdout, stderr)
		}
		sent := saves(fake)
		if tc.sent == "" {
			if len(sent) != 0 {
				t.Errorf("a flow that is already off was saved: %v", sent)
			}
			continue
		}
		want := strings.Replace(`{"flow":{"id":"`+flowID+`",`+motionFlow(tc.sent)+`}}`, `"links"`, `"future":{"kept":true},"links"`, 1)
		if len(sent) != 1 || sent[0].etag != "f1" || sent[0].key == "" || !sameJSON(t, sent[0].body, want) {
			t.Errorf("%s sent %v", tc.command, sent)
		}
	}
}

func TestFlowsDeleteAsksFirst(t *testing.T) {
	fake := &fakeAPI{responses: flowAnswers()}
	if _, _, err := runCLI(t, fake, "flows", "delete", flowID); err == nil || !strings.Contains(err.Error(), "--yes") || len(fake.calls) != 0 {
		t.Fatalf("error %v, sent %v", err, fake.calls)
	}
	if _, _, err := runCLI(t, fake, "flows", "delete", flowShort, "--yes"); err != nil {
		t.Fatal(err)
	}
	if sent := saves(fake); len(sent) != 1 || sent[0].method != "DELETE" || sent[0].path != "/"+flowID || sent[0].etag != "f1" || sent[0].key == "" {
		t.Fatalf("sent %v", sent)
	}
}

// A script can parse the output of every command, because warnings stay off standard output.
func TestFlowsCommandsPrintOneJSONDocument(t *testing.T) {
	for _, tc := range []struct {
		args []string
		key  string
	}{
		{[]string{"create", "--name", "Receptionist", "--when", lampID, "--event", "motion.detected", "--run-droid", droidAgentID}, "nodes"},
		{[]string{"list"}, "flows"}, {[]string{"show", flowID}, "nodes"}, {[]string{"enable", flowID}, "nodes"},
		{[]string{"edit", flowID, "--name", "Porch"}, "nodes"}, {[]string{"run", flowID}, "messages"},
		{[]string{"disable", flowID}, "nodes"}, {[]string{"runs", flowID}, "runs"}, {[]string{"delete", flowID, "--yes"}, "deletedId"},
	} {
		stdout, stderr, err := runCLI(t, &fakeAPI{responses: runAnswers(motionFlow("true"), "COMPLETED")}, append(append([]string{"flows"}, tc.args...), "--json")...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", tc.args, err, stderr)
		}
		var document map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stdout), &document); err != nil || document[tc.key] == nil {
			t.Errorf("%v: %v, no %q in %s", tc.args, err, tc.key, stdout)
		}
	}
}

func TestAFlowThatCannotFireYetIsSavedWithAWarning(t *testing.T) {
	const link = self + "/auth-links/01900000-0000-7000-8000-00000000000d"
	const ring = "port1/systems/zero/plugins/8f3c2a1b-4e5d-4c6b-9a8b-7c6d5e4f3a2b"
	answers := flowAnswers()
	answers["GET /routes?maxResults=100&owner="+url.QueryEscape(self)] = `{"results":[{"id":"` + routeID + `","associatedEndpointId":"` + lampID + `","associatedPluginId":"` + ring + `","associatedAuthLinkId":"` + link + `"}]}`
	answers["GET /auth-links/"+link] = `{"id":"` + link + `","associatedPluginId":"` + ring + `","eventsEnabled":false}`
	create := []string{"flows", "create", "--name", "Receptionist", "--when", lampID, "--event", "motion.detected", "--run-droid", droidAgentID}
	enable := []string{"flows", "enable", flowID}
	for _, args := range [][]string{create, enable} {
		fake := &fakeAPI{responses: answers}
		stdout, stderr, err := runCLI(t, fake, args...)
		if err != nil || !strings.Contains(stderr, "this flow will not fire") || !strings.Contains(stderr, "port account enable-events "+link) || strings.Contains(stdout, "Warning") {
			t.Errorf("%v: %v\n%s\n%s", args, err, stdout, stderr)
		}
	}
	answers["POST /flows"] = savedFlow("false")
	if _, stderr, err := runCLI(t, &fakeAPI{responses: answers}, append(create, "--disabled")...); err != nil || stderr != "" {
		t.Errorf("a flow that is off needs no warning: %v %s", err, stderr)
	}
}
