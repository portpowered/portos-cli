package apiresource

import (
	"context"
	"errors"
	"net/http"
	"time"

	apiclient "github.com/portpowered/portos-cli/internal/api_client"
)

const (
	codeKeyInFlight = "IDEMPOTENCY_KEY_IN_FLIGHT"
	// attempts is how often a request is sent when no answer says whether it arrived.
	attempts = 3
	// writeLimit bounds one attempt of a change. The API answers its slowest one, an agent's start, within
	// 40 seconds.
	writeLimit = time.Minute
)

// WriteUntilAnswered sends one change, and sends it again under the same key while no answer says that it
// arrived.
func WriteUntilAnswered(ctx context.Context, client apiclient.Client, path string, body any, options apiclient.WriteOptions, out any, between time.Duration) error {
	for attempt := 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, writeLimit)
		err := client.Resources().Write(attemptCtx, path, body, options, out)
		cancel()
		if err == nil || attempt == attempts || !Unanswered(err) {
			return err
		}
		if waitErr := Pause(ctx, between); waitErr != nil {
			return errors.Join(err, waitErr)
		}
	}
}

// Unanswered reports whether err leaves open what happened to the request: it got no answer, the server
// failed, or an earlier attempt with the same key is still being handled.
func Unanswered(err error) bool {
	var setup *apiclient.SetupError
	if errors.As(err, &setup) {
		return false
	}
	var apiErr *apiclient.APIError
	if !errors.As(err, &apiErr) {
		return true
	}
	return apiErr.StatusCode >= http.StatusInternalServerError || ValueOr(apiErr.Code, "") == codeKeyInFlight
}

// Pause waits, or returns early when ctx ends.
func Pause(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
