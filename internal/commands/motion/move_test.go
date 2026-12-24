package motion

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/transport"
)

func startOK() *api.MessageRequest {
	return &api.MessageRequest{Id: "req-start", Status: api.MessageRequestStatusSUCCEEDED}
}

func moveOK() *api.MessageRequest {
	return &api.MessageRequest{Id: "req-move", Status: api.MessageRequestStatusSUCCEEDED}
}

func notActive() *api.MessageRequest {
	code := "remote_control_not_active"
	return &api.MessageRequest{
		Id:     "req-fail",
		Status: api.MessageRequestStatusFAILED,
		Errors: []api.MessageRequestError{{
			TargetId: "ep/1",
			Error:    &api.Error{Message: "the robot is not under remote control", Details: &api.ErrorDetails{ProviderCode: &code}},
		}},
	}
}

// pacedMove records the waits between moves against a clock that stands still.
type pacedMove struct {
	at    time.Time
	waits []time.Duration
}

func (p *pacedMove) install(cmd *MoveCommand) {
	cmd.now = func() time.Time { return p.at }
	cmd.sleep = func(_ context.Context, d time.Duration) error {
		p.waits = append(p.waits, d)
		return nil
	}
}

func newTestMoveCommand(responses ...*api.MessageRequest) (*MoveCommand, *commandtest.ScriptedMessages, *commandtest.RecordingFormatter) {
	messages := &commandtest.ScriptedMessages{Responses: responses}
	formatter := &commandtest.RecordingFormatter{JSON: true}
	cmd := NewMoveCommand(transport.CloudOnly(&commandtest.ScriptedMessageClient{Script: messages}), formatter, logging.NewLoggerRef(), nil)
	(&pacedMove{}).install(cmd)
	return cmd, messages, formatter
}

func sentNames(messages *commandtest.ScriptedMessages) []string {
	names := make([]string, len(messages.Sent))
	for i, request := range messages.Sent {
		names[i] = request.Message.Header.Name
	}
	return names
}

func TestMoveSendsSyncAndCountsAcceptedMoves(t *testing.T) {
	cmd, messages, formatter := newTestMoveCommand(startOK(), moveOK(), moveOK())
	err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m, rotate 90"}})
	if err != nil {
		t.Fatal(err)
	}
	got := sentNames(messages)
	if len(got) != 4 || got[0] != "start-session" || got[1] != "move" || got[2] != "move" || got[3] != "end-session" {
		t.Fatalf("sent = %v", got)
	}
	for i, request := range messages.Sent {
		if request.ResponseType == nil || *request.ResponseType != api.SyncResponseType {
			t.Errorf("request %d (%s) ResponseType = %v, want SYNC", i, request.Message.Header.Name, request.ResponseType)
		}
	}
	if first, second := messages.Sent[1].Message.Body["seqNum"], messages.Sent[2].Message.Body["seqNum"]; first != 1 || second != 2 {
		t.Fatalf("seqNum = %v, %v, want 1, 2", first, second)
	}

	if len(formatter.Printed) != 1 {
		t.Fatalf("printed %d values, want 1", len(formatter.Printed))
	}
	result, ok := formatter.Printed[0].(MoveResult)
	if !ok {
		t.Fatalf("printed %T, want MoveResult", formatter.Printed[0])
	}
	if result.EndpointID != "ep/1" || result.Accepted != 2 {
		t.Fatalf("result = %+v", result)
	}
}

func TestMoveWaitsOutEachMoveBeforeTheNext(t *testing.T) {
	cmd, messages, _ := newTestMoveCommand(startOK(), moveOK(), moveOK())
	pace := &pacedMove{at: time.Unix(0, 0)}
	pace.install(cmd)
	if err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 0.6m, rotate 45"}}); err != nil {
		t.Fatal(err)
	}
	if len(pace.waits) != 2 {
		t.Fatalf("waits = %v, want one after each move", pace.waits)
	}
	for i, wait := range pace.waits {
		want := time.Duration(messages.Sent[i+1].Message.Body["duration"].(int)) * time.Millisecond
		if wait != want {
			t.Errorf("wait %d = %v, want the move's duration %v", i+1, wait, want)
		}
	}
}

func TestMoveStopsWhenItsWaitIsCancelled(t *testing.T) {
	cmd, messages, _ := newTestMoveCommand(startOK(), moveOK(), moveOK())
	cmd.sleep = func(context.Context, time.Duration) error { return context.Canceled }
	err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m, forward 1m"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
	if got := sentNames(messages); len(got) != 3 || got[2] != "end-session" {
		t.Fatalf("sent = %v, want start, move, end", got)
	}
}

func TestMoveHumanOutputOneLinePerReply(t *testing.T) {
	cmd, _, formatter := newTestMoveCommand(startOK(), moveOK(), moveOK())
	formatter.JSON = false
	if err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m, rotate 90"}}); err != nil {
		t.Fatal(err)
	}
	if len(formatter.Printed) != 2 {
		t.Fatalf("printed %v, want one line per reply", formatter.Printed)
	}
	if want := "move 1: accepted"; formatter.Printed[0] != want {
		t.Errorf("line 1 = %q, want %q", formatter.Printed[0], want)
	}
	if want := "move 2: accepted"; formatter.Printed[1] != want {
		t.Errorf("line 2 = %q, want %q", formatter.Printed[1], want)
	}
}

func TestMoveStopsOnAFailedMove(t *testing.T) {
	cmd, messages, formatter := newTestMoveCommand(startOK(), moveOK(), notActive())
	err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m, forward 0.1m, forward 1m"}})
	if err == nil {
		t.Fatal("expected an error")
	}
	var failed *apiclient.MessageRequestFailed
	if !errors.As(err, &failed) {
		t.Fatalf("error %v is not a MessageRequestFailed", err)
	}
	if code := exitcode.Code(err); code != exitcode.ExitSessionNotActive {
		t.Fatalf("exit code = %d, want %d", code, exitcode.ExitSessionNotActive)
	}
	if got := sentNames(messages); len(got) != 4 || got[3] != "end-session" {
		t.Fatalf("sent = %v, want start, move, move, end (third move unsent)", got)
	}
	result, ok := formatter.Printed[0].(MoveResult)
	if !ok || result.Accepted != 1 {
		t.Fatalf("printed = %+v, want the one move accepted before the failure", formatter.Printed)
	}
}

func TestMoveEndSessionFailureDoesNotMaskMoveFailure(t *testing.T) {
	cmd, _, _ := newTestMoveCommand(startOK(), notActive(), &api.MessageRequest{Id: "end", Status: api.MessageRequestStatusFAILED})
	err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m"}})
	if code := exitcode.Code(err); code != exitcode.ExitSessionNotActive {
		t.Fatalf("exit code = %d (%v), want %d", code, err, exitcode.ExitSessionNotActive)
	}
}

func TestMoveSkipsEndSessionWhenStartFails(t *testing.T) {
	cmd, messages, _ := newTestMoveCommand(&api.MessageRequest{Id: "start", Status: api.MessageRequestStatusFAILED})
	if err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m"}}); err == nil {
		t.Fatal("expected an error")
	}
	if got := sentNames(messages); len(got) != 1 {
		t.Fatalf("sent = %v, want only start-session", got)
	}
}

func TestMoveResultJSON(t *testing.T) {
	cmd, _, formatter := newTestMoveCommand(startOK(), moveOK())
	if err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 0.5m"}}); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(formatter.Printed[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["endpoint_id"] != "ep/1" || decoded["accepted"] != 1.0 {
		t.Fatalf("json = %s", encoded)
	}
}

func TestMoveQueuedReplyIsAnErrorAndStopsTheRun(t *testing.T) {
	queued := &api.MessageRequest{Id: "req-q", Status: api.MessageRequestStatusQUEUED}
	cmd, messages, formatter := newTestMoveCommand(startOK(), moveOK(), queued)
	err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m, forward 1m, forward 1m"}})
	if err == nil || !strings.Contains(err.Error(), "move") || !strings.Contains(err.Error(), "QUEUED") {
		t.Fatalf("err = %v, want a move error naming QUEUED", err)
	}
	var failed *apiclient.MessageRequestFailed
	if errors.As(err, &failed) || exitcode.Code(err) != exitcode.ExitFailure {
		t.Fatalf("err = %v (exit %d), want a plain exit-1 error", err, exitcode.Code(err))
	}
	if got := sentNames(messages); len(got) != 4 || got[3] != "end-session" {
		t.Fatalf("sent = %v, want start, move, move, end", got)
	}
	if result := formatter.Printed[0].(MoveResult); result.Accepted != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestMoveQueuedStartSessionIsAnError(t *testing.T) {
	cmd, messages, _ := newTestMoveCommand(&api.MessageRequest{Id: "start", Status: api.MessageRequestStatusINPROGRESS})
	err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m"}})
	if err == nil || exitcode.Code(err) != exitcode.ExitFailure {
		t.Fatalf("err = %v", err)
	}
	if got := sentNames(messages); len(got) != 1 {
		t.Fatalf("sent = %v", got)
	}
}

func TestMoveJSONAlwaysPrintsAResult(t *testing.T) {
	cmd, _, formatter := newTestMoveCommand(startOK(), notActive())
	if err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m"}}); err == nil {
		t.Fatal("expected an error")
	}
	if len(formatter.Printed) != 1 {
		t.Fatalf("printed %v, want one MoveResult", formatter.Printed)
	}
	result := formatter.Printed[0].(MoveResult)
	if result.EndpointID != "ep/1" || result.Accepted != 0 {
		t.Fatalf("result = %+v, want no accepted moves", result)
	}
}

func TestMoveGrammarUnderHoldSkipsSession(t *testing.T) {
	messages := &commandtest.ScriptedMessages{Responses: []*api.MessageRequest{moveOK(), moveOK()}}
	formatter := &commandtest.RecordingFormatter{JSON: true}
	cmd := NewMoveCommand(commandtest.FixedResolver{Sender: &commandtest.HeldSender{Script: messages}}, formatter, logging.NewLoggerRef(), nil)
	(&pacedMove{}).install(cmd)
	if err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m, rotate 90"}}); err != nil {
		t.Fatal(err)
	}
	if got := sentNames(messages); len(got) != 2 || got[0] != "move" || got[1] != "move" {
		t.Fatalf("sent = %v, want only moves under a hold", got)
	}
}

func TestBodylessSessionCommandsSendAnEmptyObject(t *testing.T) {
	cmd, messages, _ := newTestMoveCommand(startOK(), moveOK())
	if err := cmd.Run(t.Context(), MoveParams{EndpointID: "ep/1", Instructions: []string{"forward 1m"}}); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 2} {
		request := messages.Sent[i]
		raw, err := json.Marshal(request.Message.Body)
		if err != nil || string(raw) != "{}" {
			t.Errorf("%s body marshals to %s (err %v), want {}", request.Message.Header.Name, raw, err)
		}
	}
}
