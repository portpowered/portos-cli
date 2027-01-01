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
)

const (
	// endRun ends a run once the steps have handled its input. Without it, a run that a program started
	// waits for more messages.
	endRun = "port1/systems/zero/messages/flow/terminate"
	// watchLimit is how long flows run waits for the steps.
	watchLimit = time.Minute
)

// endRunHeader goes with endRun, because the API takes no message without a header.
var endRunHeader = api.MessageHeader{Namespace: api.INTERFACE_PORTOS_FLOWS, Name: "control", Version: "1.0"}

// samples are what the events look like when they happen.
var samples = map[string]map[string]any{
	events.PowerChanged:   {"value": api.PowerStateOn},
	events.DoorbellChime:  {"value": api.DoorbellOccurrencePressed},
	events.MotionDetected: {"value": api.MotionSensorOccurrenceDetected},
	events.ButtonPressed:  {"value": api.ButtonPressSingle, "button": 1},
}

// RunParams contains parameters for flows run.
type RunParams struct {
	ID string
	// Body replaces the sample of the event; nil keeps it.
	Body           *string
	IdempotencyKey string
	// Notices receives what went wrong beside the run; nil prints none.
	Notices io.Writer
}

// Run starts a flow as if its event had just happened, and waits for what comes of it.
func (c *Command) Run(ctx context.Context, params RunParams) error {
	id, path, err := c.owned(ctx, params.ID, flowKind)
	if err != nil {
		return err
	}
	var flow api.Flow
	if err := c.client.Resources().Read(ctx, path, nil, &flow); err != nil {
		return fmt.Errorf("failed to read the flow: %w", err)
	}
	message, err := eventMessage(flow, params.Body)
	if err != nil {
		return err
	}
	var run api.FlowRun
	body := map[string]any{"triggers": []any{map[string]any{"message": message}}}
	if err := resource.WriteUntilAnswered(ctx, c.client, path+"/runs", body, client.WriteOptions{IdempotencyKey: resource.KeyOrNew(params.IdempotencyKey)}, &run, c.repeatEvery); err != nil {
		if resource.Unanswered(err) {
			return fmt.Errorf("no answer says whether the flow started; check with 'port flows runs %s' before you start it again: %w", id, err)
		}
		return fmt.Errorf("failed to start the flow: %w", err)
	}
	if err := c.end(ctx, path, run); err != nil && params.Notices != nil && !c.output.IsQuiet() {
		_, _ = fmt.Fprintf(params.Notices, "Warning: the flow started, but its run stays open: %v\n", err)
	}
	result, err := c.await(ctx, path, run)
	if err != nil {
		return fmt.Errorf("the flow started, but its run could not be read; check with 'port flows runs %s': %w", id, err)
	}
	if err := resource.PrintDocument(c.output, result, result.text()); err != nil {
		return err
	}
	switch status := resource.ValueOr(result.Status, ""); status {
	case api.FlowRunStatusFailed:
		return errors.New("the run failed")
	case api.FlowRunStatusCompleted:
	default:
		if params.Notices != nil && !c.output.IsQuiet() {
			_, _ = fmt.Fprintf(params.Notices, "Note: the run is not over yet. See how it ends with 'port flows runs %s'.\n", id)
		}
	}
	return nil
}

// eventMessage is the event that the flow waits for.
func eventMessage(flow api.Flow, given *string) (api.Message, error) {
	var message api.Message
	if !enabled(flow) {
		return message, invalid("this flow is off. Turn it on with 'port flows enable %s'", flow.Id)
	}
	started := triggerOf(flow)
	// A run that a program starts would wait for the time of day, beside the schedule that is there already.
	if len(started.schedules) > 0 {
		return message, invalid("a flow with a schedule can't be started by hand. To try it, give it a time that is near: port flows edit %s --cron \"<minute> <hour> * * *\"", flow.Id)
	}
	if len(started.queries) != 1 {
		return message, invalid("this flow doesn't have one event that starts it, so there is nothing to send")
	}
	query := started.queries[0]
	header := api.MessageHeader{Namespace: events.TermIn(query, "header.namespace"), Name: events.TermIn(query, "header.name"), Version: events.TermIn(query, "header.version")}
	if header.Namespace == "" || header.Name == "" {
		return message, invalid("the query of this flow names no single event, so there is nothing to send")
	}
	if header.Version == "" {
		header.Version = "1.0"
	}
	kind := header.Namespace + "/" + header.Name
	message = api.Message{Type: &kind, Header: &header, Body: map[string]any{}}
	if given != nil {
		if err := json.Unmarshal([]byte(*given), &message.Body); err != nil || message.Body == nil {
			return message, invalid("--body must be a JSON object")
		}
		return message, nil
	}
	event, known := events.Matching(query)
	sample, have := samples[event.Name]
	if !known || !have {
		return message, invalid("give --body, what the event %s holds", commandName(header))
	}
	for key, value := range sample {
		message.Body[key] = value
	}
	if state := events.TermIn(query, stateKey); state != "" {
		message.Body["value"] = state
	}
	return message, nil
}

// end says that no more messages follow. A run that is over already needs no end.
func (c *Command) end(ctx context.Context, flowPath string, run api.FlowRun) error {
	kind, target := endRun, api.FLOWRUN
	request := api.UpsertFlowRunMessageRequest{Message: api.Message{Type: &kind, Header: &endRunHeader, Body: map[string]any{}}, Target: api.FlowRunMessageTarget{Type: &target}}
	var ignored json.RawMessage
	err := resource.WriteUntilAnswered(ctx, c.client, runPath(flowPath, run)+"/messages", request, client.WriteOptions{IdempotencyKey: resource.KeyOrNew("")}, &ignored, c.repeatEvery)
	var refused *client.APIError
	if errors.As(err, &refused) && refused.StatusCode == http.StatusConflict {
		return nil
	}
	return err
}

// await reads the run until it is over, or for as long as watchFor.
func (c *Command) await(ctx context.Context, flowPath string, run api.FlowRun) (Run, error) {
	deadline := time.Now().Add(c.watchFor)
	for {
		var page api.QueryFlowRunsResponse
		if err := c.client.Resources().Read(ctx, flowPath+"/runs", nil, &page); err != nil && !resource.Unanswered(err) {
			return Run{}, err
		}
		for _, latest := range page.Results {
			if resource.ValueOr(latest.Id, "") == resource.ValueOr(run.Id, "") {
				run = latest
			}
		}
		if status := resource.ValueOr(run.Status, ""); status == api.FlowRunStatusCompleted || status == api.FlowRunStatusFailed || time.Now().After(deadline) {
			return c.withMessages(ctx, flowPath, run)
		}
		if err := resource.Pause(ctx, c.repeatEvery); err != nil {
			return Run{}, err
		}
	}
}
