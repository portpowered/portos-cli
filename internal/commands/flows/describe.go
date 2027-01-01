package flows

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/events"
)

const (
	messageSource = "message-source"
	scheduler     = "scheduler"
	runAgent      = "run-agent"
	sendCommand   = "endpoint-dispatch"

	// defaultCooldown is what a run-agent step without a cooldown uses.
	defaultCooldown = 5 * time.Minute
)

// wording says what an event looks like at a device, and what to call it as a cause.
type wording struct{ happens, cause string }

var wordings = map[string]wording{
	events.PowerChanged:    {"%s turns on or off", "The switch"},
	events.DoorbellChime:   {"%s rings", "The doorbell"},
	events.MotionDetected:  {"%s sees motion", "Motion"},
	events.ButtonPressed:   {"%s is pressed", "The button"},
	events.SessionFinished: {"a droid on %s is done", "A droid that is done"},
}

// runAgentSettings are the settings of a run-agent step.
type runAgentSettings struct {
	AgentID     string `json:"agentId"`
	EndpointID  string `json:"endpointId"`
	Instruction string `json:"instruction,omitempty"`
	MaxDuration string `json:"maxDuration,omitempty"`
	Cooldown    string `json:"cooldown,omitempty"`
}

type schedule struct {
	Cron           string `json:"cron,omitempty"`
	RecurrenceRule string `json:"recurrenceRule,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
}

// trigger is everything that starts a flow.
type trigger struct {
	queries   []*api.Query
	schedules []schedule
}

func nodesOf(flow api.Flow, kind string) []api.FlowNode {
	var found []api.FlowNode
	for _, node := range resource.ValueOr(flow.Nodes, nil) {
		if resource.ValueOr(node.Type, "") == kind {
			found = append(found, node)
		}
	}
	return found
}

// settingsOf reads the settings of one node. One that doesn't fit stays empty.
func settingsOf[T any](node api.FlowNode) T {
	var settings T
	if raw, err := json.Marshal(node.Properties); err == nil {
		_ = json.Unmarshal(raw, &settings)
	}
	return settings
}

func triggerOf(flow api.Flow) trigger {
	var found trigger
	for _, node := range nodesOf(flow, messageSource) {
		query := settingsOf[struct {
			Query api.Query `json:"query"`
		}](node).Query
		found.queries = append(found.queries, &query)
	}
	for _, node := range nodesOf(flow, scheduler) {
		found.schedules = append(found.schedules, settingsOf[schedule](node))
	}
	return found
}

// cause names what starts the flow as the start of a sentence, and whether it is one thing.
func (t trigger) cause() (string, bool) {
	switch {
	case len(t.queries)+len(t.schedules) == 0:
		return "", false
	case len(t.queries)+len(t.schedules) > 1:
		return "Its triggers", false
	case len(t.schedules) == 1:
		return "Its schedule", true
	}
	if event, known := events.Matching(t.queries[0]); known {
		return wordings[event.Name].cause, true
	}
	return "Its event", true
}

// device returns the one device whose event starts the flow, or "".
func (t trigger) device() string {
	if len(t.queries) != 1 || len(t.schedules) > 0 {
		return ""
	}
	return events.TermIn(t.queries[0], "endpoint.id")
}

func (s schedule) text() string {
	when := "cron " + s.Cron
	if s.Cron == "" {
		when = s.RecurrenceRule
	}
	if s.Timezone == "" {
		return when + " (UTC)"
	}
	return when + " (" + s.Timezone + ")"
}

func (c *Command) triggerText(ctx context.Context, t trigger) string {
	var whens []string
	for _, query := range t.queries {
		event, known := events.Matching(query)
		device := events.TermIn(query, "endpoint.id")
		if !known || device == "" {
			whens = append(whens, "an event that its query names")
			continue
		}
		happens := wordings[event.Name].happens
		if state := events.TermIn(query, stateKey); event.Name == events.PowerChanged && state != "" {
			happens = "%s turns " + strings.ToLower(state)
		}
		whens = append(whens, fmt.Sprintf(happens, c.deviceName(ctx, device)))
	}
	for _, schedule := range t.schedules {
		whens = append(whens, schedule.text())
	}
	if len(whens) == 0 {
		return "a program starts it"
	}
	return strings.Join(whens, ", or ")
}

// deviceName is the ID when the name can't be read.
func (c *Command) deviceName(ctx context.Context, id string) string {
	if endpoint, err := c.watch().Endpoint(ctx, id); err == nil && endpoint.Name.Value != "" {
		return endpoint.Name.Value
	}
	return id
}

func (c *Command) print(ctx context.Context, flow api.Flow) error {
	if c.output.IsJSON() {
		return c.output.Print(flow)
	}
	started := triggerOf(flow)
	lines := []string{flow.Id, "  name:     " + flow.Name.Value, "  status:   " + status(flow), "  when:     " + c.triggerText(ctx, started)}
	var others []string
	actions := 0
	for _, node := range resource.ValueOr(flow.Nodes, nil) {
		switch kind := resource.ValueOr(node.Type, ""); kind {
		case messageSource, scheduler:
		case runAgent:
			actions++
			lines = append(lines, c.runLines(ctx, settingsOf[runAgentSettings](node), started.device())...)
		case sendCommand:
			actions++
			lines = append(lines, "  send:     "+c.sendText(ctx, settingsOf[sendSettings](node)))
		default:
			others = append(others, kind)
		}
	}
	if len(others) > 0 {
		lines = append(lines, "  steps:    "+strings.Join(others, ", "))
	} else if actions == 0 {
		lines = append(lines, "  steps:    none")
	}
	return c.output.Print(strings.Join(lines, "\n"))
}

// runLines describe one run-agent step. The device is left out when it is the one that sends the event.
func (c *Command) runLines(ctx context.Context, settings runAgentSettings, trigger string) []string {
	lines := []string{"  run:      " + c.runText(ctx, settings)}
	if settings.EndpointID != "" && settings.EndpointID != trigger {
		lines = append(lines, "  on:       "+c.deviceName(ctx, settings.EndpointID))
	}
	cooldown, err := parseISODuration(settings.Cooldown)
	if settings.Cooldown == "" {
		cooldown, err = defaultCooldown, nil
	}
	text := shortDuration(cooldown)
	if err != nil {
		text = settings.Cooldown
	} else if cooldown == 0 {
		text = "none"
	}
	return append(lines, "  cooldown: "+text)
}

// runText names the droid, its runtime and its longest run. What can't be read is left out.
func (c *Command) runText(ctx context.Context, settings runAgentSettings) string {
	agent, err := c.agent(ctx, settings.AgentID)
	if err != nil {
		return settings.AgentID
	}
	text := fmt.Sprintf("%s (%s)", agent.Name.Value, runtimeName(agent))
	longest := longestRun(agent)
	if given, err := parseISODuration(settings.MaxDuration); err == nil {
		longest = given
	}
	if longest > 0 {
		text += ", up to " + shortDuration(longest)
	}
	return text
}

func (c *Command) agent(ctx context.Context, id string) (api.Agent, error) {
	var agent api.Agent
	path, err := resource.OwnedPath(id, agentKind)
	if err != nil {
		return agent, err
	}
	return agent, c.client.Resources().Read(ctx, path, nil, &agent)
}

// longestRun is the longest session of the droid's runtime, or 0 when the server doesn't say.
func longestRun(agent api.Agent) time.Duration {
	return time.Duration(resource.ValueOr(agent.MaxSessionSeconds, 0)) * time.Second
}

// runtimeName writes GPT_LIVE as gpt-live, the way the droid commands take it.
func runtimeName(agent api.Agent) string {
	return strings.ReplaceAll(strings.ToLower(string(agent.ModelRuntime)), "_", "-")
}
