// Package droid starts, instructs and stops droids: AI agents that run in the cloud and drive one device.
package droid

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/output"
)

const (
	sessionsPath = "/agent-sessions"
	sessionKind  = "agent-sessions"

	codeSessionConflict = "AGENT_SESSION_CONFLICT"
	codeKeyInFlight     = "IDEMPOTENCY_KEY_IN_FLIGHT"

	// attempts is how often a request is sent when no answer says whether it arrived.
	attempts = 3
	// pollEvery is the time between two reads of a starting session, and between two attempts.
	pollEvery = 2 * time.Second
	// startLimit outlasts the 2 minutes after which Port OS gives up on a droid that does not start.
	startLimit = 3 * time.Minute
	// writeLimit bounds one attempt of a change. The API answers a start within 40 seconds.
	writeLimit = time.Minute
)

// DroidCommand controls droid sessions.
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
	// Progress receives the session ID as soon as it is known.
	Progress io.Writer
}

// Start starts a droid on a device and waits until it runs.
func (c *DroidCommand) Start(ctx context.Context, params StartParams) error {
	instruction := ""
	if params.Instruction != nil {
		if instruction = *params.Instruction; strings.TrimSpace(instruction) == "" {
			return errEmptyInstruction()
		}
	}
	endpoint, err := apiresource.FullID(ctx, c.apiClient, params.Endpoint)
	if err != nil {
		return err
	}
	var session Session
	request := startRequest{AgentSession: sessionInput{EndpointID: endpoint, Instruction: instruction}}
	if err := c.write(ctx, sessionsPath, request, &session); err != nil {
		return startError(err)
	}
	c.note(params.Progress, "Starting session %s\n", session.ID)
	if session, err = c.waitUntilStarted(ctx, session); err != nil {
		return explain(err, fmt.Sprintf("session %s may still be starting; check it with 'port droid status %s'", session.ID, session.ID))
	}
	// A droid that a person paused while it started has started too.
	if session.Status != statusRunning && session.Status != statusPaused {
		return fmt.Errorf("the droid did not start: session %s is %s", session.ID, stateText(session))
	}
	return apiresource.PrintDocument(c.formatter, session, sessionText(session))
}

// startError names the open session that a busy device has, so the caller can use or stop it.
func startError(err error) error {
	var apiErr *apiclient.APIError
	if errors.As(err, &apiErr) && hasCode(apiErr, codeSessionConflict) && apiErr.Details != nil && apiErr.Details.AgentSessionId != nil {
		open := *apiErr.Details.AgentSessionId
		message := fmt.Sprintf("this device or droid already has an open session: %s. Use 'port droid tell' or 'port droid stop' with it", open)
		apiErr.Message = &message // The JSON error prints this field.
		apiErr.Err = errors.New(message)
	}
	if unanswered(err) {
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
func (c *DroidCommand) waitUntilStarted(ctx context.Context, session Session) (Session, error) {
	path, err := apiresource.OwnedPath(session.ID, sessionKind)
	if err != nil {
		return session, err
	}
	ctx, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	for session.Status == statusStarting {
		if err := c.pause(ctx); err != nil {
			return session, err
		}
		var latest Session
		if err := c.apiClient.Resources().Read(ctx, path, nil, &latest); err == nil {
			session = latest
		} else if !unanswered(err) {
			return session, err
		}
	}
	return session, nil
}

// List prints the open sessions, one page at a time.
func (c *DroidCommand) List(ctx context.Context, page apiresource.PageParams) error {
	if err := page.Validate(); err != nil {
		return err
	}
	query := page.Values()
	query.Set("open", "true")
	var response struct {
		Results           []Session              `json:"results"`
		PaginationContext *api.PaginationContext `json:"paginationContext"`
	}
	if err := c.apiClient.Resources().Read(ctx, sessionsPath, query, &response); err != nil {
		return apiresource.ListError("open droid sessions", page, err)
	}
	return apiresource.PrintPage(c.formatter, "sessions", "open droid sessions", response.Results, response.PaginationContext, sessionText)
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
		Session
		Tasks []Task `json:"tasks"`
	}{session, tasks}
	return apiresource.PrintDocument(c.formatter, document, sessionText(session)+tasksText(tasks))
}

// tasks returns the tasks of one session. The API lists them only in the document about the whole droid.
func (c *DroidCommand) tasks(ctx context.Context, session Session) ([]Task, error) {
	path, err := apiresource.OwnedPath(session.AgentID, "agents")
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
		if task.SessionID == session.ID {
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
	if session.Status == statusPaused {
		return apiclient.NewSetupError("a person has paused this droid; resume it on its page first: https://portoperatingsystem.com/droids/")
	}
	request := desiredStateRequest{DesiredState: statusRunning, Instruction: instruction}
	if err := c.write(ctx, path+"/desired-state", request, &session); err != nil {
		return fmt.Errorf("failed to instruct the droid: %w", err)
	}
	return apiresource.PrintDocument(c.formatter, session, "Instruction sent.\n"+sessionText(session))
}

// Stop ends a session. Stopping an ended session changes nothing.
func (c *DroidCommand) Stop(ctx context.Context, id string) error {
	path, err := apiresource.OwnedPath(id, sessionKind)
	if err != nil {
		return err
	}
	var session Session
	if err := c.write(ctx, path+"/desired-state", desiredStateRequest{DesiredState: statusEnded}, &session); err != nil {
		return fmt.Errorf("failed to stop the droid: %w", err)
	}
	return apiresource.PrintDocument(c.formatter, session, sessionText(session))
}

func (c *DroidCommand) read(ctx context.Context, path string) (Session, error) {
	var session Session
	if err := c.apiClient.Resources().Read(ctx, path, url.Values{}, &session); err != nil {
		return session, fmt.Errorf("failed to read the droid session: %w", err)
	}
	return session, nil
}

// write sends one change, and sends it again under the same key while no answer says that it arrived.
func (c *DroidCommand) write(ctx context.Context, path string, body, out any) error {
	options := apiclient.WriteOptions{IdempotencyKey: uuid.NewString()}
	for attempt := 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, writeLimit)
		err := c.apiClient.Resources().Write(attemptCtx, path, body, options, out)
		cancel()
		if err == nil || attempt == attempts || !unanswered(err) {
			return err
		}
		if waitErr := c.pause(ctx); waitErr != nil {
			return errors.Join(err, waitErr)
		}
	}
}

// unanswered reports whether err leaves open what happened to the request: it got no answer, the server
// failed, or an earlier attempt with the same key is still being handled.
func unanswered(err error) bool {
	var setup *apiclient.SetupError
	if errors.As(err, &setup) {
		return false
	}
	var apiErr *apiclient.APIError
	if !errors.As(err, &apiErr) {
		return true
	}
	return apiErr.StatusCode >= http.StatusInternalServerError || hasCode(apiErr, codeKeyInFlight)
}

func hasCode(err *apiclient.APIError, code string) bool { return err.Code != nil && *err.Code == code }

func (c *DroidCommand) pause(ctx context.Context) error {
	timer := time.NewTimer(c.pollEvery)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *DroidCommand) note(to io.Writer, format string, args ...any) {
	if to != nil && !c.formatter.IsQuiet() {
		_, _ = fmt.Fprintf(to, format, args...)
	}
}

func stateText(session Session) string {
	if session.Error == nil {
		return session.Status
	}
	return fmt.Sprintf("%s, %s: %s", session.Status, session.Error.Reason, session.Error.Message)
}

func sessionText(session Session) string {
	return fmt.Sprintf("%s\n  status:  %s\n  device:  %s\n  started: %s", session.ID, stateText(session), session.EndpointID, session.StartTime.Local().Format(time.RFC3339))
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
