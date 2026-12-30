package flows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/events"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// lookFirst is what a droid does at a camera when nothing else is said. Motion alone doesn't mean that
// somebody waits.
const lookFirst = "Look first. If somebody is waiting, greet them and help them."

const maxFileBytes = 1 << 20

// CreateParams contains the flags of flows create.
type CreateParams struct {
	Name, When, Event, Cron, Timezone, RunDroid, On, Tell, MaxTime, Cooldown, File, IdempotencyKey string
	Disabled                                                                                       bool
	// Given names the flags that describe a flow and that the user set.
	Given []string
	// Notices receives a hint when the saved flow cannot fire yet; nil prints none.
	Notices io.Writer
}

func invalid(format string, args ...any) error {
	return exitcode.NewInvalidArgument(fmt.Errorf(format, args...))
}

// Create saves a flow with one trigger that runs one droid, or the flow in a file.
func (c *Command) Create(ctx context.Context, params CreateParams) error {
	input, err := c.input(ctx, params)
	if err != nil {
		return err
	}
	flow, err := c.save(ctx, input, client.WriteOptions{IdempotencyKey: resource.KeyOrNew(params.IdempotencyKey)})
	if err != nil {
		return fmt.Errorf("failed to create the flow: %w", err)
	}
	if err := c.print(ctx, flow); err != nil {
		return err
	}
	c.warn(ctx, flow, params.Notices)
	return nil
}

func (c *Command) input(ctx context.Context, params CreateParams) (any, error) {
	if params.File != "" {
		if others := slices.DeleteFunc(slices.Clone(params.Given), func(flag string) bool { return flag == "file" }); len(others) > 0 {
			return nil, invalid("use --file alone, without --%s", strings.Join(others, ", --"))
		}
		return readFlow(params.File)
	}
	if params.Name == "" || params.RunDroid == "" {
		return nil, invalid("--name and --run-droid are required, except with --file")
	}
	name, err := resource.PlainName(params.Name)
	if err != nil {
		return nil, err
	}
	trigger, event, err := c.triggerNode(ctx, &params)
	if err != nil {
		return nil, err
	}
	action, err := c.runAgentNode(ctx, params)
	if err != nil {
		return nil, err
	}
	// Asked last, so a mistake in a flag is reported without it.
	if event != nil {
		if err := c.watch().RefuseUnoffered(ctx, params.When, *event); err != nil {
			return nil, err
		}
	}
	on := !params.Disabled
	links := []api.FlowLink{{
		Id:     *trigger.Label + "-to-" + *action.Label,
		Source: &api.FlowLinkVertex{NodeLabel: trigger.Label, PortLabel: &(*trigger.NodePorts)[len(*trigger.NodePorts)-1].Label},
		Target: &api.FlowLinkVertex{NodeLabel: action.Label, PortLabel: &(*action.NodePorts)[0].Label},
	}}
	return api.FlowInput{Name: name, Enabled: &on, Nodes: &[]api.FlowNodeInput{trigger, action}, Links: &links}, nil
}

// triggerNode builds the trigger and fills in the settings that depend on it. The event is nil for a schedule.
func (c *Command) triggerNode(ctx context.Context, params *CreateParams) (api.FlowNodeInput, *events.Event, error) {
	var none api.FlowNodeInput
	if params.Cron != "" {
		if params.When != "" || params.Event != "" {
			return none, nil, invalid("use --cron, or --when with --event")
		}
		if params.On == "" || params.Tell == "" {
			return none, nil, invalid("a schedule needs --on, the device the droid uses, and --tell, what to do")
		}
		zone := params.Timezone
		if zone == "" {
			var err error
			if zone, err = c.timezone(); err != nil {
				return none, nil, err
			}
		}
		node, err := newNode("schedule", scheduler, schedule{Cron: params.Cron, Timezone: zone}, "schedule-out", "out")
		return node, nil, err
	}
	if params.Timezone != "" {
		return none, nil, invalid("--timezone needs --cron")
	}
	if params.When == "" || params.Event == "" {
		return none, nil, invalid("say what starts the flow: --when <endpoint-id> with --event, or --cron. Events: %s", events.Names())
	}
	event, err := c.watch().Named(params.Event)
	if err != nil {
		return none, nil, err
	}
	if event.Name == events.SessionFinished {
		return none, nil, invalid("%s can't run a droid, because two droids could start each other forever", event.Name)
	}
	if params.When, _, err = c.owned(ctx, params.When, deviceKind); err != nil {
		return none, nil, err
	}
	if params.On == "" {
		params.On = params.When
	}
	if params.Tell == "" {
		if event.Name != events.MotionDetected && event.Name != events.DoorbellChime {
			return none, nil, invalid("--tell is required for %s: say what the droid should do", event.Name)
		}
		params.Tell = lookFirst
	}
	node, err := newNode("event", messageSource, map[string]any{"query": event.QueryFor(params.When)}, "ingress-0", "in", "egress-0", "out")
	return node, &event, err
}

func (c *Command) runAgentNode(ctx context.Context, params CreateParams) (api.FlowNodeInput, error) {
	var none api.FlowNodeInput
	cooldown, err := durationFlag("cooldown", params.Cooldown, 0)
	if err != nil {
		return none, err
	}
	var longest time.Duration
	if params.MaxTime != "" {
		if longest, err = durationFlag("max-time", params.MaxTime, time.Second); err != nil {
			return none, err
		}
	}
	on, _, err := c.owned(ctx, params.On, deviceKind)
	if err != nil {
		return none, err
	}
	agent, err := c.agent(ctx, params.RunDroid)
	if err != nil {
		return none, fmt.Errorf("failed to read the droid %s: %w", params.RunDroid, err)
	}
	settings := runAgentSettings{AgentID: params.RunDroid, EndpointID: on, Instruction: params.Tell, Cooldown: isoDuration(cooldown)}
	if limit := longestRun(agent); limit > 0 && longest > limit {
		return none, invalid("--max-time can be at most %s for %s", shortDuration(limit), runtimeName(agent))
	}
	if longest > 0 {
		settings.MaxDuration = isoDuration(longest)
	}
	return newNode("droid", runAgent, settings, "ingress-0", "in", "egress-0", "out")
}

// newNode builds a node. Its ports are pairs of a label and a direction.
func newNode(label, kind string, settings any, ports ...string) (api.FlowNodeInput, error) {
	raw, err := json.Marshal(settings)
	if err != nil {
		return api.FlowNodeInput{}, err
	}
	var properties map[string]any
	if err := json.Unmarshal(raw, &properties); err != nil {
		return api.FlowNodeInput{}, err
	}
	var nodePorts []api.FlowNodePort
	for pair := range slices.Chunk(ports, 2) {
		nodePorts = append(nodePorts, api.FlowNodePort{Id: pair[0], Label: pair[0], Directionality: &pair[1]})
	}
	return api.FlowNodeInput{Label: &label, Type: &kind, NodePorts: &nodePorts, Properties: &properties}, nil
}

// readFlow reads a new flow from a file: the flow itself, or the body of POST /flows, which names it "flow".
// The server checks what is in it.
func readFlow(path string) (map[string]json.RawMessage, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, exitcode.NewInvalidArgument(err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxFileBytes {
		return nil, exitcode.NewInvalidArgument(errors.New("the flow is larger than 1 MiB"))
	}
	var flow map[string]json.RawMessage
	if err := json.Unmarshal(raw, &flow); err != nil {
		return nil, invalid("%s must hold one flow as a JSON object: %w", path, err)
	}
	if inner, wrapped := flow["flow"]; wrapped && len(flow) == 1 {
		flow = nil
		if err := json.Unmarshal(inner, &flow); err != nil {
			return nil, invalid("\"flow\" in %s must be a JSON object: %w", path, err)
		}
	}
	if len(flow) == 0 {
		return nil, invalid("%s holds no flow", path)
	}
	if _, saved := flow["id"]; saved {
		return nil, invalid("%s holds a saved flow. To create a copy, remove its id, etag and ownerId", path)
	}
	return flow, nil
}
