package commandtest

import (
	"context"
	"errors"
	"net"

	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/transport"
)

// ScriptedMessages answers each Send with the next scripted response and records the requests.
type ScriptedMessages struct {
	Sent      []*api.CreateMessageRequest
	Responses []*api.MessageRequest
}

func (s *ScriptedMessages) Send(_ context.Context, request *api.CreateMessageRequest, _ ...string) (*api.MessageRequest, error) {
	s.Sent = append(s.Sent, request)
	if len(s.Responses) < len(s.Sent) {
		return &api.MessageRequest{Id: "req", Status: api.MessageRequestStatusSUCCEEDED}, nil
	}
	return s.Responses[len(s.Sent)-1], nil
}

func (s *ScriptedMessages) Hold(context.Context, string) (*api.MessageRequestHoldEnd, error) {
	return nil, errors.New("no session hold in this fake")
}

type ScriptedMessageClient struct {
	apiclient.Client
	Script *ScriptedMessages
}

func (c *ScriptedMessageClient) Messages() apiclient.MessagesClient { return c.Script }

func (c *ScriptedMessageClient) Relay() apiclient.RelayClient {
	return RelayClient{Err: errors.New("no relay in tests")}
}

// HeldSender is a Sender that reports a motion hold and records what it was sent.
type HeldSender struct{ Script *ScriptedMessages }

func (h *HeldSender) Held() bool { return true }

func (h *HeldSender) Send(ctx context.Context, request *api.CreateMessageRequest, _ string) (*api.MessageRequest, error) {
	return h.Script.Send(ctx, request)
}

type FixedResolver struct{ Sender transport.Sender }

func (f FixedResolver) For(context.Context, string, string, string) (transport.Sender, error) {
	return f.Sender, nil
}

// CloudSender is the cloud path: a Sender that is not a hold.
type CloudSender struct{ Script *ScriptedMessages }

func (c CloudSender) Send(ctx context.Context, request *api.CreateMessageRequest, _ string) (*api.MessageRequest, error) {
	return c.Script.Send(ctx, request)
}

type RelayClient struct {
	apiclient.Client
	Issued *api.RelayCredentials
	Err    error
}

func (c RelayClient) Relay() apiclient.RelayClient { return c }

func (c RelayClient) Credentials(context.Context) (*api.RelayCredentials, error) {
	return c.Issued, c.Err
}

func (c RelayClient) Proxied() bool { return false }

func (c RelayClient) Tunnel(context.Context) (net.Conn, error) {
	return nil, errors.New("no relay tunnel in tests")
}
