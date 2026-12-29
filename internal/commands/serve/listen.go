package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/auth"
	"go.uber.org/zap"
)

const (
	// connectTimeout bounds one connection attempt, the token refresh in it included. Without it a request
	// on a connection that died while the computer slept waits for many minutes.
	connectTimeout = time.Minute
	// refusalWindow is how soon after a send a policy close is taken as the answer to it.
	refusalWindow = time.Minute
)

// errSessionEnded is a close the server uses both when the access token runs out, which is routine, and
// when the pairing is revoked. Only the next connection attempt tells them apart.
var errSessionEnded = errors.New("the server ended the session")

// listen keeps a paired connection open until ctx ends, the server refuses the pairing or the output
// closes. Everything else, such as a lost network or a restarting server, is retried for as long as it takes.
func (c *ServeCommand) listen(ctx context.Context, params ServeParams) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if c.formatter.IsQuiet() || params.Output == nil {
		params.Output = io.Discard
	}
	if c.formatter.IsQuiet() || params.Notices == nil {
		params.Notices = io.Discard
	}
	if params.Input != nil {
		params.input = scanLines(ctx, params.Input)
	}
	status := &connectionStatus{out: params.Notices, now: time.Now}
	backoff, renewed := c.firstRetry, false
	for {
		started := time.Now()
		connected, err := c.runConnection(ctx, params, status.connected)
		if ctx.Err() != nil {
			return nil
		}
		renewed = renewed && !connected
		if !connected && !renewed && errors.Is(err, apiclient.ErrUnauthorized) {
			// The token looked usable here but not to the server, for example because this clock is slow.
			if err = c.renewLogin(ctx); err == nil {
				renewed = true
				continue
			}
		}
		if refused := pairingRefused(err, params.PairCommand); refused != nil {
			return refused
		}
		if terminal(err) {
			return err
		}
		if connected && time.Since(started) >= maxBackoff {
			backoff = c.firstRetry
		}
		wait := retryWait(backoff, err)
		c.logger.Logger().Warn("WebSocket connection lost, will reconnect", zap.Error(err), zap.Duration("backoff", wait))
		status.lost(err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (c *ServeCommand) renewLogin(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	return c.authService.RefreshToken(ctx)
}

// errNoLiveEvents words a 403 without a reason. The server sends it when live events are off and when the
// listener ID is not the one of the login. A stored pairing keeps the two together, so only --endpoint-id can
// cause the second. The error carries no status, because its exit code must not read as a lost pairing.
var errNoLiveEvents = &apiclient.SetupError{Message: "the server refused this listener without a reason. Stopped listening. Most likely live events are not switched on at this server, so pairing again does not help. Try again later. If you passed --endpoint-id, check that it is the listener of this login"}

// pairingRefused words a refusal that only the user can fix, or returns nil for any other error.
func pairingRefused(err error, pair string) error {
	reason := ""
	switch {
	case errors.Is(err, apiclient.ErrNoReason):
		return errNoLiveEvents
	case errors.Is(err, auth.ErrNoCredentials):
		reason = "this profile is signed out"
	case errors.Is(err, auth.ErrTokenExpired), errors.Is(err, auth.ErrTokenInvalid), errors.Is(err, apiclient.ErrUnauthorized):
		reason = "the pairing of this listener was revoked or has expired"
	case errors.Is(err, apiclient.ErrForbidden):
		reason = "the server refused this listener"
		var refused *apiclient.APIError
		if errors.As(err, &refused) && refused.Message != nil && *refused.Message != "" {
			reason += " (" + *refused.Message + ")"
		}
	default:
		return nil
	}
	return &apiclient.SetupError{Err: err, Message: reason + ". Stopped listening. Pair it again, then create its subscriptions again:\n  " + pair}
}

// connectionStatus prints connection changes for a person or a log. Standard output carries messages only.
type connectionStatus struct {
	out    io.Writer
	now    func() time.Time
	seen   bool
	lostAt time.Time
	reason string
}

func (s *connectionStatus) print(format string, args ...any) {
	_, _ = fmt.Fprintf(s.out, "%s %s\n", s.now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func (s *connectionStatus) connected() {
	switch {
	case !s.seen:
		s.print("Connected. Waiting for messages. After a start, live changes can take a few minutes to begin.")
	default:
		// Wall-clock time: the monotonic clock stops while the computer sleeps.
		offline := s.now().Round(0).Sub(s.lostAt.Round(0)).Round(time.Second)
		s.print("Reconnected after %s. A change made while disconnected can arrive once, late, or not at all, so read the current state.", offline)
	}
	s.seen, s.reason, s.lostAt = true, "", time.Time{}
}

// lost reports the first failure of an outage and each new reason, not every attempt.
func (s *connectionStatus) lost(err error) {
	if s.lostAt.IsZero() {
		s.lostAt = s.now()
	}
	reason, next := "connection closed", "Retrying until it works"
	var refused *apiclient.APIError
	switch {
	case errors.As(err, &refused) && refused.StatusCode == http.StatusTooManyRequests:
		reason, next = "the server takes no more connections now (status: 429)", "Waiting as the server asks, then trying again"
		if refused.Message != nil && *refused.Message != "" {
			reason = *refused.Message + " (status: 429)"
		}
	case err != nil:
		reason = err.Error()
	}
	if reason == s.reason {
		return
	}
	s.reason = reason
	s.print("Not connected: %s. %s.", reason, next)
}
