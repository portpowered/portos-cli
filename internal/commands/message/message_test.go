package message

import (
	"context"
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
	"github.com/stretchr/testify/require"
)

type fakeMessages struct {
	sent     *api.CreateMessageRequest
	response *api.MessageRequest
}

func (f *fakeMessages) Send(_ context.Context, request *api.CreateMessageRequest, _ ...string) (*api.MessageRequest, error) {
	f.sent = request
	return f.response, nil
}

func (f *fakeMessages) Hold(context.Context, string) (*api.MessageRequestHoldEnd, error) {
	return nil, errors.New("no session hold in this fake")
}

type messageTestClient struct {
	apiclient.Client
	messages  *fakeMessages
	endpoints *fakeEndpoints
}

func (f *messageTestClient) Messages() apiclient.MessagesClient { return f.messages }

func (f *messageTestClient) Endpoints() apiclient.EndpointsClient {
	if f.endpoints == nil {
		f.endpoints = &fakeEndpoints{}
	}
	return f.endpoints
}

// fakeEndpoints answers an endpoint read with the declared interface names and counts the reads.
type fakeEndpoints struct {
	apiclient.EndpointsClient
	interfaces []string
	reads      int
}

func (f *fakeEndpoints) GetByID(context.Context, string) (*api.EndpointQueryResponse, error) {
	f.reads++
	ep := api.Endpoint{}
	for _, name := range f.interfaces {
		ep.Interfaces = append(ep.Interfaces, api.ApplicationInterface{Name: name})
	}
	return &api.EndpointQueryResponse{Results: api.EndpointsList{ep}}, nil
}

func (f *messageTestClient) Relay() apiclient.RelayClient {
	return commandtest.RelayClient{Err: errors.New("no relay in tests")}
}

func newTestMessageCommand(response *api.MessageRequest, json bool, interfaces ...string) (*MessageCommand, *fakeMessages, *commandtest.RecordingFormatter) {
	cmd, messages, formatter, _ := newResolvingMessageCommand(response, json, interfaces...)
	return cmd, messages, formatter
}

func newResolvingMessageCommand(response *api.MessageRequest, json bool, interfaces ...string) (*MessageCommand, *fakeMessages, *commandtest.RecordingFormatter, *fakeEndpoints) {
	messages := &fakeMessages{response: response}
	endpoints := &fakeEndpoints{interfaces: interfaces}
	client := &messageTestClient{messages: messages, endpoints: endpoints}
	formatter := &commandtest.RecordingFormatter{JSON: json}
	return NewMessageCommand(client, transport.CloudOnly(client), formatter, logging.NewLoggerRef(), nil), messages, formatter, endpoints
}

func succeeded() *api.MessageRequest {
	return &api.MessageRequest{Id: "req-1", Status: api.MessageRequestStatusSUCCEEDED}
}

func TestSendWaitSetsSync(t *testing.T) {
	cmd, messages, _ := newTestMessageCommand(succeeded(), false)
	if err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: "turn-on", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if got := messages.sent.ResponseType; got == nil || *got != api.SyncResponseType {
		t.Fatalf("ResponseType = %v, want SYNC", got)
	}

	cmd, messages, _ = newTestMessageCommand(succeeded(), false)
	if err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: "turn-on"}); err != nil {
		t.Fatal(err)
	}
	if messages.sent.ResponseType != nil {
		t.Fatalf("ResponseType = %v without --wait, want unset", *messages.sent.ResponseType)
	}
}

func TestSendBodyJSON(t *testing.T) {
	cmd, messages, _ := newTestMessageCommand(succeeded(), false)
	body := `{"velocity":0.2,"omega":0,"duration":5000}`
	if err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: "remote-control/move", Body: body}); err != nil {
		t.Fatal(err)
	}
	got := messages.sent.Message.Body
	if got["velocity"] != 0.2 || got["omega"] != float64(0) || got["duration"] != float64(5000) || len(got) != 3 {
		t.Fatalf("body = %#v", got)
	}
}

func TestBodyAndArgsConflict(t *testing.T) {
	cmd, messages, _ := newTestMessageCommand(succeeded(), false)
	err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: "turn-on", Body: `{"a":1}`, Args: []string{"b=2"}})
	if err == nil || exitcode.Code(err) != exitcode.ExitInvalid {
		t.Fatalf("err = %v, code %d, want invalid argument", err, exitcode.Code(err))
	}
	if messages.sent != nil {
		t.Fatal("request must not be sent")
	}
}

func TestBodyMustBeJSONObject(t *testing.T) {
	cmd, _, _ := newTestMessageCommand(succeeded(), false)
	err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: "turn-on", Body: `[1]`})
	if exitcode.Code(err) != exitcode.ExitInvalid {
		t.Fatalf("err = %v, code %d", err, exitcode.Code(err))
	}
}

func TestFailedRequestPrintsJSONThenReturnsTypedError(t *testing.T) {
	code := "go_to_point_failed"
	failed := &api.MessageRequest{Id: "req-2", Status: api.MessageRequestStatusFAILED, Errors: []api.MessageRequestError{{
		TargetId: "ep/1",
		Error:    &api.Error{Message: "did not arrive", Details: &api.ErrorDetails{ProviderCode: &code}},
	}}}
	cmd, _, formatter := newTestMessageCommand(failed, true)
	err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: "move", Wait: true})
	var typed *apiclient.MessageRequestFailed
	if !errors.As(err, &typed) || typed.Request != failed {
		t.Fatalf("err = %v, want MessageRequestFailed", err)
	}
	if exitcode.Code(err) != exitcode.ExitNotCarriedOut {
		t.Fatalf("exit code %d", exitcode.Code(err))
	}
	if len(formatter.Printed) != 1 || formatter.Printed[0] != failed {
		t.Fatalf("printed = %#v, want the full request", formatter.Printed)
	}
}

func TestEmptyBodyFlagIsInvalid(t *testing.T) {
	cmd, messages, _ := newTestMessageCommand(succeeded(), false)
	err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: "turn-on", Body: "", BodySet: true})
	if exitcode.Code(err) != exitcode.ExitInvalid {
		t.Fatalf("err = %v, code %d, want invalid argument", err, exitcode.Code(err))
	}
	if messages.sent != nil {
		t.Fatal("request must not be sent")
	}
}

func TestMessageNamesResolveToTheInterfaceThatDefinesThem(t *testing.T) {
	vacuum := api.INTERFACE_PORTOS_ROBOTIC_VACUUM_CLEANER
	cases := []struct {
		name, command string
		declared      []string
		wantNamespace string
		wantReads     int
	}{
		// return-to-dock once went to power, which the vacuum lacks: 422 unsupported capability interface.
		{"a name one interface defines needs no endpoint read", "return-to-dock", nil, vacuum, 0},
		{"interface/name", "robotic-vacuum-cleaner/stop", nil, vacuum, 0},
		{"a full path is sent as written", vacuum + "/stop", nil, vacuum, 0},
		{"a shared name takes the interface the endpoint declares", "stop", []string{api.INTERFACE_PORTOS_POWER, vacuum}, vacuum, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, messages, _, endpoints := newResolvingMessageCommand(succeeded(), true, tc.declared...)
			if err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: tc.command}); err != nil {
				t.Fatal(err)
			}
			header := messages.sent.Message.Header
			if header.Namespace != tc.wantNamespace || header.Version != "1.0" {
				t.Fatalf("header = %+v, want namespace %s", header, tc.wantNamespace)
			}
			if *messages.sent.Message.Type != header.Namespace+"/"+header.Name {
				t.Fatalf("type = %s", *messages.sent.Message.Type)
			}
			if endpoints.reads != tc.wantReads {
				t.Fatalf("endpoint reads = %d, want %d", endpoints.reads, tc.wantReads)
			}
		})
	}
}

func TestMessageNamesNeverGuessAnInterface(t *testing.T) {
	cases := []struct {
		name, command string
		declared      []string
		wantText      string
	}{
		{"unknown name", "launch-rocket", nil, "no interface defines a message named \"launch-rocket\""},
		{"unknown interface/name", "power/return-to-dock", nil, "interface \"power\" has no message named \"return-to-dock\""},
		{"a shared name the endpoint declares twice", "stop", []string{api.INTERFACE_PORTOS_MEDIA_PLAYER, api.INTERFACE_PORTOS_ROBOTIC_VACUUM_CLEANER}, "name one: media-player/stop, robotic-vacuum-cleaner/stop"},
		{"a shared name the endpoint never declares", "pause", []string{api.INTERFACE_PORTOS_POWER}, "name one: flows/pause, media-player/pause, robotic-vacuum-cleaner/pause"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, messages, _ := newTestMessageCommand(succeeded(), true, tc.declared...)
			err := cmd.Run(t.Context(), RunParams{EndpointID: "ep/1", Command: tc.command})
			if exitcode.Code(err) != exitcode.ExitInvalid || !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("err = %v (exit %d), want invalid argument containing %q", err, exitcode.Code(err), tc.wantText)
			}
			if messages.sent != nil {
				t.Fatalf("sent %+v, want nothing sent", messages.sent.Message.Header)
			}
		})
	}
}

func TestMessageHumanReceiptRetainsOperationAndObservedStatus(t *testing.T) {
	for _, status := range []api.MessageRequestStatus{api.MessageRequestStatusQUEUED, api.MessageRequestStatusINPROGRESS, api.MessageRequestStatusSUCCEEDED, api.MessageRequestStatusPARTIALLYSUCCEEDED, api.MessageRequestStatusFAILED} {
		t.Run(string(status), func(t *testing.T) {
			formatter := &commandtest.LockedFormatter{}
			command := &MessageCommand{formatter: formatter}
			response := &api.MessageRequest{Id: "durable-request", Status: status,
				Results: []api.MessageRequestResult{}, Errors: []api.MessageRequestError{}}
			err := command.printResult(RunParams{Command: "power/turn-on", EndpointID: "ep/typed-alias"}, response)
			if status == api.MessageRequestStatusFAILED || status == api.MessageRequestStatusPARTIALLYSUCCEEDED {
				require.ErrorContains(t, err, "inspect its results and errors")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, []interface{}{"Message request durable-request for power/turn-on -> ep/typed-alias: " + string(status) + " (0 successful dispatches, 0 failed dispatches)"}, formatter.Outputs)
			require.Equal(t, status, response.Status, "formatting never promotes admission into success")
		})
	}
}

func TestMessageJSONOutputRetainsExactCanonicalReceiptAndPartialOutcomes(t *testing.T) {
	formatter := &commandtest.LockedFormatter{JSON: true}
	command := &MessageCommand{formatter: formatter}
	response := &api.MessageRequest{Id: "durable-request", Status: api.MessageRequestStatusPARTIALLYSUCCEEDED, Deadline: time.Now(), SyncDeadlineSeconds: 30,
		Results: []api.MessageRequestResult{{TargetId: "accepted-target", RouteId: "accepted-route"}},
		Errors:  []api.MessageRequestError{{TargetId: "uncertain-target", Code: api.TIMEDOUT}}}
	err := command.printResult(RunParams{Command: "turn-on", EndpointID: "ep/typed-alias"}, response)
	require.Error(t, err)
	require.Len(t, formatter.Outputs, 1)
	require.Same(t, response, formatter.Outputs[0], "JSON passes the canonical receipt to the shared formatter without a legacy wrapper")
	require.Equal(t, "accepted-target", response.Results[0].TargetId)
	require.Equal(t, "uncertain-target", response.Errors[0].TargetId)
	formatter.JSON, formatter.Outputs = false, nil
	require.Error(t, command.printResult(RunParams{Command: "turn-on", EndpointID: "ep/typed-alias"}, response))
	require.Equal(t, []interface{}{"Message request durable-request for turn-on -> ep/typed-alias: PARTIALLY_SUCCEEDED (1 successful dispatches, 1 failed dispatches)"}, formatter.Outputs)
}

func TestMessageMissingReceiptIsAnErrorWithoutOutput(t *testing.T) {
	formatter := &commandtest.LockedFormatter{}
	command := &MessageCommand{formatter: formatter}
	require.ErrorContains(t, command.printResult(RunParams{}, nil), "message request was not returned")
	require.Empty(t, formatter.Outputs)
}
