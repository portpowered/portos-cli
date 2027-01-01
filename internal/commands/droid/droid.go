// Package droid sets up, starts, instructs and stops droids: AI agents that run in the cloud and drive one device.
package droid

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	sessionsPath = "/agent-sessions"
	sessionKind  = "agent-sessions"
	droidKind    = "agents"

	// pollEvery is the time between two reads of a starting session, and between two attempts.
	pollEvery = 2 * time.Second
	// startLimit outlasts the 2 minutes after which Port OS gives up on a droid that does not start.
	startLimit = 3 * time.Minute
)

// DroidCommand controls droids and their sessions.
type DroidCommand struct {
	apiClient apiclient.Client
	formatter output.Formatter
	pollEvery time.Duration
}

// NewDroidCommand creates a new droid command.
func NewDroidCommand(apiClient apiclient.Client, formatter output.Formatter) *DroidCommand {
	return &DroidCommand{apiClient: apiClient, formatter: formatter, pollEvery: pollEvery}
}

// StartParams contains parameters for droid start.
type StartParams struct {
	Endpoint string
	// Instruction is the first thing to do; nil lets the droid wait.
	Instruction *string
	// Droid is the droid to run; empty takes the one last used on the device.
	Droid string
	// MaxTime is how long the droid may work; 0 takes the server's default.
	MaxTime time.Duration
	// Progress receives the session ID as soon as it is known.
	Progress io.Writer
}

// Start starts a droid on a device and waits until it runs.
func (c *DroidCommand) Start(ctx context.Context, params StartParams) error {
	input, err := sessionInput(params)
	if err != nil {
		return err
	}
	input.EndpointId, err = apiresource.FullID(ctx, c.apiClient, params.Endpoint)
	if err != nil {
		return err
	}
	if err := c.checkMaxTime(ctx, params); err != nil {
		return err
	}
	var session api.AgentSession
	if err := c.write(ctx, sessionsPath, api.CreateAgentSessionRequest{AgentSession: input}, apiclient.WriteOptions{}, &session); err != nil {
		return startError(err)
	}
	c.note(params.Progress, "Starting session %s\n", session.Id)
	if session, err = c.waitUntilStarted(ctx, session); err != nil {
		return explain(err, fmt.Sprintf("session %s may still be starting; check it with 'port droid status %s'", session.Id, session.Id))
	}
	// A droid that a person paused while it started has started too.
	if session.Status != api.AgentSessionStatusRUNNING && session.Status != api.AgentSessionStatusPAUSED {
		return fmt.Errorf("the droid did not start: session %s is %s", session.Id, stateText(session))
	}
	return apiresource.PrintDocument(c.formatter, session, sessionText(session))
}

// sessionInput checks the flags of droid start.
func sessionInput(params StartParams) (api.AgentSessionInput, error) {
	input := api.AgentSessionInput{Instruction: params.Instruction, AgentId: apiresource.Optional(params.Droid)}
	if input.Instruction != nil && strings.TrimSpace(*input.Instruction) == "" {
		return input, errEmptyInstruction()
	}
	if params.Droid != "" {
		if _, err := apiresource.OwnedPath(params.Droid, droidKind); err != nil {
			return input, err
		}
	}
	if params.MaxTime != 0 {
		if params.MaxTime%time.Second != 0 {
			return input, exitcode.NewInvalidArgument(errors.New("--max-time must be whole seconds"))
		}
		seconds := int(params.MaxTime / time.Second)
		input.MaxSeconds = &seconds
	}
	return input, nil
}

// startError names the open session that a busy device has, so the caller can use or stop it, and the time
// at which a droid without minutes can talk again.
func startError(err error) error {
	var apiErr *apiclient.APIError
	if errors.As(err, &apiErr) && hasCode(apiErr, string(api.ErrorCodeAGENTSESSIONCONFLICT)) && apiErr.Details != nil && apiErr.Details.AgentSessionId != nil {
		open := *apiErr.Details.AgentSessionId
		message := fmt.Sprintf("this device or droid already has an open session: %s. Use 'port droid tell' or 'port droid stop' with it", open)
		apiErr.Message = &message // The JSON error prints this field.
		apiErr.Err = errors.New(message)
	}
	if errors.As(err, &apiErr) && hasCode(apiErr, string(api.ErrorCodeAGENTDAILYLIMITREACHED)) && apiErr.Details != nil && apiErr.Details.RetryAfterSeconds != nil {
		again := time.Now().Add(time.Duration(*apiErr.Details.RetryAfterSeconds) * time.Second)
		message := fmt.Sprintf("%s. Try again after %s", apiresource.ValueOr(apiErr.Message, "no minutes are left today"), again.Format("15:04"))
		apiErr.Message = &message
		apiErr.Err = errors.New(message)
	}
	if apiresource.Unanswered(err) {
		return explain(err, "no answer says whether the droid started; check with 'port droid status' before you start it again")
	}
	return fmt.Errorf("failed to start the droid: %w", err)
}

// explain puts text before err. An API error also carries it in its message, the only part that JSON
// output and the not-found hint print.
func explain(err error, text string) error {
	var apiErr *apiclient.APIError
	if errors.As(err, &apiErr) {
		reason := apiErr.Error()
		if apiErr.Message != nil {
			reason = *apiErr.Message
		}
		message := text + ": " + reason
		apiErr.Message = &message
	}
	return fmt.Errorf("%s: %w", text, err)
}

func errEmptyInstruction() error {
	return exitcode.NewInvalidArgument(errors.New("the instruction is empty"))
}

// waitUntilStarted reads the session until it leaves STARTING. A read that gets no answer is repeated,
// because the droid starts all the same.
func (c *DroidCommand) waitUntilStarted(ctx context.Context, session api.AgentSession) (api.AgentSession, error) {
	path, err := apiresource.OwnedPath(session.Id, sessionKind)
	if err != nil {
		return session, err
	}
	ctx, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	for session.Status == api.AgentSessionStatusSTARTING {
		if err := apiresource.Pause(ctx, c.pollEvery); err != nil {
			return session, err
		}
		var latest api.AgentSession
		if err := c.apiClient.Resources().Read(ctx, path, nil, &latest); err == nil {
			session = latest
		} else if !apiresource.Unanswered(err) {
			return session, err
		}
	}
	return session, nil
}

// ListParams contains parameters for the list of droid status.
type ListParams struct {
	apiresource.PageParams
	// All also lists the sessions that have ended.
	All bool
	// Droid lists only the sessions of one droid.
	Droid string
}

// List prints sessions, one page at a time, newest first.
func (c *DroidCommand) List(ctx context.Context, params ListParams) error {
	page, what := params.PageParams, "open droid sessions"
	if err := page.Validate(); err != nil {
		return err
	}
	query := page.Values()
	if params.All {
		what = "droid sessions"
	} else {
		query.Set("open", "true")
	}
	if params.Droid != "" {
		if _, err := apiresource.OwnedPath(params.Droid, droidKind); err != nil {
			return err
		}
		query.Set("agentId", params.Droid)
	}
	var response struct {
		Results           []api.AgentSession     `json:"results"`
		PaginationContext *api.PaginationContext `json:"paginationContext"`
	}
	if err := c.apiClient.Resources().Read(ctx, sessionsPath, query, &response); err != nil {
		return apiresource.ListError(what, page, err)
	}
	return apiresource.PrintPage(c.formatter, "sessions", what, response.Results, response.PaginationContext, sessionText)
}

// Show prints one session with its tasks.
func (c *DroidCommand) Show(ctx context.Context, id string) error {
	path, err := apiresource.OwnedPath(id, sessionKind)
	if err != nil {
		return err
	}
	session, err := c.read(ctx, path)
	if err != nil {
		return err
	}
	tasks, err := c.tasks(ctx, session)
	if err != nil {
		return fmt.Errorf("the session is %s, but its tasks could not be read: %w", session.Status, err)
	}
	document := struct {
		api.AgentSession
		Tasks []Task `json:"tasks"`
	}{session, tasks}
	return apiresource.PrintDocument(c.formatter, document, sessionText(session)+tasksText(tasks))
}

// tasks returns the tasks of one session. The API lists them only in the document about the whole droid.
func (c *DroidCommand) tasks(ctx context.Context, session api.AgentSession) ([]Task, error) {
	path, err := apiresource.OwnedPath(session.AgentId, droidKind)
	if err != nil {
		return nil, err
	}
	var document struct {
		Tasks []Task `json:"tasks"`
	}
	if err := c.apiClient.Resources().Read(ctx, path+"/metadump", nil, &document); err != nil {
		return nil, err
	}
	tasks := []Task{}
	for _, task := range document.Tasks {
		if task.SessionID == session.Id {
			tasks = append(tasks, task)
		}
	}
	return tasks, nil
}

// Tell gives the droid something to do. The API refuses an instruction to a droid that a person paused;
// this also refuses one while the droid itself reports a pause.
func (c *DroidCommand) Tell(ctx context.Context, id, instruction string) error {
	path, err := apiresource.OwnedPath(id, sessionKind)
	if err != nil {
		return err
	}
	if strings.TrimSpace(instruction) == "" {
		return errEmptyInstruction()
	}
	session, err := c.read(ctx, path)
	if err != nil {
		return err
	}
	if session.Status == api.AgentSessionStatusPAUSED {
		return apiclient.NewSetupError(fmt.Sprintf("this droid is paused; resume it first with 'port droid resume %s'", id))
	}
	request := api.SetAgentSessionDesiredStateRequest{DesiredState: api.AgentSessionDesiredStateRUNNING, Instruction: &instruction}
	if err := c.write(ctx, path+"/desired-state", request, apiclient.WriteOptions{}, &session); err != nil {
		return fmt.Errorf("failed to instruct the droid: %w", err)
	}
	return apiresource.PrintDocument(c.formatter, session, "Instruction sent.\n"+sessionText(session))
}

// Pause hands the controls of the device to a person. The droid reports the pause a moment later.
func (c *DroidCommand) Pause(ctx context.Context, id string) error {
	return c.ask(ctx, id, api.AgentSessionDesiredStatePAUSED, "pause", "Asked the droid to pause.\n")
}

// Resume gives the controls back to the droid.
func (c *DroidCommand) Resume(ctx context.Context, id string) error {
	return c.ask(ctx, id, api.AgentSessionDesiredStateRUNNING, "resume", "Asked the droid to go on.\n")
}

// Stop ends a session. Stopping an ended session changes nothing.
func (c *DroidCommand) Stop(ctx context.Context, id string) error {
	return c.ask(ctx, id, api.AgentSessionDesiredStateENDED, "stop", "")
}

// ask wants another state of a session. The text goes before the session as the API answers it.
func (c *DroidCommand) ask(ctx context.Context, id string, state api.AgentSessionDesiredState, verb, text string) error {
	path, err := apiresource.OwnedPath(id, sessionKind)
	if err != nil {
		return err
	}
	var session api.AgentSession
	if err := c.write(ctx, path+"/desired-state", api.SetAgentSessionDesiredStateRequest{DesiredState: state}, apiclient.WriteOptions{}, &session); err != nil {
		return fmt.Errorf("failed to %s the droid: %w", verb, err)
	}
	return apiresource.PrintDocument(c.formatter, session, text+sessionText(session))
}

func (c *DroidCommand) read(ctx context.Context, path string) (api.AgentSession, error) {
	var session api.AgentSession
	if err := c.apiClient.Resources().Read(ctx, path, url.Values{}, &session); err != nil {
		return session, fmt.Errorf("failed to read the droid session: %w", err)
	}
	return session, nil
}

// write sends one change, and sends it again under the same key while no answer says that it arrived.
func (c *DroidCommand) write(ctx context.Context, path string, body any, options apiclient.WriteOptions, out any) error {
	options.IdempotencyKey = apiresource.KeyOrNew(options.IdempotencyKey)
	return apiresource.WriteUntilAnswered(ctx, c.apiClient, path, body, options, out, c.pollEvery)
}

func hasCode(err *apiclient.APIError, code string) bool { return err.Code != nil && *err.Code == code }

func (c *DroidCommand) note(to io.Writer, format string, args ...any) {
	if to != nil && !c.formatter.IsQuiet() {
		_, _ = fmt.Fprintf(to, format, args...)
	}
}

func stateText(session api.AgentSession) string {
	if session.Error == nil {
		return string(session.Status)
	}
	return fmt.Sprintf("%s, %s: %s", session.Status, session.Error.Reason, session.Error.Message)
}

func sessionText(session api.AgentSession) string {
	text := fmt.Sprintf("%s\n  status:  %s\n  device:  %s\n  started: %s", session.Id, stateText(session), session.EndpointId, session.StartTime.Local().Format(time.RFC3339))
	if session.EndTime != nil {
		text += "\n  ended:   " + session.EndTime.Local().Format(time.RFC3339)
	}
	if session.Note != nil {
		text += "\n  note:    " + *session.Note
	}
	return text
}

func tasksText(tasks []Task) string {
	if len(tasks) == 0 {
		return "\n  tasks:   none"
	}
	var sb strings.Builder
	sb.WriteString("\n  tasks:")
	for _, task := range tasks {
		fmt.Fprintf(&sb, "\n    %s  %s", task.Status, task.Text)
		if task.Note != "" {
			fmt.Fprintf(&sb, "\n      note: %s", task.Note)
		}
	}
	return sb.String()
}
