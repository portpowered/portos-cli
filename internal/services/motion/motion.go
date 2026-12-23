// Package motion drives a robot's remote control for a hold. One goroutine per
// hold owns that hold's FIFO queue of moves and sends them one at a time.
// Opening a hold sends nothing to the robot: the first move starts remote
// control, and while it is active the goroutine sends keepalive moves when the
// agent is idle so the robot keeps it. A go-to-point trip ends remote control,
// and the next move starts it again.
package motion

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/clock"
	"github.com/portpowered/portos-cli/internal/keepalive"
	"github.com/portpowered/portos-cli/internal/portos"
	"github.com/portpowered/portos-cli/internal/services/holds"
)

// providerNotActive is the provider code of a move sent to a robot that is not
// in remote control (it is back on its dock).
const providerNotActive = "remote_control_not_active"

// providerNotStarted is a start-session whose wait ended while the robot was still moving.
const providerNotStarted = "remote_control_not_started"

const seqNumKey = "seqNum"

const (
	// keepaliveTimeout bounds one keepalive send so a hung request cannot block queued moves or the dock.
	keepaliveTimeout = 15 * time.Second
	// closeTimeout bounds each send of a close (end-session, every return-to-dock try), which runs even if the caller gave up.
	closeTimeout = 30 * time.Second
	// DockAttempts is how many times a close sends return-to-dock while the replies fail.
	DockAttempts = 3
	// DockRetryPause is how long a close waits before it sends return-to-dock again.
	DockRetryPause = 10 * time.Second
	// CloseBudget is the longest a close can take: end-session, then every return-to-dock try and the pauses between them.
	CloseBudget = closeTimeout*(1+DockAttempts) + DockRetryPause*(DockAttempts-1)
	// TripTimeout is how long GoToPoint waits for the robot to arrive before it
	// sends stop and fails with CodeGoToPointTimeout.
	TripTimeout = 180 * time.Second
	// TripPollInterval is how often GoToPoint reads the operational state while the robot travels.
	TripPollInterval = time.Second
	// tripStateFailures is how many state reads in a row may fail before the trip is given up.
	tripStateFailures = 3
	// tripCleanupTimeout bounds the stop that follows a failed trip and the pose read after an arrival, which run even
	// if the caller gave up.
	tripCleanupTimeout = 40 * time.Second
	// startTimeout bounds each start-session try. It outlasts Port OS's own 30 s request deadline, so a slow provider
	// answers with its typed timeout.
	startTimeout = 40 * time.Second
	// StartAttempts is how many times a move that finds remote control inactive sends start-session, while the
	// provider times out, no answer comes back or the robot is still leaving its dock.
	StartAttempts = 3
	// StartRetryPause is how long the CLI waits before it sends start-session again.
	StartRetryPause = 5 * time.Second
)

// Provider codes GoToPoint adds to the ones Port OS returns.
const (
	// CodeGoToPointFailed is a trip on which the robot reported ERROR.
	CodeGoToPointFailed = "go_to_point_failed"
	// CodeGoToPointTimeout is a trip that did not finish within TripTimeout; the robot was told to stop.
	CodeGoToPointTimeout = "go_to_point_timeout"
	// CodeGoToPointStateUnavailable is a trip whose operational state could not be read.
	CodeGoToPointStateUnavailable = "go_to_point_state_unavailable"
)

// Errors a Move can return besides transport errors.
var (
	errUnknownHold = errors.New("motion: no motion session for that hold")
	errEnded       = errors.New("motion: the motion session has ended")
)

// Status is a snapshot of one hold's motion session.
type Status struct {
	SeqNum        int
	LastMoveAt    time.Time
	LastPose      *api.SpatialInterfacePoseAttribute
	KeepaliveMode string
	// Pending counts agent moves queued or in flight.
	Pending int
}

// Service is the motion session of the session host.
type Service interface {
	holds.Session

	// Move queues an agent move for the hold, rewrites its seqNum, waits for it
	// to run and returns Port OS's reply unchanged. A reply that reports a failed
	// move is a reply, not an error.
	//
	// When remote control is inactive (the hold just opened, or a trip ended it)
	// the move first starts it, sending start-session up to StartAttempts times.
	// A start that fails is that move's answer, its reply or its error, and the
	// move itself is not sent. The hold stays open with remote control inactive,
	// so the next move tries again; only a start Port OS rejects for the
	// credentials ends the hold.
	Move(ctx context.Context, holdID string, body map[string]any) (*api.MessageRequest, error)
	// GoToPoint sends the robot to the point in body (a robotic-vacuum-cleaner
	// go-to-point body; the frame may be left out and is then the one the robot's
	// pose reports) as one operation: it ends remote control when it is active,
	// sends go-to-point and waits for the robot to leave GOING_TO_POINT. Remote
	// control stays inactive afterwards; the next move starts it again.
	//
	// The trip runs on the hold's goroutine like a move, so a move sent while a
	// trip is under way waits behind it. A refusal by Port OS (invalid_value,
	// value_out_of_range, map_not_active, go_to_point_not_started) is a FAILED
	// reply, not an error. A trip that fails (CodeGoToPointFailed,
	// CodeGoToPointTimeout, CodeGoToPointStateUnavailable) is a *holds.Error. On
	// success the reply carries the operational state on arrival and the pose
	// when the robot reports one, and that pose is cached for LastPose.
	GoToPoint(ctx context.Context, holdID string, body map[string]any) (*api.MessageRequest, error)
	// LastPose is the pose the last trip arrived at, and when it was cached. A
	// move or keepalive the robot accepted forgets it, since a move reads no
	// pose and the robot has since moved.
	LastPose(holdID string) (api.SpatialInterfacePoseAttribute, time.Time, bool)
	// Status reports the hold's motion state. An unknown hold reports the zero Status.
	Status(holdID string) Status
}

type service struct {
	client  portos.Client
	state   portos.StateReader
	clock   clock.Clock
	mode    keepalive.Mode
	onFatal func(holdID string, reason holds.Reason, detail string)

	mu       sync.Mutex
	sessions map[string]*session
}

var _ Service = (*service)(nil)

// New returns a motion Service. state reads the operational state and pose
// during a GoToPoint; without it GoToPoint is refused. onFatal is called, on its own goroutine, when a
// hold's session cannot continue (the robot left remote control, or Port OS
// rejected the credentials); it may be nil. An unknown mode becomes the default.
func New(client portos.Client, state portos.StateReader, c clock.Clock, mode keepalive.Mode, onFatal func(holdID string, reason holds.Reason, detail string)) Service {
	if !mode.Valid() {
		mode = keepalive.Default
	}
	return &service{client: client, state: state, clock: c, mode: mode, onFatal: onFatal, sessions: map[string]*session{}}
}

type result struct {
	reply *api.MessageRequest
	err   error
}

type job struct {
	ctx      context.Context
	body     map[string]any
	trip     bool // a go-to-point trip, not a single move
	done     chan result
	canceled atomic.Bool
}

type closeRequest struct {
	ctx  context.Context
	done chan error
}

type session struct {
	svc      *service
	id       string
	endpoint string

	wake     chan struct{}
	kick     chan struct{}
	closeReq chan closeRequest
	closing  chan struct{} // closed when a Close is requested, so a trip in flight gives way
	closeOne sync.Once
	exited   chan struct{}
	closeErr error // set before exited is closed

	// Loop-owned: only the run goroutine touches these after Open returns.
	timer         clock.Timer
	pendingMirror bool

	mu         sync.Mutex
	queue      []*job
	running    bool
	seq        int
	lastMoveAt time.Time
	pose       *api.SpatialInterfacePoseAttribute
	poseAt     time.Time
	// frame is the map frame of the newest trip. The robot reports no pose
	// after a trip until a move starts remote control, so the next trip takes it from here.
	frame      string
	dead       bool
	closed     bool
	remote     remoteState
	deadReason holds.Reason
}

func (m *service) find(holdID string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[holdID]
	if !ok {
		return nil, errUnknownHold
	}
	return s, nil
}

// replyError turns a reply that is not SUCCEEDED, or a transport error, into an error.
func replyError(name string, reply *api.MessageRequest, err error) error {
	if err != nil {
		return err
	}
	if reply == nil {
		return fmt.Errorf("%s: no reply", name)
	}
	if reply.Status != api.MessageRequestStatusSUCCEEDED {
		codes := portos.ProviderCodes(reply)
		if portos.OutcomeUnknown(reply) {
			codes = append(codes, string(api.TIMEDOUT))
		}
		return fmt.Errorf("%s: request %s ended %s %s", name, reply.Id, reply.Status, strings.Join(codes, " "))
	}
	return nil
}

// Open registers the hold's motion session. It sends nothing to the robot:
// remote control starts with the first move.
func (m *service) Open(_ context.Context, holdID, endpointID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, live := m.sessions[holdID]; live {
		return fmt.Errorf("motion: hold %s already has a motion session", holdID)
	}
	s := &session{
		svc: m, id: holdID, endpoint: endpointID,
		wake: make(chan struct{}, 1), kick: make(chan struct{}, 1),
		closeReq: make(chan closeRequest, 1), closing: make(chan struct{}), exited: make(chan struct{}),
		lastMoveAt: m.clock.Now(),
	}
	m.sessions[holdID] = s
	go s.run()
	return nil
}

func (m *service) Close(ctx context.Context, holdID string, _ holds.Ending) error {
	s, err := m.find(holdID)
	if err != nil {
		return nil // the hold was never opened, or is already closed and pruned
	}
	defer m.prune(holdID, s)
	s.closeOne.Do(func() { close(s.closing) })
	select {
	case <-s.exited:
		return s.closeErr
	default:
	}
	req := closeRequest{ctx: ctx, done: make(chan error, 1)}
	// Hand the request over first, even when ctx is already done: the robot is
	// still sent home, on a context detached from the caller's.
	select {
	case s.closeReq <- req:
		return s.waitClosed(ctx, req)
	default:
	}
	select {
	case s.closeReq <- req:
		return s.waitClosed(ctx, req)
	case <-s.exited:
		return s.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// waitClosed waits for the hold's goroutine to answer. If the goroutine exited
// without reading the request, the earlier ending's result stands.
func (s *session) waitClosed(ctx context.Context, req closeRequest) error {
	select {
	case err := <-req.done:
		return err
	case <-s.exited:
		return s.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// prune forgets a session once its goroutine has exited.
func (m *service) prune(holdID string, s *session) {
	select {
	case <-s.exited:
	default:
		return
	}
	m.mu.Lock()
	if m.sessions[holdID] == s {
		delete(m.sessions, holdID)
	}
	m.mu.Unlock()
}

func (m *service) Move(ctx context.Context, holdID string, body map[string]any) (*api.MessageRequest, error) {
	s, err := m.find(holdID)
	if err != nil {
		return nil, err
	}
	j := &job{ctx: ctx, body: body, done: make(chan result, 1)}
	s.mu.Lock()
	if s.closed || s.dead {
		s.mu.Unlock()
		return nil, errEnded
	}
	s.queue = append(s.queue, j)
	s.mu.Unlock()
	signal(s.wake)
	select {
	case r := <-j.done:
		return r.reply, r.err
	case <-ctx.Done():
		j.canceled.Store(true)
		return nil, ctx.Err()
	}
}

func (m *service) GoToPoint(ctx context.Context, holdID string, body map[string]any) (*api.MessageRequest, error) {
	s, err := m.find(holdID)
	if err != nil {
		return nil, err
	}
	j := &job{ctx: ctx, body: body, trip: true, done: make(chan result, 1)}
	s.mu.Lock()
	if s.closed || s.dead {
		s.mu.Unlock()
		return nil, errEnded
	}
	s.queue = append(s.queue, j)
	s.mu.Unlock()
	signal(s.wake)
	// A caller that gives up does not leave the robot travelling: the trip on
	// the hold's goroutine sees the context end and stops the robot before it
	// frees the queue.
	r := <-j.done
	return r.reply, r.err
}

func (m *service) LastPose(holdID string) (api.SpatialInterfacePoseAttribute, time.Time, bool) {
	s, err := m.find(holdID)
	if err != nil {
		return api.SpatialInterfacePoseAttribute{}, time.Time{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pose == nil {
		return api.SpatialInterfacePoseAttribute{}, time.Time{}, false
	}
	return *s.pose, s.poseAt, true
}

func (m *service) Status(holdID string) Status {
	s, err := m.find(holdID)
	if err != nil {
		return Status{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{SeqNum: s.seq, LastMoveAt: s.lastMoveAt, KeepaliveMode: string(m.mode), Pending: len(s.queue)}
	if s.running {
		st.Pending++
	}
	if s.pose != nil {
		pose := *s.pose
		st.LastPose = &pose
	}
	return st
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// run is the hold's goroutine: it owns the queue, the keepalive timer and every send.
func (s *session) run() {
	for {
		select {
		case req := <-s.closeReq:
			s.closeErr = s.shutdown(req.ctx)
			close(s.exited) // before answering, so the closer's prune sees it
			req.done <- s.closeErr
			return
		default:
		}
		if j := s.pop(); j != nil {
			s.runAgent(j)
			continue
		}
		if s.pendingMirror {
			s.keepalive(true)
			continue
		}
		select {
		case <-s.wake:
		case <-s.kick:
			s.keepalive(false)
		case req := <-s.closeReq:
			s.closeErr = s.shutdown(req.ctx)
			close(s.exited) // before answering, so the closer's prune sees it
			req.done <- s.closeErr
			return
		}
	}
}

func (s *session) pop() *job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return nil
	}
	j := s.queue[0]
	s.queue = s.queue[1:]
	s.running = true
	return j
}

func (s *session) runAgent(j *job) {
	s.pendingMirror = false // an agent move supersedes a fidget's mirror
	var r result
	switch {
	case j.canceled.Load() || j.ctx.Err() != nil:
		r.err = context.Cause(j.ctx)
		if r.err == nil {
			r.err = context.Canceled
		}
	case s.isDead():
		r.err = errEnded
	case j.trip:
		r.reply, r.err = s.goToPoint(j.ctx, j.body)
	default:
		r.reply, r.err = s.move(j.ctx, j.body)
	}
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
	s.arm()
	j.done <- r
}

func (s *session) isDead() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dead
}

// fatal marks the session dead, refuses its queued moves and tells the owner of
// the hold, once. The owner usually releases the hold, which closes this
// session, so it is told from another goroutine.
func (s *session) fatal(reason holds.Reason, detail string) {
	s.mu.Lock()
	if s.dead {
		s.mu.Unlock()
		return
	}
	s.dead = true
	s.deadReason = reason
	queued := s.queue
	s.queue = nil
	s.mu.Unlock()
	s.pendingMirror = false
	for _, j := range queued {
		j.done <- result{err: errEnded}
	}
	if s.svc.onFatal != nil {
		go s.svc.onFatal(s.id, reason, detail)
	}
}
