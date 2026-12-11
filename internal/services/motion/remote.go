package motion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/keepalive"
	"github.com/portpowered/portos-cli/internal/portos"
	"github.com/portpowered/portos-cli/internal/services/holds"
)

// remoteState is what the hold knows about the robot's remote control.
type remoteState int

const (
	// remoteInactive: remote control is not started (the hold just opened, or a
	// trip ended it). Nothing is kept alive, and a close sends only the dock.
	remoteInactive remoteState = iota
	// remoteActive: start-session succeeded. Keepalive moves run while the agent
	// is idle, and a trip or a close ends remote control first.
	remoteActive
	// remoteUncertain: a start-session failed in a way that may still have put
	// the robot in remote control or off its dock (startWorthRetrying). Nothing
	// is kept alive, but a trip or a close still sends end-session.
	remoteUncertain
)

// move sends an agent move, first starting remote control when it is not
// active. A start that fails is the move's answer, and the move is not sent.
func (s *session) move(ctx context.Context, body map[string]any) (*api.MessageRequest, error) {
	s.mu.Lock()
	active := s.remote == remoteActive
	s.mu.Unlock()
	if !active {
		if reply, err := s.startRemote(ctx); err != nil || reply.Status != api.MessageRequestStatusSUCCEEDED {
			return reply, err
		}
	}
	return s.send(ctx, body)
}

// keepalive sends a keepalive move if one is due, then re-arms the timer.
func (s *session) keepalive(mirror bool) {
	s.mu.Lock()
	last, idle := s.lastMoveAt, s.dead || s.remote != remoteActive
	s.mu.Unlock()
	if idle {
		s.pendingMirror = false
		return
	}
	body, due := keepalive.Next(s.svc.mode, last, s.svc.clock.Now(), mirror)
	if !due {
		s.arm()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), keepaliveTimeout)
	defer cancel()
	_, err := s.send(ctx, body)
	s.pendingMirror = s.svc.mode == keepalive.ModeFidget && !mirror && err == nil && !s.isDead()
	s.arm()
}

// arm schedules the next keepalive check for 20 s after the last move started.
func (s *session) arm() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.mu.Lock()
	last, idle := s.lastMoveAt, s.dead || s.remote != remoteActive // without remote control there is nothing to keep alive
	s.mu.Unlock()
	if idle {
		return
	}
	d := keepalive.Interval - s.svc.clock.Now().Sub(last)
	if d <= 0 {
		signal(s.kick)
		return
	}
	s.timer = s.svc.clock.AfterFunc(d, func() { signal(s.kick) })
}

// send assigns the next seqNum to a copy of body, sends the move and reacts to the outcome.
func (s *session) send(ctx context.Context, body map[string]any) (*api.MessageRequest, error) {
	out := make(map[string]any, len(body)+1)
	for k, v := range body {
		out[k] = v
	}
	s.mu.Lock()
	s.seq++
	out[seqNumKey] = s.seq
	s.lastMoveAt = s.svc.clock.Now()
	s.mu.Unlock()

	reply, err := s.svc.client.SendSync(ctx, s.endpoint, api.INTERFACE_PORTOS_REMOTE_CONTROL, api.INTERFACE_PORTOS_REMOTE_CONTROL_MOVE, out)
	switch {
	case err != nil:
		if portos.IsUnauthorized(err) {
			s.fatal(holds.ReasonAuthRejected, err.Error())
		}
	case portos.HasCode(reply, providerNotActive):
		s.fatal(holds.ReasonRemoteControlNotActive, "the robot is not in remote control; it is probably on its dock")
	case reply != nil && reply.Status == api.MessageRequestStatusSUCCEEDED:
		s.cachePose(reply)
	}
	return reply, err
}

func (s *session) cachePose(reply *api.MessageRequest) {
	if len(reply.Results) == 0 || reply.Results[0].Message == nil {
		return
	}
	raw, err := json.Marshal(reply.Results[0].Message.Body)
	if err != nil {
		return
	}
	var body api.RemoteControlInterfaceMoveResponseMessage
	if json.Unmarshal(raw, &body) != nil || len(body.Pose.Point.Coordinates) == 0 {
		return
	}
	s.mu.Lock()
	s.pose = &body.Pose
	s.poseAt = s.svc.clock.Now()
	s.mu.Unlock()
}

// startRemote starts remote control on the hold's goroutine, trying up to
// StartAttempts times (startSession). On success remote control is active.
// A start Port OS rejects for the credentials ends the hold. A start that may
// have landed leaves remote control uncertain, so a close still ends it; any
// other failure leaves the state as it was. The reply is never nil without an
// error.
func (s *session) startRemote(ctx context.Context) (*api.MessageRequest, error) {
	start := api.INTERFACE_PORTOS_REMOTE_CONTROL_START_SESSION
	reply, err := s.svc.startSession(ctx, s.endpoint, func(d time.Duration) error { return s.sleep(ctx, d) })
	startErr := replyError(start, reply, err)
	switch {
	case startErr == nil:
		s.mu.Lock()
		s.remote = remoteActive
		s.mu.Unlock()
	case err != nil && portos.IsUnauthorized(err):
		s.fatal(holds.ReasonAuthRejected, err.Error())
	case startWorthRetrying(reply, err):
		s.mu.Lock()
		s.remote = remoteUncertain
		s.mu.Unlock()
	}
	if reply == nil && err == nil {
		err = startErr
	}
	return reply, err
}

// shutdown runs on the hold's goroutine after any move in flight has finished.
// It ends remote control when it is active or may be, then sends the robot home.
func (s *session) shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	queued := s.queue
	s.queue = nil
	notActive := s.dead && s.deadReason == holds.ReasonRemoteControlNotActive
	remote := s.remote
	s.mu.Unlock()
	for _, j := range queued {
		j.done <- result{err: errEnded}
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if notActive {
		return nil // the robot is already docked: nothing to send
	}
	if remote == remoteInactive {
		return s.svc.sendHome(ctx, s.endpoint)
	}
	return s.svc.endAndSendHome(ctx, s.endpoint)
}

// startMayHaveLanded reports whether a failed start-session may still have
// put the robot in remote control: no reply came back, the provider timed out,
// or Port OS ended the dispatch TIMED_OUT at the request deadline. An auth
// rejection never reached the robot.
func startMayHaveLanded(reply *api.MessageRequest, err error) bool {
	if err != nil {
		return !portos.IsUnauthorized(err)
	}
	return reply == nil || portos.HasCode(reply, string(api.ErrorCodePROVIDERTIMEOUT)) || portos.OutcomeUnknown(reply)
}

// startWorthRetrying reports whether a failed start-session may succeed when
// sent again: it may have landed, or the robot was still moving when the
// provider's wait ended (remote_control_not_started). Both may leave the robot
// in remote control or off its dock.
func startWorthRetrying(reply *api.MessageRequest, err error) bool {
	return startMayHaveLanded(reply, err) || portos.HasCode(reply, providerNotStarted)
}

// startSession sends start-session, and sends it again while the failure is
// worth retrying, up to StartAttempts tries. Each try has startTimeout within
// ctx. wait pauses between tries; an error from it stops the retries.
func (m *service) startSession(ctx context.Context, endpoint string, wait func(time.Duration) error) (*api.MessageRequest, error) {
	start := api.INTERFACE_PORTOS_REMOTE_CONTROL_START_SESSION
	for try := 1; ; try++ {
		tryCtx, cancel := context.WithTimeout(ctx, startTimeout)
		reply, err := m.client.SendSync(tryCtx, endpoint, api.INTERFACE_PORTOS_REMOTE_CONTROL, start, map[string]any{})
		cancel()
		if replyError(start, reply, err) == nil || try == StartAttempts || !startWorthRetrying(reply, err) || wait(StartRetryPause) != nil {
			return reply, err
		}
	}
}

// endAndSendHome sends end-session, then return-to-dock, even if the caller
// gave up. Each send has its own budget, so a provider that times out on
// end-session still leaves the dock its full time.
func (m *service) endAndSendHome(ctx context.Context, endpoint string) error {
	var errs []error
	if err := m.closeSend(ctx, endpoint, api.INTERFACE_PORTOS_REMOTE_CONTROL, api.INTERFACE_PORTOS_REMOTE_CONTROL_END_SESSION); err != nil {
		errs = append(errs, err)
	}
	if err := m.sendHome(ctx, endpoint); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// sendHome sends return-to-dock, and sends it again after a pause while the
// replies fail, up to DockAttempts tries. A provider that timed out often
// answers the next try. An auth rejection is not retried: the next try would be rejected too.
func (m *service) sendHome(ctx context.Context, endpoint string) error {
	dock := api.INTERFACE_PORTOS_ROBOTIC_VACUUM_CLEANER_RETURN_TO_DOCK
	for try := 1; ; try++ {
		err := m.closeSend(ctx, endpoint, api.INTERFACE_PORTOS_ROBOTIC_VACUUM_CLEANER, dock)
		if err == nil || portos.IsUnauthorized(err) {
			return err
		}
		if try == DockAttempts {
			return fmt.Errorf("%w (sent %d times)", err, try)
		}
		m.pause(DockRetryPause)
	}
}

// closeSend sends one message of a close on its own budget, detached from the caller.
func (m *service) closeSend(ctx context.Context, endpoint, namespace, name string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	reply, err := m.client.SendSync(ctx, endpoint, namespace, name, map[string]any{})
	return replyError(name, reply, err)
}

// pause waits d on the service clock.
func (m *service) pause(d time.Duration) {
	done := make(chan struct{})
	t := m.clock.AfterFunc(d, func() { close(done) })
	defer t.Stop()
	<-done
}
