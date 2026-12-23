package motion

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/portpowered/portos-cli/internal/api"
	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/movegrammar"
	"github.com/portpowered/portos-cli/internal/output"
	"github.com/portpowered/portos-cli/internal/transport"
	"go.uber.org/zap"
)

const (
	rcNamespace = "port1/systems/zero/capability-interfaces/remote-control"
	rcVersion   = "1.0"

	// endSessionTimeout bounds the cleanup end-session sent after a failure.
	endSessionTimeout = 10 * time.Second
)

// MoveCommand handles the `port message move <endpoint-id> <instructions...>` command.
type MoveCommand struct {
	resolver       transport.Resolver
	formatter      output.Formatter
	logger         *logging.LoggerRef
	configProvider *config.ManagerProvider
	// now and sleep pace the moves; tests replace them.
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// NewMoveCommand creates a new move command.
func NewMoveCommand(resolver transport.Resolver, formatter output.Formatter, logger *logging.LoggerRef, configProvider *config.ManagerProvider) *MoveCommand {
	return &MoveCommand{
		resolver:       resolver,
		formatter:      formatter,
		logger:         logger,
		configProvider: configProvider,
		now:            time.Now,
		sleep:          sleepFor,
	}
}

// sleepFor waits d, or until ctx ends.
func sleepFor(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// MoveParams contains parameters for the move command.
type MoveParams struct {
	EndpointID   string
	Instructions []string // Raw grammar strings, e.g. ["forward 1m", "rotate 90"]
}

// MoveResult is how many moves the device accepted. Acceptance is not a
// measurement: read spatial/pose to see where the robot ended up.
type MoveResult struct {
	EndpointID string `json:"endpoint_id"`
	Accepted   int    `json:"accepted"`
}

// Run executes the move command. It parses the grammar strings into
// instructions, then drives the endpoint through one remote-control session:
// start-session, one synchronous move per instruction, and end-session. A move
// answers once the device has accepted it, before it has finished driving, and
// a new move would take over from it, so the run waits out each move's
// duration (from when it was sent) before the next message. The run stops at
// the first move that fails, and the session is ended unless it never started.
// With --json the MoveResult is always printed, counting the moves accepted
// before any failure. A move or start-session whose request is not SUCCEEDED is
// a plain error: the outcome is unknown.
func (c *MoveCommand) Run(ctx context.Context, params MoveParams) error {
	if params.EndpointID == "" {
		return fmt.Errorf("endpoint ID is required")
	}
	if len(params.Instructions) == 0 {
		return fmt.Errorf("at least one movement instruction is required")
	}

	instructions, err := movegrammar.Parse(joinInstructions(params.Instructions), movegrammar.DefaultBounds)
	if err != nil {
		return exitcode.NewInvalidArgument(fmt.Errorf("invalid move grammar: %w", err))
	}

	c.logger.Logger().Info("executing move command",
		zap.String("endpoint_id", params.EndpointID),
		zap.Int("instruction_count", len(instructions)),
	)

	result, err := c.drive(ctx, params.EndpointID, instructions)
	if printErr := c.printResult(result); printErr != nil && err == nil {
		err = printErr
	}
	return err
}

// drive runs the session and returns the moves accepted so far with the first error.
func (c *MoveCommand) drive(ctx context.Context, endpointID string, instructions []movegrammar.Instruction) (MoveResult, error) {
	result := MoveResult{EndpointID: endpointID}

	sender, err := c.resolver.For(ctx, endpointID, rcNamespace, "move")
	if err != nil {
		return result, err
	}
	if transport.Held(sender) {
		// A motion hold owns the session: send only the moves.
		err := c.runMoves(ctx, sender, endpointID, instructions, &result)
		return result, err
	}

	if _, err := c.sendMessage(ctx, sender, endpointID, "start-session", nil); err != nil {
		return result, err
	}
	err = c.runMoves(ctx, sender, endpointID, instructions, &result)

	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), endSessionTimeout)
	defer cancel()
	if _, endErr := c.sendMessage(cleanup, sender, endpointID, "end-session", nil); endErr != nil {
		if err == nil {
			err = endErr
		} else {
			c.logger.Logger().Warn("end-session failed after a failed move", zap.Error(endErr))
		}
	}
	return result, err
}

func (c *MoveCommand) runMoves(ctx context.Context, sender transport.Sender, endpointID string, instructions []movegrammar.Instruction, result *MoveResult) error {
	for i, inst := range instructions {
		body := map[string]interface{}{
			"velocity": float32(inst.Velocity),
			"omega":    float32(inst.Omega),
			"duration": inst.Duration,
			"seqNum":   i + 1,
		}
		sentAt := c.now()
		if _, err := c.sendMessage(ctx, sender, endpointID, "move", body); err != nil {
			return err
		}
		result.Accepted++
		if err := c.sleep(ctx, time.Duration(inst.Duration)*time.Millisecond-c.now().Sub(sentAt)); err != nil {
			return fmt.Errorf("move %d: %w", i+1, err)
		}
	}
	return nil
}

func (c *MoveCommand) printResult(result MoveResult) error {
	if c.formatter.IsJSON() {
		return c.formatter.Print(result)
	}
	for i := range result.Accepted {
		if err := c.formatter.Print(fmt.Sprintf("move %d: accepted", i+1)); err != nil {
			return err
		}
	}
	return nil
}

// sendMessage dispatches one remote-control message to the endpoint and waits for its outcome.
func (c *MoveCommand) sendMessage(ctx context.Context, sender transport.Sender, endpointID, name string, body map[string]interface{}) (*api.MessageRequest, error) {
	if body == nil {
		// The server validates the body as an object, so a bodyless command sends {} (nil marshals to null).
		body = map[string]interface{}{}
	}
	messageType := rcNamespace + "/" + name
	sync := api.SyncResponseType
	request := &api.CreateMessageRequest{
		Target: api.CreateMessageTarget{
			Type: api.EndpointTarget,
			Id:   endpointID,
		},
		Message: api.Message{
			Type: &messageType,
			Header: &api.MessageHeader{
				Namespace: rcNamespace,
				Name:      name,
				Version:   rcVersion,
			},
			Body: body,
		},
		ResponseType: &sync,
	}

	response, err := sender.Send(ctx, request, uuid.NewString())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := apiclient.RequestFailure(response); err != nil {
		return response, fmt.Errorf("%s: %w", name, err)
	}
	if response == nil {
		return nil, fmt.Errorf("%s: no message request was returned", name)
	}
	if response.Status != api.MessageRequestStatusSUCCEEDED {
		return response, fmt.Errorf("%s: request %s is %s, not SUCCEEDED; the outcome is unknown", name, response.Id, response.Status)
	}
	return response, nil
}

// joinInstructions combines multiple instruction strings into a single
// comma-separated grammar expression.
func joinInstructions(parts []string) string {
	return strings.Join(parts, ", ")
}
