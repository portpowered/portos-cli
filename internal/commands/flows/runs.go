package flows

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	resource "github.com/portpowered/portos-cli/internal/commands/apiresource"
)

const (
	timeOnScreen = "2006-01-02 15:04:05"
)

// Run is one run of a flow with the messages that say what it did.
type Run struct {
	api.FlowRun
	Messages []api.FlowRunMessage `json:"messages"`
}

// Runs prints what each event did, newest first.
func (c *Command) Runs(ctx context.Context, ref string, page resource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	_, path, err := c.owned(ctx, ref, flowKind)
	if err != nil {
		return err
	}
	runs, next, err := c.runs(ctx, path, page.Values())
	if err != nil {
		return resource.ListError("runs", page, err)
	}
	return resource.PrintPage(c.output, "runs", "runs", runs, next, Run.text)
}

func (c *Command) lastRun(ctx context.Context, flowID string) (*Run, error) {
	path, err := resource.OwnedPath(flowID, flowKind)
	if err != nil {
		return nil, err
	}
	runs, _, err := c.runs(ctx, path, resource.PageParams{MaxResults: 1}.Values())
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	return &runs[0], nil
}

// runs reads one page of runs, and the messages of each.
func (c *Command) runs(ctx context.Context, flowPath string, page url.Values) ([]Run, *api.PaginationContext, error) {
	var response api.QueryFlowRunsResponse
	if err := c.client.Resources().Read(ctx, flowPath+"/runs", page, &response); err != nil {
		return nil, nil, err
	}
	runs := make([]Run, len(response.Results))
	for i, run := range response.Results {
		var err error
		if runs[i], err = c.withMessages(ctx, flowPath, run); err != nil {
			return nil, nil, err
		}
	}
	return runs, response.PaginationContext, nil
}

func (c *Command) withMessages(ctx context.Context, flowPath string, run api.FlowRun) (Run, error) {
	found := Run{FlowRun: run, Messages: []api.FlowRunMessage{}}
	var messages struct {
		Results []api.FlowRunMessage `json:"results"`
	}
	if err := c.client.Resources().Read(ctx, runPath(flowPath, run)+"/messages", nil, &messages); err != nil {
		return found, fmt.Errorf("the messages of run %s: %w", resource.ValueOr(run.Id, ""), err)
	}
	if messages.Results != nil {
		found.Messages = messages.Results
	}
	return found, nil
}

// runPath is where the messages of a run are, below the path of its flow.
func runPath(flowPath string, run api.FlowRun) string {
	id := resource.ValueOr(run.Id, "")
	return flowPath + "/runs/" + url.PathEscape(id[strings.LastIndex(id, "/")+1:])
}

// text is one line for each droid that the run started or didn't start, or one line for the whole run.
func (r Run) text() string {
	var outcomes []string
	for _, message := range r.Messages {
		if outcome := agentOutcome(message.Message); outcome != "" {
			outcomes = append(outcomes, outcome)
		}
	}
	state := resource.ValueOr(r.Status, "")
	if state == api.FlowRunStatusFailed {
		failure := "failed"
		if r.Error != nil {
			failure += "   " + *r.Error
		}
		outcomes = append(outcomes, failure)
	}
	if len(outcomes) == 0 {
		outcomes = append(outcomes, strings.ToLower(string(state)))
	}
	started := strings.Repeat(" ", len(timeOnScreen))
	if r.StartTime != nil {
		started = r.StartTime.In(time.Local).Format(timeOnScreen)
	}
	return started + "  " + strings.Join(outcomes, "\n"+started+"  ")
}

// agentOutcome reads what a run-agent step reported, or "" for any other message.
func agentOutcome(message api.Message) string {
	if message.Header == nil || message.Header.Namespace != api.INTERFACE_PORTOS_AGENT_SESSION {
		return ""
	}
	raw, err := json.Marshal(message.Body)
	if err != nil {
		return ""
	}
	switch message.Header.Name {
	case api.INTERFACE_PORTOS_AGENT_SESSION_STARTED:
		var started api.AgentSessionInterfaceStartedMessage
		if json.Unmarshal(raw, &started) == nil {
			return "started  " + started.SessionId
		}
	case api.INTERFACE_PORTOS_AGENT_SESSION_SKIPPED:
		var skipped api.AgentSessionInterfaceSkippedMessage
		if json.Unmarshal(raw, &skipped) == nil {
			text := "skipped  " + string(skipped.Reason)
			if skipped.Detail != nil {
				text += ": " + *skipped.Detail
			}
			return text
		}
	}
	return ""
}
