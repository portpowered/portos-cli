package flows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/events"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

const useFile = "Save it with 'port flows show %s --json > flow.json', change the file and use --file"

// EditParams contains the flags of flows edit. They mean what they mean for flows create.
type EditParams struct {
	CreateParams
	ID string
}

// Edit changes what the flags name and keeps the rest, or replaces the flow with the one in a file.
func (c *Command) Edit(ctx context.Context, params EditParams) error {
	id, path, err := c.owned(ctx, params.ID, flowKind)
	if err != nil {
		return err
	}
	if len(params.Given) == 0 && !params.Send.detailed() {
		return invalid("name something to change, such as --name, --cron or --send, or use --file")
	}
	if err := params.refuseEmpty(); err != nil {
		return err
	}
	params.ID = id
	var flow api.Flow
	if params.File != "" {
		flow, err = c.replace(ctx, path, params)
	} else {
		flow, err = c.change(ctx, path, params.IdempotencyKey, func(flow api.Flow, fields map[string]json.RawMessage) (bool, error) {
			return true, c.editFields(ctx, params, flow, fields)
		})
	}
	if usage := (*exitcode.InvalidArgumentError)(nil); errors.As(err, &usage) {
		return err
	}
	if err != nil {
		return fmt.Errorf("failed to change the flow: %w", err)
	}
	if err := c.print(ctx, flow); err != nil {
		return err
	}
	c.warn(ctx, flow, params.Notices)
	return nil
}

// replace saves the flow in a file over the saved one. A file with an etag only replaces that version.
func (c *Command) replace(ctx context.Context, path string, params EditParams) (api.Flow, error) {
	var none api.Flow
	if err := params.fileAlone(); err != nil {
		return none, err
	}
	fields, err := readFlow(params.File)
	if err != nil {
		return none, err
	}
	var file struct {
		ID   string `json:"id"`
		Etag string `json:"etag"`
	}
	for name, field := range map[string]*string{"id": &file.ID, "etag": &file.Etag} {
		if raw, given := fields[name]; given {
			if err := json.Unmarshal(raw, field); err != nil {
				return none, invalid("%q in %s must be a text", name, params.File)
			}
		}
	}
	if file.ID != "" && file.ID != params.ID {
		return none, invalid("%s holds another flow: %s", params.File, file.ID)
	}
	if file.Etag == "" {
		if file.Etag, err = resource.EtagAt(c.client, path)(ctx); err != nil {
			return none, err
		}
	}
	delete(fields, "etag")
	delete(fields, "ownerId")
	if fields["id"], err = json.Marshal(params.ID); err != nil {
		return none, err
	}
	return c.save(ctx, fields, client.WriteOptions{Etag: file.Etag, IdempotencyKey: resource.KeyOrNew(params.IdempotencyKey)})
}

// editFields puts the flags into the document of a saved flow.
func (c *Command) editFields(ctx context.Context, params EditParams, flow api.Flow, fields map[string]json.RawMessage) error {
	if params.given("name") {
		name, err := resource.PlainName(params.Name)
		if err != nil {
			return err
		}
		if fields["name"], err = json.Marshal(name); err != nil {
			return err
		}
	}
	triggers := params.givenAny("when", "event", "state", "cron", "timezone")
	actions := params.givenAny("run-droid", "on", "tell", "max-time", "cooldown", "send") || params.Send.detailed()
	if !triggers && !actions {
		return nil
	}
	trigger, action, err := oneOfEach(flow, params.ID)
	if err != nil {
		return err
	}
	// The document keeps what this version of the CLI doesn't know about a node.
	var nodes []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(fields["nodes"]))
	decoder.UseNumber()
	if err := decoder.Decode(&nodes); err != nil {
		return fmt.Errorf("the server sent a flow that can't be read: %w", err)
	}
	all := *flow.Nodes
	before := triggerOf(flow).device()
	if triggers {
		if params.When != "" {
			if params.When, _, err = c.owned(ctx, params.When, deviceKind); err != nil {
				return err
			}
		}
		if err := c.editTrigger(ctx, params, all[trigger], kindOf(all[action]), propertiesOf(nodes[trigger])); err != nil {
			return err
		}
	}
	// A droid at the device that sends the event goes along to the new one.
	if params.On == "" && params.When != "" && kindOf(all[action]) == runAgent && settingsOf[runAgentSettings](all[action]).EndpointID == before && before != "" {
		params.On, actions = params.When, true
	}
	if actions {
		if err := c.editAction(ctx, params, all[action], propertiesOf(nodes[action])); err != nil {
			return err
		}
	}
	fields["nodes"], err = json.Marshal(nodes)
	return err
}

func (p CreateParams) givenAny(flags ...string) bool {
	for _, flag := range flags {
		if p.given(flag) {
			return true
		}
	}
	return false
}

func kindOf(node api.FlowNode) string { return resource.ValueOr(node.Type, "") }

// propertiesOf returns the settings of a node to change in place.
func propertiesOf(node map[string]any) map[string]any {
	properties, _ := node["properties"].(map[string]any)
	if properties == nil {
		properties = map[string]any{}
		node["properties"] = properties
	}
	return properties
}

// oneOfEach finds the trigger and the step of a flow that has one of each. Flags can't say which one of
// several they mean.
func oneOfEach(flow api.Flow, id string) (trigger, action int, err error) {
	trigger, action = -1, -1
	for i, node := range resource.ValueOr(flow.Nodes, nil) {
		place := &action
		if kind := kindOf(node); kind == messageSource || kind == scheduler {
			place = &trigger
		}
		if *place >= 0 {
			return 0, 0, invalid("this flow has more than one trigger or step, so the flags can only change its name. "+useFile, id)
		}
		*place = i
	}
	if trigger < 0 || action < 0 {
		return 0, 0, invalid("this flow has no trigger or no step, so the flags can only change its name. "+useFile, id)
	}
	return trigger, action, nil
}

func (c *Command) editTrigger(ctx context.Context, params EditParams, node api.FlowNode, action string, properties map[string]any) error {
	if kindOf(node) == scheduler {
		if err := params.refuse("is for a flow that an event starts, and this one has a schedule. Create a new flow instead", "when", "event", "state"); err != nil {
			return err
		}
		if params.given("cron") {
			properties["cron"] = params.Cron
			delete(properties, "recurrenceRule")
		}
		if params.given("timezone") {
			properties["timezone"] = params.Timezone
		}
		return nil
	}
	if err := params.refuse("is for a flow with a schedule, and an event starts this one. Create a new flow instead", "cron", "timezone"); err != nil {
		return err
	}
	query, err := c.editedQuery(ctx, params, triggerOf(api.Flow{Nodes: &[]api.FlowNode{node}}).queries[0], action)
	if err != nil {
		return err
	}
	properties["query"] = query
	return nil
}

// editedQuery fills in what the flags leave out from the saved query, if that is one that the flags can write.
func (c *Command) editedQuery(ctx context.Context, params EditParams, saved *api.Query, action string) (*api.Query, error) {
	event, known := events.Matching(saved)
	device, state := events.TermIn(saved, "endpoint.id"), events.TermIn(saved, stateKey)
	known = known && reflect.DeepEqual(saved, eventQuery(event, device, state))
	if !known && (params.When == "" || params.Event == "") {
		return nil, invalid("this flow has a query of its own. Give both --when and --event to replace it. To change the query, "+useFile, params.ID)
	}
	if params.When != "" {
		device = params.When
	}
	if params.Event != "" {
		named, err := c.watch().Named(params.Event)
		if err != nil {
			return nil, err
		}
		if !known || named.Name != event.Name {
			state = ""
		}
		event = named
	}
	if params.State != "" {
		var err error
		if state, err = powerState(params.State, event); err != nil {
			return nil, err
		}
	}
	if action == runAgent {
		if err := refuseDroidLoop(event); err != nil {
			return nil, err
		}
	}
	return eventQuery(event, device, state), c.watch().RefuseUnoffered(ctx, device, event)
}

func (c *Command) editAction(ctx context.Context, params EditParams, node api.FlowNode, properties map[string]any) error {
	switch kindOf(node) {
	case runAgent:
		if params.given("send") || params.Send.detailed() {
			return invalid("this flow runs a droid. Create a new flow to send a command")
		}
		settings := settingsOf[runAgentSettings](node)
		if err := c.runSettings(ctx, &settings, params.CreateParams); err != nil {
			return err
		}
		return overwrite(properties, settings, "agentId", "endpointId", "instruction", "maxDuration", "cooldown")
	case sendCommand:
		if err := params.refuse("is only for a flow that runs a droid, and this one sends a command", "run-droid", "tell", "max-time", "cooldown"); err != nil {
			return err
		}
		settings := settingsOf[sendSettings](node)
		if err := c.editSending(ctx, params, &settings); err != nil {
			return err
		}
		// Without a new command, the message keeps what this version of the CLI doesn't know about it.
		if params.Send.Name == "" && !params.Send.detailed() {
			return overwrite(properties, settings, "endpointId")
		}
		return overwrite(properties, settings, "endpointId", "message")
	}
	return invalid("the flags can't change the step %s. "+useFile, kindOf(node), params.ID)
}

func (c *Command) editSending(ctx context.Context, params EditParams, settings *sendSettings) error {
	if params.On != "" {
		on, _, err := c.owned(ctx, params.On, deviceKind)
		if err != nil {
			return err
		}
		settings.EndpointID = on
	}
	saved := settings.Message != nil && settings.Message.Header != nil
	if params.Send.Name == "" && !params.Send.detailed() {
		if !saved {
			return nil
		}
		return c.refuseUntakeable(ctx, settings.EndpointID, *settings.Message.Header)
	}
	if params.Send.Name == "" {
		if !saved {
			return invalid("this flow passes on the message that started it. Name a command with --send")
		}
		params.Send.Name = settings.Message.Header.Namespace + "/" + settings.Message.Header.Name
	}
	message, err := c.command(ctx, settings.EndpointID, params.Send)
	if err != nil {
		return err
	}
	settings.Message = &message
	return nil
}

// overwrite puts the named settings into the properties. One that the settings leave out is removed.
func overwrite(properties map[string]any, settings any, names ...string) error {
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	for _, name := range names {
		delete(properties, name)
		if value, set := values[name]; set {
			properties[name] = value
		}
	}
	return nil
}
