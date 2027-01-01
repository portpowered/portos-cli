package integration

import (
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/portpowered/portos-cli/internal/exitcode"
)

const (
	capability  = "port1/systems/zero/capability-interfaces/"
	commandNode = `{"label":"command","type":"endpoint-dispatch","nodePorts":` + stepPorts + `,"properties":{"endpointId":"` + lampID + `","message":`
	morning     = `{"label":"schedule","type":"scheduler","nodePorts":[{"id":"schedule-out","label":"schedule-out","directionality":"out"}],"properties":{"cron":"0 7 * * *","timezone":"Europe/Paris"}}`
	turnOn      = `{"type":"` + capability + `power/turn-on","header":{"namespace":"` + capability + `power","name":"turn-on","version":"1.0"},"body":{}}`
	flowRunID   = self + "/flow-runs/run-4"
)

func setBrightness(value string) string {
	return `{"type":"` + capability + `brightness/set-brightness","header":{"namespace":"` + capability + `brightness","name":"set-brightness","version":"1.0"},"body":{"brightness":` + value + `}}`
}

func switchNode(device, state string) string {
	if state != "" {
		state = `,{"match":{"key":"body.value","value":"` + state + `"}}`
	}
	return `{"label":"event","type":"message-source","nodePorts":` + stepPorts + `,"properties":{"query":{"and":[{"match":{"key":"endpoint.id","value":"` + device + `"}},{"match":{"key":"header.namespace","value":"` + capability + `power"}},{"match":{"key":"header.name","value":"power"}},{"match":{"key":"header.version","value":"1.0"}}` + state + `]}}}`
}

// lightFlow is a flow without a droid. Its fields are the ones that a write holds.
func lightFlow(trigger, message string) string {
	label, port := "event", "egress-0"
	if trigger == morning {
		label, port = "schedule", "schedule-out"
	}
	return `"name":{"type":"PLAIN","value":"Evening"},"enabled":true,"nodes":[` + trigger + `,` + commandNode + message + `}}],"links":[{"id":"` + label + `-to-command","source":{"nodeLabel":"` + label + `","portLabel":"` + port + `"},"target":{"nodeLabel":"command","portLabel":"ingress-0"}}]`
}

func savedAs(fields string) string {
	return `{"id":"` + flowID + `",` + ownerJSON + `,"etag":"f1",` + fields + `}`
}

func lightAnswers(fields string) map[string]string {
	answers := flowAnswers()
	if fields != "" {
		answers["GET /"+flowID], answers["POST /flows"] = savedAs(fields), savedAs(fields)
	}
	for id, name := range map[string]string{lampID: "Desk lamp", plugID: "Hall switch"} {
		answers["GET /endpoints?id="+url.QueryEscape(id)] = `{"results":[{"id":"` + id + `","name":{"type":"PLAIN","value":"` + name + `"},"type":"LIGHT","interfaces":[{"name":"` + capability + `power","version":"1.0","attributes":[{"name":"power"}],"messages":[{"name":"turn-on"},{"name":"turn-off"}]},{"name":"` + capability + `brightness","version":"1.0","messages":[{"name":"set-brightness"}]}]}]}`
	}
	return answers
}

func TestFlowsCreateWithACommandNeedsNoDroid(t *testing.T) {
	create := []string{"flows", "create", "--name", "Evening", "--on", lampShort}
	hall := append(slices.Clone(create), "--when", plugID, "--event", "power.changed")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"a schedule":           {append(slices.Clone(create), "--cron", "0 7 * * *", "--timezone", "Europe/Paris", "--send", "turn-on"), lightFlow(morning, turnOn)},
		"any change":           {append(slices.Clone(hall), "--send", "power/turn-on"), lightFlow(switchNode(plugID, ""), turnOn)},
		"one state":            {append(slices.Clone(hall), "--state", "off", "--send", "turn-on"), lightFlow(switchNode(plugID, "OFF"), turnOn)},
		"an argument":          {append(slices.Clone(hall), "--state", "on", "--send", "set-brightness", "brightness=40"), lightFlow(switchNode(plugID, "ON"), setBrightness("40"))},
		"a body":               {append(slices.Clone(hall), "--state", "any", "--send", "set-brightness", "--body", `{"brightness":40}`), lightFlow(switchNode(plugID, ""), setBrightness("40"))},
		"under the usual name": {append([]string{"routines"}, append(slices.Clone(hall[1:]), "--send", "turn-on")...), lightFlow(switchNode(plugID, ""), turnOn)},
	} {
		fake := &fakeAPI{responses: lightAnswers("")}
		if _, stderr, err := runCLI(t, fake, tc.args...); err != nil {
			t.Errorf("%s: %v\n%s", name, err, stderr)
			continue
		}
		if sent := saves(fake); len(sent) != 1 || !sameJSON(t, sent[0].body, `{"flow":{`+tc.want+`}}`) {
			t.Errorf("%s: sent\n%v\nwant\n%s", name, sent, tc.want)
		}
	}
}

func TestFlowsCreateRefusesACommandThatCannotWork(t *testing.T) {
	named := []string{"--name", "Evening"}
	light := append(slices.Clone(named), "--send", "turn-on", "--on", lampID)
	daily := append(slices.Clone(light), "--cron", "0 7 * * *")
	for want, args := range map[string][]string{
		"--send needs --on":                                   append(slices.Clone(named), "--send", "turn-on", "--cron", "0 7 * * *"),
		"either --run-droid or --send":                        append(slices.Clone(daily), "--run-droid", droidAgentID),
		"--tell is only for a flow that runs":                 append(slices.Clone(daily), "--tell", "Hello"),
		"add --send":                                          append(slices.Clone(named), "--run-droid", droidAgentID, "--on", lampID, "--tell", "Hi", "--cron", "0 7 * * *", "brightness=4"),
		"--state is only for power.changed":                   append(slices.Clone(daily), "--state", "on"),
		"--state must be on, off or any":                      append(slices.Clone(light), "--when", plugID, "--event", "power.changed", "--state", "ON"),
		"Desk lamp doesn't take robotic-vacuum-cleaner/stop":  append(slices.Clone(named), "--cron", "0 7 * * *", "--on", lampID, "--send", "robotic-vacuum-cleaner/stop", "--body", "{}"),
		"Desk lamp doesn't take brightness/adjust-brightness": append(slices.Clone(named), "--cron", "0 7 * * *", "--on", lampID, "--send", "adjust-brightness", "brightnessDelta=5"),
		"--state is empty":                                    append(slices.Clone(light), "--when", plugID, "--event", "power.changed", "--state", ""),
		"use --file alone, without brightness":                {"--file", "flow.json", "brightness=4"},
	} {
		fake := &fakeAPI{responses: lightAnswers("")}
		_, _, err := runCLI(t, fake, append([]string{"flows", "create"}, args...)...)
		if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), want) || len(saves(fake)) != 0 {
			t.Errorf("%v: error %v, want %q, sent %v", args, err, want, saves(fake))
		}
	}
}

// Every saved flow here holds a field and a node version that this CLI doesn't know how to write.
func TestFlowsEditChangesOnlyWhatTheFlagsName(t *testing.T) {
	known := func(fields string) string { return strings.Replace(fields, `"links"`, `"future":1,"links"`, 1) }
	daily, hall := known(lightFlow(morning, setBrightness("40"))), known(lightFlow(switchNode(plugID, "ON"), setBrightness("40")))
	droid, newer := known(motionFlow("true")), strings.Replace(daily, `"header"`, `"future":1,"header"`, 1)
	change := func(fields string, oldNew ...string) string { return strings.NewReplacer(oldNew...).Replace(fields) }
	for name, tc := range map[string]struct {
		saved string
		args  []string
		want  string
	}{
		"the name":              {hall, []string{"--name", "Night"}, change(hall, "Evening", "Night")},
		"the time":              {daily, []string{"--cron", "30 6 * * *"}, change(daily, "0 7 * * *", "30 6 * * *")},
		"the time zone":         {daily, []string{"--timezone", "UTC"}, change(daily, "Europe/Paris", "UTC")},
		"the state":             {hall, []string{"--state", "off"}, known(lightFlow(switchNode(plugID, "OFF"), setBrightness("40")))},
		"no state":              {hall, []string{"--state", "any"}, known(lightFlow(switchNode(plugID, ""), setBrightness("40")))},
		"the switch":            {hall, []string{"--when", lampID}, known(lightFlow(switchNode(lampID, "ON"), setBrightness("40")))},
		"an argument":           {hall, []string{"brightness=70"}, known(lightFlow(switchNode(plugID, "ON"), setBrightness("70")))},
		"another command":       {hall, []string{"--send", "turn-on"}, known(lightFlow(switchNode(plugID, "ON"), turnOn))},
		"the device":            {newer, []string{"--on", plugID}, change(newer, lampID, plugID)},
		"what a droid is told":  {droid, []string{"--tell", "Wave.", "--max-time", "2m"}, change(droid, `"Look first. If somebody is waiting, greet them and help them."`, `"Wave.","maxDuration":"PT2M"`)},
		"the cooldown":          {droid, []string{"--cooldown", "0s"}, change(droid, "PT5M", "PT0S")},
		"a droid's own trigger": {droid, []string{"--when", plugID}, change(droid, lampID, plugID)},
	} {
		answers := lightAnswers(tc.saved)
		answers["GET /"+flowID] = savedAs(strings.ReplaceAll(tc.saved, `{"label"`, `{"etag":"n1","label"`))
		if strings.Contains(tc.saved, "motion-detected") {
			answers["GET /endpoints?id="+url.QueryEscape(plugID)] = strings.ReplaceAll(flowAnswers()["GET /endpoints?id="+url.QueryEscape(lampID)], lampID, plugID)
		}
		fake := &fakeAPI{responses: answers}
		if _, stderr, err := runCLI(t, fake, append([]string{"flows", "edit", flowShort, "--idempotency-key", "one"}, tc.args...)...); err != nil {
			t.Errorf("%s: %v\n%s", name, err, stderr)
			continue
		}
		sent := saves(fake)
		if len(sent) != 1 || sent[0].etag != "f1" || sent[0].key != "one" || !sameJSON(t, sent[0].body, `{"flow":{"id":"`+flowID+`",`+tc.want+`}}`) {
			t.Errorf("%s: sent\n%v\nwant\n%s", name, sent, tc.want)
		}
	}
}

func TestFlowsEditRefusesWhatTheFlagsCannotSay(t *testing.T) {
	daily, hall, droid := lightFlow(morning, turnOn), lightFlow(switchNode(plugID, ""), turnOn), motionFlow("true")
	twoSteps := strings.Replace(daily, `"nodes":[`, `"nodes":[`+commandNode+turnOn+`}},`, 1)
	ownQuery := strings.Replace(hall, `"and"`, `"or"`, 1)
	for _, tc := range []struct {
		saved, want string
		args        []string
	}{
		{daily, "name something to change", nil},
		{daily, "--event is for a flow that an event starts", []string{"--event", "power.changed"}},
		{hall, "--cron is for a flow with a schedule", []string{"--cron", "0 7 * * *"}},
		{hall, "--tell is only for a flow that runs a droid", []string{"--tell", "Hello"}},
		{droid, "this flow runs a droid", []string{"--send", "turn-on"}},
		{droid, "could start each other forever", []string{"--event", "agent.session_finished"}},
		{droid, "--max-time can be at most 3m", []string{"--max-time", "4m"}},
		{droid, "--tell is empty", []string{"--tell", ""}},
		{daily, "--file is empty", []string{"--file", ""}},
		{daily, "--on is empty", []string{"--on", ""}},
		{daily, "--send is empty", []string{"--send", ""}},
		{hall, "--when is empty", []string{"--name", "Night", "--when", ""}},
		{hall, "--event is empty", []string{"--event", ""}},
		{hall, "--state is empty", []string{"--state", ""}},
		{droid, "--run-droid is empty", []string{"--run-droid", ""}},
		{daily, "Desk lamp doesn't take brightness/adjust-brightness", []string{"--send", "adjust-brightness", "brightnessDelta=5"}},
		{twoSteps, "more than one trigger or step", []string{"--cron", "0 8 * * *"}},
		{ownQuery, "this flow has a query of its own", []string{"--when", lampID}},
		{daily, "use --file alone, without --name", []string{"--file", "flow.json", "--name", "Night"}},
	} {
		fake := &fakeAPI{responses: lightAnswers(tc.saved)}
		_, _, err := runCLI(t, fake, append([]string{"flows", "edit", flowID}, tc.args...)...)
		if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), tc.want) || len(saves(fake)) != 0 {
			t.Errorf("%v: error %v, want %q, sent %v", tc.args, err, tc.want, saves(fake))
		}
	}
}

func TestFlowsEditTakesTheFileThatShowPrints(t *testing.T) {
	daily := lightFlow(morning, turnOn)
	document := strings.ReplaceAll(savedAs(daily), `{"label"`, `{"etag":"n1","label"`)
	write := func(content string) string {
		path := filepath.Join(t.TempDir(), "flow.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, tc := range map[string]struct{ file, etag string }{
		"with its version": {strings.Replace(document, `"etag":"f1"`, `"etag":"older"`, 1), "older"},
		"without one":      {`{` + daily + `}`, "f1"},
	} {
		fake := &fakeAPI{responses: lightAnswers(daily)}
		if _, stderr, err := runCLI(t, fake, "flows", "edit", flowID, "--file", write(tc.file)); err != nil {
			t.Errorf("%s: %v\n%s", name, err, stderr)
			continue
		}
		if sent := saves(fake); len(sent) != 1 || sent[0].etag != tc.etag || !sameJSON(t, sent[0].body, `{"flow":{"id":"`+flowID+`",`+daily+`}}`) {
			t.Errorf("%s: sent %v", name, sent)
		}
	}
	fake := &fakeAPI{responses: lightAnswers(daily)}
	_, _, err := runCLI(t, fake, "flows", "edit", flowID, "--file", write(strings.ReplaceAll(document, flowID, self+"/flows/other")))
	if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), "holds another flow") || len(saves(fake)) != 0 {
		t.Errorf("another flow: %v, sent %v", err, saves(fake))
	}
}

func runAnswers(fields, status string) map[string]string {
	run := `{"id":"` + flowRunID + `","flowId":"` + flowID + `","status":"` + status + `","startTime":"2026-12-31T08:00:00Z"}`
	answers := lightAnswers(fields)
	if fields == motionFlow("true") {
		maps.Copy(answers, flowAnswers())
	}
	maps.Copy(answers, map[string]string{
		"POST /" + flowID + "/runs":                `{"id":"` + flowRunID + `","status":"RUNNING"}`,
		"POST /" + flowID + "/runs/run-4/messages": `{}`,
		"GET /" + flowID + "/runs":                 `{"results":[` + run + `]}`,
		"GET /" + flowID + "/runs/run-4/messages":  `{"results":[]}`,
	})
	return answers
}

func TestFlowsRunSendsTheEventAndEndsTheRun(t *testing.T) {
	event := func(namespace, name, body string) string {
		return `{"triggers":[{"message":{"type":"` + capability + namespace + `/` + name + `","header":{"namespace":"` + capability + namespace + `","name":"` + name + `","version":"1.0"},"body":` + body + `}}]}`
	}
	for name, tc := range map[string]struct {
		saved string
		args  []string
		want  string
	}{
		"any state":   {lightFlow(switchNode(plugID, ""), turnOn), nil, event("power", "power", `{"value":"ON"}`)},
		"its state":   {lightFlow(switchNode(plugID, "OFF"), turnOn), nil, event("power", "power", `{"value":"OFF"}`)},
		"a given one": {lightFlow(switchNode(plugID, ""), turnOn), []string{"--body", `{"value":"OFF"}`}, event("power", "power", `{"value":"OFF"}`)},
		"motion":      {motionFlow("true"), nil, event("motion-sensor", "motion-detected", `{"value":"DETECTED"}`)},
	} {
		fake := &fakeAPI{responses: runAnswers(tc.saved, "COMPLETED")}
		_, stderr, err := runCLI(t, fake, append([]string{"flows", "run", flowShort, "--idempotency-key", "one"}, tc.args...)...)
		if err != nil || stderr != "" {
			t.Errorf("%s: %v\n%s", name, err, stderr)
			continue
		}
		sent := saves(fake)
		if len(sent) != 2 || sent[0].path != "/"+flowID+"/runs" || sent[0].key != "one" || !sameJSON(t, sent[0].body, tc.want) {
			t.Errorf("%s: sent %v\nwant %s", name, sent, tc.want)
			continue
		}
		if sent[1].path != "/"+flowID+"/runs/run-4/messages" || !sameJSON(t, sent[1].body, `{"message":{"type":"port1/systems/zero/messages/flow/terminate","header":{"namespace":"`+capability+`flows","name":"control","version":"1.0"},"body":{}},"target":{"type":"FLOW_RUN"}}`) {
			t.Errorf("%s: ended with %v", name, sent[1])
		}
	}
}

func TestFlowsRunSaysWhenNothingCanStart(t *testing.T) {
	hall := lightFlow(switchNode(plugID, ""), turnOn)
	for want, tc := range map[string]struct {
		saved string
		args  []string
	}{
		"can't be started by hand":   {lightFlow(morning, turnOn), nil},
		"this flow is off":           {strings.Replace(hall, `"enabled":true`, `"enabled":false`, 1), nil},
		"--body must be a JSON":      {hall, []string{"--body", "[]"}},
		"names no single event":      {strings.Replace(hall, `"and"`, `"or"`, 1), nil},
		"give --body, what the even": {strings.ReplaceAll(hall, `"value":"power"`, `"value":"warning"`), nil},
	} {
		fake := &fakeAPI{responses: runAnswers(tc.saved, "COMPLETED")}
		_, _, err := runCLI(t, fake, append([]string{"flows", "run", flowID}, tc.args...)...)
		if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), want) || len(saves(fake)) != 0 {
			t.Errorf("error %v, want %q, sent %v", err, want, saves(fake))
		}
	}
	stdout, _, err := runCLI(t, &fakeAPI{responses: runAnswers(hall, "FAILED")}, "flows", "run", flowID)
	if exitcode.Code(err) == 0 || !strings.Contains(stdout, "failed") {
		t.Errorf("a failed run: error %v, printed %s", err, stdout)
	}
}
