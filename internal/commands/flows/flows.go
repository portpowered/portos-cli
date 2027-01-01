// Package flows manages flows: a trigger, such as motion at a camera, and what it starts.
package flows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/commands/events"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	collection = "/flows"
	flowKind   = "flows"
	agentKind  = "agents"
	deviceKind = "endpoints"

	// repeatEvery is the time between two attempts of a change that got no answer.
	repeatEvery = 2 * time.Second
)

// Command manages flows.
type Command struct {
	client      client.Client
	output      output.Formatter
	repeatEvery time.Duration
	watchFor    time.Duration
	timezone    func() (string, error)
}

// NewCommand creates the flows command.
func NewCommand(c client.Client, out output.Formatter) *Command {
	return &Command{client: c, output: out, repeatEvery: repeatEvery, watchFor: watchLimit, timezone: computerTimezone}
}

func (c *Command) watch() events.Watch {
	return events.Watch{Client: c.client, What: "flow", FileFlag: "--file"}
}

// List prints one page of flows, each with what its last run did.
func (c *Command) List(ctx context.Context, page resource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	var response api.QueryFlowsResponse
	if err := c.client.Resources().Read(ctx, collection, page.Values(), &response); err != nil {
		return resource.ListError("flows", page, err)
	}
	type listed struct {
		api.Flow
		LastRun *Run `json:"lastRun,omitempty"`
		problem error
	}
	flows := make([]listed, len(response.Results))
	for i, flow := range response.Results {
		flows[i].Flow = flow
		flows[i].LastRun, flows[i].problem = c.lastRun(ctx, flow.Id)
	}
	return resource.PrintPage(c.output, "flows", "flows", flows, response.PaginationContext, func(flow listed) string {
		last := "none"
		if flow.problem != nil {
			last = "could not be read: " + flow.problem.Error()
		} else if flow.LastRun != nil {
			last = flow.LastRun.text()
		}
		return fmt.Sprintf("%s\n  name:     %s\n  status:   %s\n  last run: %s", flow.Id, flow.Name.Value, status(flow.Flow), last)
	})
}

// Show prints one flow.
func (c *Command) Show(ctx context.Context, ref string) error {
	_, path, err := c.owned(ctx, ref, flowKind)
	if err != nil {
		return err
	}
	var flow api.Flow
	if err := c.client.Resources().Read(ctx, path, nil, &flow); err != nil {
		return fmt.Errorf("failed to read the flow: %w", err)
	}
	return c.print(ctx, flow)
}

// SwitchParams names the flow to turn on or off.
type SwitchParams struct {
	ID             string
	Enabled        bool
	IdempotencyKey string
	// Notices receives a hint when the flow cannot fire yet; nil prints none.
	Notices io.Writer
}

// Switch turns a flow on or off and keeps the rest of it as saved.
func (c *Command) Switch(ctx context.Context, params SwitchParams) error {
	_, path, err := c.owned(ctx, params.ID, flowKind)
	if err != nil {
		return err
	}
	flow, err := c.change(ctx, path, params.IdempotencyKey, func(flow api.Flow, fields map[string]json.RawMessage) (bool, error) {
		fields["enabled"] = json.RawMessage(fmt.Sprintf("%t", params.Enabled))
		return enabled(flow) != params.Enabled, nil
	})
	if err != nil {
		return fmt.Errorf("failed to turn the flow %s: %w", onOrOff(params.Enabled), err)
	}
	cause, one := triggerOf(flow).cause()
	text := flow.Name.Value + " is " + onOrOff(params.Enabled) + "."
	switch {
	case cause == "":
	case params.Enabled && one:
		text += " " + cause + " starts it."
	case params.Enabled:
		text += " " + cause + " start it."
	case one:
		text += " " + cause + " no longer starts it."
	default:
		text += " " + cause + " no longer start it."
	}
	if err := resource.PrintDocument(c.output, flow, text); err != nil {
		return err
	}
	c.warn(ctx, flow, params.Notices)
	return nil
}

// edit changes the fields of a flow, and says whether there is something to save.
type edit func(flow api.Flow, fields map[string]json.RawMessage) (bool, error)

// change reads a flow, edits it and saves it. When somebody else saved it in between, it does so once more.
func (c *Command) change(ctx context.Context, path, key string, edit edit) (api.Flow, error) {
	flow, err := c.changeOnce(ctx, path, key, edit)
	var refused *client.APIError
	if errors.As(err, &refused) && refused.StatusCode == http.StatusPreconditionFailed {
		// The new body needs a key of its own.
		return c.changeOnce(ctx, path, "", edit)
	}
	return flow, err
}

// changeOnce sends the document as it was read, so a setting that this version of the CLI doesn't know
// survives.
func (c *Command) changeOnce(ctx context.Context, path, key string, edit edit) (api.Flow, error) {
	var flow api.Flow
	var document json.RawMessage
	if err := c.client.Resources().Read(ctx, path, nil, &document); err != nil {
		return flow, err
	}
	fields := map[string]json.RawMessage{}
	if err := errors.Join(json.Unmarshal(document, &flow), json.Unmarshal(document, &fields)); err != nil {
		return flow, fmt.Errorf("the server sent a flow that can't be read: %w", err)
	}
	delete(fields, "ownerId")
	delete(fields, "etag")
	if err := dropNodeEtags(fields); err != nil {
		return flow, fmt.Errorf("the server sent a flow that can't be read: %w", err)
	}
	if changed, err := edit(flow, fields); err != nil || !changed {
		return flow, err
	}
	etag := resource.ValueOr(flow.Etag, "")
	if etag == "" {
		return flow, errors.New("the server returned no version for this flow, so nothing was changed")
	}
	return c.save(ctx, fields, client.WriteOptions{Etag: etag, IdempotencyKey: resource.KeyOrNew(key)})
}

// dropNodeEtags removes what the server adds to each node and refuses to take back.
func dropNodeEtags(fields map[string]json.RawMessage) error {
	if fields["nodes"] == nil {
		return nil
	}
	var nodes []map[string]json.RawMessage
	err := json.Unmarshal(fields["nodes"], &nodes)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		delete(node, "etag")
	}
	fields["nodes"], err = json.Marshal(nodes)
	return err
}

// save writes one flow, which is an api.FlowInput or the same fields as JSON.
func (c *Command) save(ctx context.Context, flow any, options client.WriteOptions) (api.Flow, error) {
	var saved api.Flow
	body := map[string]any{"flow": flow}
	err := resource.WriteUntilAnswered(ctx, c.client, collection, body, options, &saved, c.repeatEvery)
	if err != nil && resource.Unanswered(err) {
		return saved, fmt.Errorf("no answer says whether the flow was saved; check with 'port flows list': %w", err)
	}
	return saved, err
}

// Delete deletes a flow.
func (c *Command) Delete(ctx context.Context, params resource.DeleteParams) error {
	if err := resource.Confirmed(params.Yes, "flow", params.ID); err != nil {
		return err
	}
	id, path, err := c.owned(ctx, params.ID, flowKind)
	if err != nil {
		return err
	}
	return resource.DeleteResource(ctx, c.client, c.output, resource.Deletion{
		What: "flow", ID: id, Path: path, Yes: params.Yes, ReadEtag: resource.EtagAt(c.client, path), IdempotencyKey: params.IdempotencyKey,
	})
}

func (c *Command) owned(ctx context.Context, ref, kind string) (id, path string, err error) {
	if id, err = resource.FullID(ctx, c.client, ref); err != nil {
		return "", "", err
	}
	path, err = resource.OwnedPath(id, kind)
	return id, path, err
}

// warn says what still keeps a flow that is on from starting, with the command that fixes it.
func (c *Command) warn(ctx context.Context, flow api.Flow, out io.Writer) {
	if out == nil || c.output.IsQuiet() || !enabled(flow) {
		return
	}
	for _, query := range triggerOf(flow).queries {
		c.watch().WarnIfSilent(ctx, query, out)
	}
}

func enabled(flow api.Flow) bool { return resource.ValueOr(flow.Enabled, true) }

func status(flow api.Flow) string { return onOrOff(enabled(flow)) }

func onOrOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
