package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"time"

	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/logging"
	"github.com/portpowered/portos-cli/internal/output"
	"go.uber.org/zap"
)

const (
	initialBackoff = 1 * time.Second
	maxBackoff     = 30 * time.Second
	// maxServerWait bounds the wait that a server can ask for, so a wrong value cannot silence a listener.
	maxServerWait = 10 * time.Minute
)

// ServeCommand handles the serve command business logic
type ServeCommand struct {
	apiClient   apiclient.Client
	formatter   output.Formatter
	authService auth.Service
	logger      *logging.LoggerRef
	// firstRetry is the wait before the first reconnect; it doubles up to maxBackoff.
	firstRetry time.Duration
}

// NewServeCommand creates a new serve command
func NewServeCommand(apiClient apiclient.Client, formatter output.Formatter, authService auth.Service, logger *logging.LoggerRef) *ServeCommand {
	return &ServeCommand{
		apiClient:   apiClient,
		formatter:   formatter,
		authService: authService,
		logger:      logger,
		firstRetry:  initialBackoff,
	}
}

// ServeParams contains parameters for the serve command
type ServeParams struct {
	EndpointID string
	ReadOnly   bool
	Input      io.Reader
	Output     io.Writer
	// Notices receives connection changes of a paired listener, so Output carries messages only.
	Notices io.Writer
	// PairCommand is the login command that pairs a listener, for notices that tell the user to run it.
	PairCommand string
	input       <-chan inputLine
}

// ServeEvent represents a received WebSocket event for output
type ServeEvent struct {
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
}

// Serve connects to the backend WebSocket and reads incoming events.
// It automatically reconnects with exponential backoff on connection drops.
// It blocks until the context is cancelled (SIGINT/SIGTERM) the login is missing or refused with
// 401, or the output closes.
func (c *ServeCommand) Serve(ctx context.Context, params ServeParams) error {
	if params.EndpointID != "" {
		return c.listen(ctx, params)
	}
	if params.Notices != nil && !c.formatter.IsQuiet() {
		_, _ = fmt.Fprintf(params.Notices, "Note: this login is not paired for events, so device changes do not appear here. To pair one, run:\n  %s\n", params.PairCommand)
	}
	backoff := c.firstRetry
	attempt := 0

	for {
		started := time.Now()
		connected, err := c.runConnection(ctx, params, func() {})

		// Context cancelled — clean shutdown
		if ctx.Err() != nil {
			c.logger.Logger().Info("shutting down WebSocket connection")
			if !c.formatter.IsJSON() && !c.formatter.IsQuiet() {
				return c.formatter.Print("Disconnected.\n")
			}
			return nil
		}

		// A closed output ends the stream. Nothing else the server does is final here: it also uses a policy
		// close and most refusals for passing faults.
		var output streamError
		if errors.As(err, &output) {
			return err
		}

		// Signing in again is the user's to do; retrying cannot.
		if errors.Is(err, auth.ErrNoCredentials) || errors.Is(err, auth.ErrTokenExpired) || errors.Is(err, auth.ErrTokenInvalid) || errors.Is(err, apiclient.ErrUnauthorized) {
			return err
		}

		// Reset backoff after a successful connection that ran for a while
		if connected && time.Since(started) >= maxBackoff {
			backoff = c.firstRetry
			attempt = 0
		}

		attempt++
		wait := retryWait(backoff, err)

		// Connection dropped — attempt reconnection
		if err != nil {
			c.logger.Logger().Warn("WebSocket connection lost, will reconnect",
				zap.Error(err),
				zap.Int("attempt", attempt),
				zap.Duration("backoff", wait))
			if !c.formatter.IsJSON() && !c.formatter.IsQuiet() {
				if printErr := c.formatter.Print(fmt.Sprintf("Connection lost: %v. Reconnecting in %s (attempt %d)...\n", err, wait.Round(time.Millisecond), attempt)); printErr != nil {
					return printErr
				}
			}
		} else {
			c.logger.Logger().Info("WebSocket connection closed, will reconnect",
				zap.Int("attempt", attempt),
				zap.Duration("backoff", wait))
		}

		// Wait for backoff or context cancellation
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}

		// Exponential backoff
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

// retryWait is how long to wait before the next attempt. A server that asks for a pause gets at least that, up to
// maxServerWait. The random extra keeps listeners that were turned away together from returning together.
func retryWait(backoff time.Duration, err error) time.Duration {
	var refused *apiclient.APIError
	if !errors.As(err, &refused) || refused.RetryAfter <= 0 && refused.StatusCode != http.StatusTooManyRequests {
		return backoff
	}
	wait := max(backoff, min(refused.RetryAfter, maxServerWait))
	return wait + rand.N(wait/4+1)
}

// runConnection establishes a single WebSocket connection and reads events
// until the connection drops or the context is cancelled. Returns whether
// a connection was successfully established and any error. onConnect runs once it is.
func (c *ServeCommand) runConnection(ctx context.Context, params ServeParams, onConnect func()) (connected bool, err error) {
	wsClient := c.apiClient.WebSocket()

	c.logger.Logger().Info("connecting to Port OS WebSocket")

	if params.EndpointID != "" {
		dialCtx, cancel := context.WithTimeout(ctx, connectTimeout)
		defer cancel()
		err = wsClient.ConnectMessages(dialCtx, params.EndpointID)
	} else {
		err = wsClient.Connect(ctx)
	}
	if err != nil {
		return false, fmt.Errorf("failed to connect: %w", err)
	}
	defer func() {
		if closeErr := wsClient.Close(); closeErr != nil {
			c.logger.Logger().Debug("closing WebSocket", zap.Error(closeErr))
		}
	}()

	if params.EndpointID == "" && !c.formatter.IsJSON() && !c.formatter.IsQuiet() {
		if printErr := c.formatter.Print("Connected to Port OS. Listening for events...\n"); printErr != nil {
			return true, streamError{printErr}
		}
	}
	c.logger.Logger().Info("WebSocket connection established")
	onConnect()

	// Start ping loop in background
	pingCtx, pingCancel := context.WithCancel(ctx)
	defer pingCancel()
	pingErrCh := make(chan error, 1)
	go func() {
		pingErrCh <- wsClient.StartPingLoop(pingCtx)
	}()

	if params.EndpointID != "" {
		return true, exchange(pingCtx, wsClient, params, pingErrCh)
	}
	// Read loop
	readErrCh := make(chan error, 1)
	go func() {
		for {
			message, err := wsClient.ReadMessage()
			if err != nil {
				readErrCh <- err
				return
			}
			if err := c.handleMessage(message); err != nil {
				readErrCh <- streamError{err}
				return
			}
		}
	}()

	// Wait for context cancellation or error
	select {
	case <-ctx.Done():
		return true, ctx.Err()
	case err := <-pingErrCh:
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		return true, fmt.Errorf("ping failed: %w", err)
	case err := <-readErrCh:
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		return true, err
	}
}

func (c *ServeCommand) handleMessage(message []byte) error {
	if c.formatter.IsJSON() {
		event := ServeEvent{
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Message:   json.RawMessage(message),
		}
		return c.formatter.Print(event)
	}
	return c.formatter.Print(string(message) + "\n")
}
