package message

import (
	"context"
	"errors"
	"fmt"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/commands/apiresource"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/transport"
	"go.uber.org/zap"
)

// queryLabel stands in for the endpoint ID when a result names a query's recipients.
const queryLabel = "query"

// RunQueryParams contains parameters for the RunQuery command.
type RunQueryParams struct {
	IdempotencyKey string
	Command        string
	// Query is the Port OS query expression, as JSON, that selects the recipients.
	Query string
	Args  []string
	Wait  bool
	Body  string
	// BodySet reports that --body was given, even as an empty string.
	BodySet bool
}

// RunQuery sends one message to every endpoint a query matches, as one message request. Port OS
// resolves the recipients (at most 100) and reports each one's outcome.
func (c *MessageCommand) RunQuery(ctx context.Context, params RunQueryParams) error {
	query, err := parseMessageQuery(params.Query)
	if err != nil {
		return err
	}
	run := RunParams{
		IdempotencyKey: params.IdempotencyKey,
		Command:        params.Command,
		Args:           params.Args,
		Wait:           params.Wait,
		Body:           params.Body,
		BodySet:        params.BodySet,
	}
	request, err := c.buildRequest(ctx, run)
	if err != nil {
		return err
	}
	request.Target = api.CreateMessageTarget{Query: query}

	header := request.Message.Header
	// The recipients are unknown here, so the resolver answers for any live hold that covers the
	// message. A hold serves one endpoint, and the cloud must not race its session.
	sender, err := c.resolver.For(ctx, "", header.Namespace, header.Name)
	if err != nil {
		return err
	}
	if transport.Held(sender) {
		return exitcode.NewInvalidArgument(fmt.Errorf("a query cannot send %s while a session hold or lease covers it; send it to the held endpoint with `port message`, or release the hold", params.Command))
	}
	c.logger.Logger().Info("sending message to a query",
		zap.String("namespace", header.Namespace), zap.String("name", header.Name), zap.String("version", header.Version))
	run.EndpointID = queryLabel
	return c.sendRequest(ctx, sender, request, run)
}

// parseMessageQuery reads the query that picks a message's recipients. An empty one is refused.
func parseMessageQuery(raw string) (*api.Query, error) {
	query, err := apiresource.DecodeQuery(raw)
	if err != nil {
		return nil, err
	}
	if *query == (api.Query{}) {
		return nil, exitcode.NewInvalidArgument(errors.New("the query is empty and would select every endpoint; add a condition"))
	}
	return query, nil
}
