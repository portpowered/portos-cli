package flows

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/events"
	"github.com/portpowered/portos-cli/internal/commands/message"
)

// DeviceCommand is a command for a device, written the way that port message takes it.
type DeviceCommand struct {
	// Name is empty when the flow doesn't send one.
	Name string
	Args []string
	// Body is the whole message body as JSON; nil when it wasn't given.
	Body *string
}

func (d DeviceCommand) detailed() bool { return len(d.Args) > 0 || d.Body != nil }

// sendSettings are the settings of an endpoint-dispatch step.
type sendSettings struct {
	EndpointID string       `json:"endpointId"`
	Message    *api.Message `json:"message,omitempty"`
}

// actionNode builds the step of a new flow.
func (c *Command) actionNode(ctx context.Context, params CreateParams) (api.FlowNodeInput, error) {
	if params.Send.Name == "" {
		return c.runAgentNode(ctx, params)
	}
	on, _, err := c.owned(ctx, params.On, deviceKind)
	if err != nil {
		return api.FlowNodeInput{}, err
	}
	command, err := c.command(ctx, on, params.Send)
	if err != nil {
		return api.FlowNodeInput{}, err
	}
	return newNode("command", sendCommand, sendSettings{EndpointID: on, Message: &command}, "ingress-0", "in", "egress-0", "out")
}

// command turns a command line into the message to save, and refuses one that the device can't take.
// The flow would fail later, when nobody looks.
func (c *Command) command(ctx context.Context, device string, command DeviceCommand) (api.Message, error) {
	params := message.RunParams{EndpointID: device, Command: command.Name, Args: command.Args}
	if command.Body != nil {
		params.Body, params.BodySet = *command.Body, true
	}
	composed, err := message.Compose(ctx, c.client, params)
	if err != nil {
		return composed, err
	}
	return composed, c.refuseUntakeable(ctx, device, *composed.Header)
}

// refuseUntakeable looks for the command among the messages that the device lists, which is how the server
// finds a route for it. The command passes when the device can't be read: the server still decides.
func (c *Command) refuseUntakeable(ctx context.Context, device string, header api.MessageHeader) error {
	endpoint, err := c.watch().Endpoint(ctx, device)
	if err != nil || slices.ContainsFunc(endpoint.Interfaces, func(offered api.ApplicationInterface) bool {
		return offered.Name == header.Namespace && slices.ContainsFunc(resource.ValueOr(offered.Messages, nil),
			func(message api.ApplicationInterfaceMessage) bool { return message.Name == header.Name })
	}) {
		return nil
	}
	return invalid("%s doesn't take %s. See what it takes with 'port message list-commands %s'", endpoint.Name.Value, commandName(header), device)
}

func commandName(header api.MessageHeader) string {
	return path.Base(header.Namespace) + "/" + header.Name
}

// runSettings checks the flags of a run-agent step that were given and puts them into its settings.
func (c *Command) runSettings(ctx context.Context, settings *runAgentSettings, params CreateParams) error {
	if params.given("cooldown") {
		cooldown, err := durationFlag("cooldown", params.Cooldown, 0)
		if err != nil {
			return err
		}
		settings.Cooldown = isoDuration(cooldown)
	}
	var longest time.Duration
	if params.MaxTime != "" {
		var err error
		if longest, err = durationFlag("max-time", params.MaxTime, time.Second); err != nil {
			return err
		}
	}
	if params.given("max-time") {
		settings.MaxDuration = ""
	}
	if params.On != "" {
		on, _, err := c.owned(ctx, params.On, deviceKind)
		if err != nil {
			return err
		}
		settings.EndpointID = on
	}
	if params.RunDroid != "" {
		settings.AgentID = params.RunDroid
	}
	if params.Tell != "" {
		settings.Instruction = params.Tell
	}
	if params.RunDroid == "" && longest == 0 {
		return nil
	}
	agent, err := c.agent(ctx, settings.AgentID)
	if err != nil {
		return fmt.Errorf("failed to read the droid %s: %w", settings.AgentID, err)
	}
	if limit := longestRun(agent); limit > 0 && longest > limit {
		return invalid("--max-time can be at most %s for %s", shortDuration(limit), runtimeName(agent))
	}
	if longest > 0 {
		settings.MaxDuration = isoDuration(longest)
	}
	return nil
}

func (c *Command) runAgentNode(ctx context.Context, params CreateParams) (api.FlowNodeInput, error) {
	settings := runAgentSettings{Cooldown: isoDuration(defaultCooldown)}
	if err := c.runSettings(ctx, &settings, params); err != nil {
		return api.FlowNodeInput{}, err
	}
	return newNode("droid", runAgent, settings, "ingress-0", "in", "egress-0", "out")
}

// States that --state takes, as the words of the API. Any state is no term in the query.
var powerStates = map[string]string{"on": string(api.PowerStateOn), "off": string(api.PowerStateOff), "any": ""}

const stateKey = "body.value"

// powerState reads --state, which only the event power.changed has.
func powerState(given string, event events.Event) (string, error) {
	if given == "" {
		return "", nil
	}
	state, known := powerStates[given]
	if !known {
		return "", invalid("--state must be on, off or any, not %q", given)
	}
	if event.Name != events.PowerChanged {
		return "", invalid("--state is only for %s", events.PowerChanged)
	}
	return state, nil
}

// eventQuery waits for the event on one device, and for one new state unless it is empty.
func eventQuery(event events.Event, device, state string) *api.Query {
	query := event.QueryFor(device)
	if state != "" {
		key := stateKey
		*query.And = append(*query.And, api.Query{Match: &api.QueryComparator{Key: &key, Value: &state}})
	}
	return query
}

// sendText describes an endpoint-dispatch step. A sound in the body can be long, so that is cut.
func (c *Command) sendText(ctx context.Context, settings sendSettings) string {
	device := c.deviceName(ctx, settings.EndpointID)
	if settings.Message == nil || settings.Message.Header == nil {
		return "the message that started the flow, to " + device
	}
	text := commandName(*settings.Message.Header)
	if len(settings.Message.Body) > 0 {
		if body, err := json.Marshal(settings.Message.Body); err == nil {
			text += " " + shorten(string(body))
		}
	}
	return text + " to " + device
}

func shorten(text string) string {
	const longest = 80
	if letters := []rune(text); len(letters) > longest {
		return string(letters[:longest]) + "..."
	}
	return text
}
