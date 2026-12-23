package message

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/transport"
)

const lightsQuery = `{"match":{"key":"type","value":"LIGHT"}}`

func TestRunQuerySendsOneRequestWithTheQueryAsTarget(t *testing.T) {
	cmd, messages, _, endpoints := newResolvingMessageCommand(succeeded(), false)
	err := cmd.RunQuery(t.Context(), RunQueryParams{Command: "set-brightness", Query: lightsQuery, Args: []string{"brightness=40"}, Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	target, err := json.Marshal(messages.sent.Target)
	if err != nil {
		t.Fatal(err)
	}
	if string(target) != `{"query":`+lightsQuery+`}` {
		t.Fatalf("target = %s, want the query alone", target)
	}
	if messages.sent.Message.Body["brightness"] != int64(40) || *messages.sent.ResponseType != api.SyncResponseType {
		t.Fatalf("request = %#v", messages.sent)
	}
	if endpoints.reads != 0 {
		t.Fatalf("read %d endpoints, want none", endpoints.reads)
	}
}

func TestRunQueryRefusesBadQueries(t *testing.T) {
	for name, query := range map[string]string{
		"empty text":    "",
		"not JSON":      "type=LIGHT",
		"array":         `[]`,
		"null":          `null`,
		"empty object":  `{}`,
		"unknown field": `{"matches":{"key":"type","value":"LIGHT"}}`,
		"trailing data": lightsQuery + lightsQuery,
	} {
		t.Run(name, func(t *testing.T) {
			cmd, messages, _ := newTestMessageCommand(succeeded(), false)
			err := cmd.RunQuery(t.Context(), RunQueryParams{Command: "turn-off", Query: query})
			if exitcode.Code(err) != exitcode.ExitInvalid {
				t.Fatalf("err = %v, code %d, want invalid argument", err, exitcode.Code(err))
			}
			if messages.sent != nil {
				t.Fatal("request must not be sent")
			}
		})
	}
}

func TestRunQueryAsksForTheInterfaceOfASharedName(t *testing.T) {
	cmd, messages, _, endpoints := newResolvingMessageCommand(succeeded(), false)
	err := cmd.RunQuery(t.Context(), RunQueryParams{Command: "stop", Query: lightsQuery})
	if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), "robotic-vacuum-cleaner/stop") {
		t.Fatalf("err = %v, want the interface/name forms", err)
	}
	if messages.sent != nil || endpoints.reads != 0 {
		t.Fatal("a shared name must be refused without a request")
	}
}

type holdCoveredSender struct{ transport.Sender }

func (holdCoveredSender) Held() bool { return true }

type holdCoveredResolver struct{}

func (holdCoveredResolver) For(context.Context, string, string, string) (transport.Sender, error) {
	return holdCoveredSender{}, nil
}

func TestRunQueryRefusesMessagesAHoldCovers(t *testing.T) {
	cmd, messages, _ := newTestMessageCommand(succeeded(), false)
	cmd.resolver = holdCoveredResolver{}
	err := cmd.RunQuery(t.Context(), RunQueryParams{Command: "remote-control/move", Query: lightsQuery})
	if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), "hold") {
		t.Fatalf("err = %v, want the hold refusal", err)
	}
	if messages.sent != nil {
		t.Fatal("request must not be sent")
	}
}

func TestRunQueryPartialSuccessFails(t *testing.T) {
	partial := &api.MessageRequest{Id: "req-3", Status: api.MessageRequestStatusPARTIALLYSUCCEEDED,
		Results: []api.MessageRequestResult{{TargetId: "a"}}, Errors: []api.MessageRequestError{{TargetId: "b", Code: api.TIMEDOUT}}}
	cmd, _, formatter := newTestMessageCommand(partial, false)
	err := cmd.RunQuery(t.Context(), RunQueryParams{Command: "turn-off", Query: lightsQuery, Wait: true})
	if exitcode.Code(err) != exitcode.ExitFailure {
		t.Fatalf("err = %v, code %d", err, exitcode.Code(err))
	}
	if len(formatter.Printed) != 1 || !strings.Contains(formatter.Printed[0].(string), "1 successful dispatches, 1 failed dispatches") {
		t.Fatalf("printed = %v", formatter.Printed)
	}
}
