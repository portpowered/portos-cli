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
	Name, When, Event, State, Cron, Timezone, RunDroid, On, Tell, MaxTime, Cooldown, File, IdempotencyKey string
	Disabled                                                                                              bool
	// Send is the command that the flow sends, in place of running a droid.
	Send DeviceCommand
	// Given names the flags that describe a flow and that the user set.
	Given []string
	// Notices receives a hint when the saved flow cannot fire yet; nil prints none.
	Notices io.Writer
}

func (p CreateParams) given(flag string) bool { return slices.Contains(p.Given, flag) }

// refuse names the first of the flags that the user set, or returns nil.
func (p CreateParams) refuse(reason string, flags ...string) error {
	for _, flag := range flags {
		if p.given(flag) {
			return invalid("--%s %s", flag, reason)
		}
	}
	return nil
}

// refuseEmpty catches an unset variable in a script, which would otherwise count as a flag left out.
// An empty --max-time means the longest run of the droid, and --name and --cooldown check themselves.
func (p CreateParams) refuseEmpty() error {
	for _, flag := range []struct{ name, value string }{
		{"file", p.File}, {"when", p.When}, {"event", p.Event}, {"state", p.State}, {"cron", p.Cron}, {"timezone", p.Timezone},
		{"run-droid", p.RunDroid}, {"send", p.Send.Name}, {"on", p.On}, {"tell", p.Tell},
	} {
		if flag.value == "" && p.given(flag.name) {
			return invalid("--%s is empty", flag.name)
		}
	}
	return nil
}

func invalid(format string, args ...any) error {
	return exitcode.NewInvalidArgument(fmt.Errorf(format, args...))
}

// Create saves a flow with one trigger that runs one droid or sends one command, or the flow in a file.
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
	if err := params.refuseEmpty(); err != nil {
		return nil, err
	}
	if params.File != "" {
		if err := params.fileAlone(); err != nil {
			return nil, err
		}
		flow, err := readFlow(params.File)
		if _, saved := flow["id"]; saved && err == nil {
			return nil, invalid("%s holds a saved flow. To change it, use port flows edit. To create a copy, remove its id, etag and ownerId", params.File)
		}
		return flow, err
	}
	if params.Name == "" || (params.RunDroid == "") == (params.Send.Name == "") {
		return nil, invalid("--name and either --run-droid or --send are required, except with --file")
	}
	if err := params.checkAction(); err != nil {
		return nil, err
	}
	name, err := resource.PlainName(params.Name)
	if err != nil {
		return nil, err
	}
	trigger, event, err := c.triggerNode(ctx, &params)
	if err != nil {
		return nil, err
	}
	action, err := c.actionNode(ctx, params)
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

func (p CreateParams) fileAlone() error {
	others := slices.DeleteFunc(slices.Clone(p.Given), func(flag string) bool { return flag == "file" })
	if len(others) > 0 {
		return invalid("use --file alone, without --%s", strings.Join(others, ", --"))
	}
	if len(p.Send.Args) > 0 {
		return invalid("use --file alone, without %s", strings.Join(p.Send.Args, " "))
	}
	return nil
}

// checkAction refuses the settings of the other kind of action.
func (p CreateParams) checkAction() error {
	if p.Send.Name != "" {
		if err := p.refuse("is only for a flow that runs a droid", "tell", "max-time", "cooldown"); err != nil {
			return err
		}
		if p.On == "" {
			return invalid("--send needs --on, the device that gets the command")
		}
		return nil
	}
	if p.Send.detailed() {
		return invalid("arguments and --body belong to a command; add --send")
	}
	return nil
}

// triggerNode builds the trigger and fills in the settings that depend on it. The event is nil for a schedule.
func (c *Command) triggerNode(ctx context.Context, params *CreateParams) (api.FlowNodeInput, *events.Event, error) {
	var none api.FlowNodeInput
	if params.Cron != "" {
		if params.When != "" || params.Event != "" {
			return none, nil, invalid("use --cron, or --when with --event")
		}
		if params.State != "" {
			return none, nil, invalid("--state is only for %s", events.PowerChanged)
		}
		if params.Send.Name == "" && (params.On == "" || params.Tell == "") {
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
	state, err := powerState(params.State, event)
	if err != nil {
		return none, nil, err
	}
	if params.When, _, err = c.owned(ctx, params.When, deviceKind); err != nil {
		return none, nil, err
	}
	if params.Send.Name == "" {
		if err := droidDefaults(params, event); err != nil {
			return none, nil, err
		}
	}
	node, err := newNode("event", messageSource, map[string]any{"query": eventQuery(event, params.When, state)}, "ingress-0", "in", "egress-0", "out")
	return node, &event, err
}

// droidDefaults fills in what a droid does at the device that sent the event.
func droidDefaults(params *CreateParams, event events.Event) error {
	if err := refuseDroidLoop(event); err != nil {
		return err
	}
	if params.On == "" {
		params.On = params.When
	}
	if params.Tell == "" {
		if event.Name != events.MotionDetected && event.Name != events.DoorbellChime {
			return invalid("--tell is required for %s: say what the droid should do", event.Name)
		}
		params.Tell = lookFirst
	}
	return nil
}

func refuseDroidLoop(event events.Event) error {
	if event.Name == events.SessionFinished {
		return invalid("%s can't run a droid, because two droids could start each other forever", event.Name)
	}
	return nil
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

// readFlow reads a flow from a file: the flow itself, or the body of POST /flows, which names it "flow".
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
	if err := dropNodeEtags(flow); err != nil {
		return nil, invalid("\"nodes\" in %s must be a list of objects: %w", path, err)
	}
	return flow, nil
}
