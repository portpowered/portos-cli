package serve

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	client "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// attempt is what one connection does: refuse the handshake, or deliver messages and then end.
type attempt struct {
	refuse   error
	messages []string
	end      error
}

type scriptedSocket struct {
	client.WebSocketClient
	attempts []attempt
	current  attempt
	dials    int
	onDial   func(int)
}

func (s *scriptedSocket) Connect(ctx context.Context) error { return s.ConnectMessages(ctx, "") }

func (s *scriptedSocket) ConnectMessages(context.Context, string) error {
	s.current = s.attempts[min(s.dials, len(s.attempts)-1)]
	s.dials++
	if s.onDial != nil {
		s.onDial(s.dials)
	}
	return s.current.refuse
}

func (s *scriptedSocket) ReadMessage() ([]byte, error) {
	if len(s.current.messages) == 0 {
		return nil, s.current.end
	}
	next := s.current.messages[0]
	s.current.messages = s.current.messages[1:]
	return []byte(next), nil
}

func (*scriptedSocket) WriteMessage([]byte) error { return nil }

func (*scriptedSocket) StartPingLoop(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (*scriptedSocket) Close() error { return nil }

type renewingAuth struct {
	commandtest.SignedInAuth
	renewals int
	err      error
}

func (a *renewingAuth) RefreshToken(context.Context) error {
	a.renewals++
	return a.err
}

func status(code int) error {
	return &client.APIError{StatusCode: code, Err: errors.New("websocket connection failed: " + http.StatusText(code))}
}

func listenTo(t *testing.T, login auth.Service, input string, attempts ...attempt) (stdout, notices string, dials int, err error) {
	t.Helper()
	ws := &scriptedSocket{attempts: attempts}
	cmd := NewServeCommand(&mockAPIClient{ws: ws}, &commandtest.LockedFormatter{}, login, commandtest.NewLogger())
	cmd.firstRetry = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out, log bytes.Buffer
	err = cmd.Serve(ctx, ServeParams{EndpointID: "paired", Input: strings.NewReader(input), Output: &out, Notices: &log, PairCommand: "port --config-dir X auth login --device --events"})
	if ctx.Err() != nil {
		t.Fatalf("still listening after %d attempts: %s", ws.dials, log.String())
	}
	return out.String(), log.String(), ws.dials, err
}

var policyClose = &websocket.CloseError{Code: websocket.ClosePolicyViolation, Text: "message not authorized"}

// The server closes a paired session when its access token runs out, about once an hour, with the same code
// it uses for a revoked pairing. Restarts and lost networks end it in other ways. None of them stops serve.
func TestListenerSurvivesEverythingButARefusal(t *testing.T) {
	login := &renewingAuth{}
	out, notices, dials, err := listenTo(t, login, "",
		attempt{refuse: errors.New("dial tcp: lookup api.example.test: no such host")},
		attempt{messages: []string{message}, end: policyClose},
		attempt{refuse: status(502)}, attempt{refuse: status(503)}, attempt{refuse: status(503)},
		attempt{refuse: errors.New("connection refused")}, attempt{refuse: status(429)},
		attempt{messages: []string{`{"not":"a message"}`, message}, end: &websocket.CloseError{Code: websocket.CloseAbnormalClosure}},
		attempt{refuse: context.DeadlineExceeded},
		attempt{end: &websocket.CloseError{Code: websocket.CloseGoingAway}},
		attempt{refuse: status(403)})
	if dials != 11 || exitcode.Code(err) != exitcode.ExitAuth || login.renewals != 0 {
		t.Fatalf("stopped after %d attempts and %d renewals: %v", dials, login.renewals, err)
	}
	if out != message+"\n"+message+"\n" {
		t.Errorf("standard output must carry messages only: %q", out)
	}
	for _, want := range []string{"Connected. Waiting", "Not connected: the server ended the session", "Bad Gateway", "Skipped a message", "read the current state"} {
		if !strings.Contains(notices, want) {
			t.Errorf("notices do not contain %q:\n%s", want, notices)
		}
	}
	if strings.Count(notices, "Service Unavailable") != 1 {
		t.Errorf("an unchanged reason is reported once:\n%s", notices)
	}
}

func TestListenerWaitsWhenTheServerIsFull(t *testing.T) {
	said := "too many listeners are connected; try again later"
	full := attempt{refuse: &client.APIError{StatusCode: http.StatusTooManyRequests, Message: &said, RetryAfter: 10 * time.Millisecond, Err: errors.New("bad handshake")}}
	started := time.Now()
	out, notices, dials, err := listenTo(t, &renewingAuth{}, "", full, full, full, attempt{messages: []string{message}, end: errors.New("reset")}, attempt{refuse: status(403)})
	if dials != 5 || err == nil || out != message+"\n" || time.Since(started) < 30*time.Millisecond {
		t.Fatalf("%d attempts in %s: %v", dials, time.Since(started), err)
	}
	if strings.Count(notices, "Not connected: "+said+" (status: 429). Waiting as the server asks") != 1 || strings.Contains(notices, "bad handshake") {
		t.Errorf("a full server is reported in one clear line:\n%s", notices)
	}
}

// Pairing again cannot switch live events on at the server, so the message and the exit code must not ask for it.
func TestListenerTellsNoLiveEventsFromALostPairing(t *testing.T) {
	silent := &client.APIError{StatusCode: http.StatusForbidden, Err: client.ErrNoReason}
	_, _, dials, err := listenTo(t, &renewingAuth{}, "", attempt{refuse: silent})
	if dials != 1 || exitcode.Code(err) != exitcode.ExitFailure || !strings.Contains(err.Error(), "live events are not switched on") || strings.Contains(err.Error(), "auth login") {
		t.Errorf("no reason given: %v", err)
	}
	said := "inactive installation"
	_, _, _, err = listenTo(t, &renewingAuth{}, "", attempt{refuse: &client.APIError{StatusCode: http.StatusForbidden, Message: &said, Err: errors.New(said)}})
	if exitcode.Code(err) != exitcode.ExitAuth || !strings.Contains(err.Error(), said) || !strings.Contains(err.Error(), "auth login --device --events") {
		t.Errorf("a refused pairing: %v", err)
	}
}

func TestListenerRenewsARefusedTokenOnce(t *testing.T) {
	login := &renewingAuth{}
	_, _, dials, err := listenTo(t, login, "",
		attempt{refuse: status(401)}, attempt{end: errors.New("reset")},
		attempt{refuse: status(401)}, attempt{refuse: status(401)})
	if login.renewals != 2 || dials != 4 || exitcode.Code(err) != exitcode.ExitAuth {
		t.Fatalf("%d renewals in %d attempts: %v", login.renewals, dials, err)
	}
}

func TestListenerStopsWhenThePairingIsRevoked(t *testing.T) {
	for _, cause := range []error{auth.ErrTokenExpired, auth.ErrTokenInvalid} {
		login := &renewingAuth{err: cause}
		_, _, dials, err := listenTo(t, login, "", attempt{end: policyClose}, attempt{refuse: status(401)})
		if dials != 2 || exitcode.Code(err) != exitcode.ExitAuth || !strings.Contains(err.Error(), "port --config-dir X auth login --device --events") {
			t.Fatalf("%d attempts: %v", dials, err)
		}
	}
	// An unreachable token endpoint says nothing about the pairing.
	login := &renewingAuth{err: errors.New("no route to host")}
	if _, _, dials, err := listenTo(t, login, "", attempt{refuse: status(401)}, attempt{refuse: status(401)}, attempt{refuse: status(403)}); dials != 3 || login.renewals != 2 || err == nil {
		t.Fatalf("%d attempts, %d renewals: %v", dials, login.renewals, err)
	}
}

func TestPolicyCloseAfterASendRefusesTheMessage(t *testing.T) {
	recent, old := time.Now(), time.Now().Add(-2*refusalWindow)
	if err := closedByServer(policyClose, recent); !terminal(err) || !strings.Contains(err.Error(), "refused a message") {
		t.Errorf("after a send: %v", err)
	}
	for _, sent := range []time.Time{{}, old} {
		if err := closedByServer(policyClose, sent); terminal(err) || pairingRefused(err, "") != nil {
			t.Errorf("a routine close must be retried: %v", err)
		}
	}
}

// Without the notice, an unpaired login waits for switch changes that never come.
func TestUnpairedServeSaysThatItGetsNoDeviceChanges(t *testing.T) {
	var out, log bytes.Buffer
	cmd := NewServeCommand(&mockAPIClient{ws: &mockWebSocketClient{connectErr: auth.ErrNoCredentials}}, &commandtest.LockedFormatter{}, &commandtest.SignedInAuth{}, commandtest.NewLogger())
	if err := cmd.Serve(t.Context(), ServeParams{Output: &out, Notices: &log, PairCommand: "port pair-me"}); !errors.Is(err, auth.ErrNoCredentials) {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "not paired for events") || !strings.Contains(log.String(), "port pair-me") || out.Len() != 0 {
		t.Errorf("stdout %q, notices %q", out.String(), log.String())
	}
}

func TestBlankInputLinesAreIgnored(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	ws := &mockWebSocketClient{readBlock: block}
	cmd := NewServeCommand(&mockAPIClient{ws: ws}, &commandtest.LockedFormatter{}, &commandtest.SignedInAuth{}, commandtest.NewLogger())
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := cmd.Serve(ctx, ServeParams{EndpointID: "paired", ReadOnly: true, Input: strings.NewReader("\n  \n")}); err != nil {
		t.Fatal(err)
	}
}

func TestReconnectNoticeCountsTimeAsleep(t *testing.T) {
	now := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
	var log bytes.Buffer
	s := &connectionStatus{out: &log, now: func() time.Time { return now }}
	s.connected()
	s.lost(errors.New("reset"))
	now = now.Add(8 * time.Hour)
	s.connected()
	if !strings.Contains(log.String(), "2026-12-29T09:00:00Z Reconnected after 8h0m0s.") {
		t.Errorf("notices: %s", log.String())
	}
}
