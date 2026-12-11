package anam

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Signal message actions (Anam's SignalMessageAction).
const (
	actionOffer         = "offer"
	actionAnswer        = "answer"
	actionCandidate     = "icecandidate"
	actionHeartbeat     = "heartbeat"
	actionSessionReady  = "sessionready"
	actionEndSession    = "endsession"
	actionWarning       = "warning"
	actionAudioInput    = "agentaudioinput"
	actionAudioInputEnd = "agentaudioinputend"
)

// SessionDataChannelID is the pre-negotiated id of the "session" data channel the offer carries.
const SessionDataChannelID = 0

// SessionDataChannelLabel is that channel's label; interrupts go over it.
const SessionDataChannelLabel = "session"

// AudioSampleRate is the PCM rate Anam renders at; other rates are resampled by Anam.
const AudioSampleRate = 24000

const (
	defaultHeartbeat = 5 * time.Second
	writeTimeout     = 5 * time.Second
	// dialAttempts and dialBackoff retry a refused upgrade: the engine may answer 404 until it
	// has registered a session it just started, which Anam's SDK rides out by reconnecting.
	dialAttempts = 8
	dialBackoff  = 500 * time.Millisecond
)

type envelope struct {
	ActionType string          `json:"actionType"`
	SessionID  string          `json:"sessionId"`
	Payload    json.RawMessage `json:"payload"`
	ReasonCode string          `json:"reasonCode,omitempty"`
}

// Candidate is an RTCIceCandidateInit.
type Candidate struct {
	Candidate        string  `json:"candidate"`
	SDPMid           *string `json:"sdpMid,omitempty"`
	SDPMLineIndex    *uint16 `json:"sdpMLineIndex,omitempty"`
	UsernameFragment *string `json:"usernameFragment,omitempty"`
}

// Events is what the signalling socket reports. Callbacks run on the socket's read goroutine, in
// order; keep them short.
type Events struct {
	Answer       func(sdp string)
	Candidate    func(Candidate)
	SessionReady func()
	Warning      func(string)
	// Ended runs once, when the engine ends the session or the socket fails.
	Ended func(reason string)
}

// Signalling is one engine session's signalling socket.
type Signalling struct {
	engine Engine
	conn   *websocket.Conn
	events Events

	writeMu  sync.Mutex
	sequence int
	beat     int
	ended    sync.Once
	done     chan struct{}
}

// Dial opens the signalling socket and starts its heartbeat and reader.
func Dial(ctx context.Context, engine Engine, events Events) (*Signalling, error) {
	conn, err := dialWithRetry(ctx, engine.SignallingURL)
	if err != nil {
		return nil, err
	}
	s := &Signalling{engine: engine, conn: conn, events: events, done: make(chan struct{})}
	go s.read()
	go s.heartbeat()
	return s, nil
}

// Offer sends the peer's offer. The "session" data channel is pre-negotiated with id 0.
func (s *Signalling) Offer(sdp string) error {
	return s.send(actionOffer, map[string]any{
		"connectionDescription":          map[string]string{"type": "offer", "sdp": sdp},
		"userUid":                        s.engine.SessionID,
		"negotiatedSessionDataChannelId": SessionDataChannelID,
	})
}

// Candidate trickles one of the peer's candidates.
func (s *Signalling) Candidate(c Candidate) error {
	return s.send(actionCandidate, c)
}

// SendAudio sends one chunk of 24 kHz mono little-endian 16-bit PCM for the avatar to speak.
func (s *Signalling) SendAudio(pcm []byte) error {
	s.writeMu.Lock()
	sequence := s.sequence
	s.sequence++
	s.writeMu.Unlock()
	return s.send(actionAudioInput, map[string]any{
		"audioData":      base64.StdEncoding.EncodeToString(pcm),
		"encoding":       "pcm_s16le",
		"sampleRate":     AudioSampleRate,
		"channels":       1,
		"sequenceNumber": sequence,
	})
}

// EndAudio ends the current spoken sequence (after a reply's last chunk, or on barge-in).
func (s *Signalling) EndAudio() error {
	s.writeMu.Lock()
	s.sequence = 0
	s.writeMu.Unlock()
	return s.send(actionAudioInputEnd, map[string]any{})
}

// Done is closed when the session ended.
func (s *Signalling) Done() <-chan struct{} { return s.done }

// Close closes the socket, which ends the session.
func (s *Signalling) Close() {
	s.end("closed by the client")
	_ = s.conn.Close()
}

// InterruptMessage is the data-channel message that stops the avatar mid-sentence.
func InterruptMessage(sessionID string, now time.Time) []byte {
	data, _ := json.Marshal(map[string]string{
		"message_type": "interrupt",
		"session_id":   sessionID,
		"timestamp":    now.UTC().Format("2006-01-02T15:04:05.000Z"),
	})
	return data
}

func (s *Signalling) send(action string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	message, err := json.Marshal(envelope{ActionType: action, SessionID: s.engine.SessionID, Payload: data})
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err = s.conn.WriteMessage(websocket.TextMessage, message); err != nil {
		return fmt.Errorf("anam signalling %s: %w", action, err)
	}
	return nil
}

func (s *Signalling) heartbeat() {
	interval := defaultHeartbeat
	if s.engine.HeartbeatSeconds > 0 {
		interval = time.Duration(s.engine.HeartbeatSeconds) * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.beat++
			if err := s.send(actionHeartbeat, map[string]int{"seq": s.beat}); err != nil {
				s.end(err.Error())
				return
			}
		}
	}
}

func (s *Signalling) read() {
	for {
		_, data, err := s.conn.ReadMessage()
		if err != nil {
			s.end(fmt.Sprintf("signalling socket: %v", err))
			return
		}
		var message envelope
		if err = json.Unmarshal(data, &message); err != nil {
			continue
		}
		if err = s.dispatch(message); err != nil {
			s.end(err.Error())
			return
		}
	}
}

func (s *Signalling) dispatch(message envelope) error {
	switch message.ActionType {
	case actionAnswer:
		var answer struct {
			SDP string `json:"sdp"`
		}
		if err := json.Unmarshal(message.Payload, &answer); err != nil || answer.SDP == "" {
			return errors.New("anam signalling: an answer without SDP")
		}
		call(s.events.Answer, answer.SDP)
	case actionCandidate:
		var candidate Candidate
		if err := json.Unmarshal(message.Payload, &candidate); err == nil && candidate.Candidate != "" {
			call(s.events.Candidate, candidate)
		}
	case actionSessionReady:
		if s.events.SessionReady != nil {
			s.events.SessionReady()
		}
	case actionWarning:
		call(s.events.Warning, payloadText(message.Payload))
	case actionEndSession:
		reason := payloadText(message.Payload)
		if message.ReasonCode != "" {
			reason = message.ReasonCode + ": " + reason
		}
		return errors.New("anam ended the session: " + reason)
	}
	return nil
}

func (s *Signalling) end(reason string) {
	s.ended.Do(func() {
		close(s.done)
		call(s.events.Ended, reason)
	})
}

func call[T any](f func(T), v T) {
	if f != nil {
		f(v)
	}
}

// payloadText reads a payload that is a JSON string, or returns it raw.
func payloadText(raw json.RawMessage) string {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	return string(raw)
}

// dialWithRetry opens the socket, retrying refused upgrades with a growing backoff.
func dialWithRetry(ctx context.Context, target string) (*websocket.Conn, error) {
	var last error
	backoff := dialBackoff
	for attempt := 1; attempt <= dialAttempts; attempt++ {
		conn, resp, err := websocket.DefaultDialer.DialContext(ctx, target, nil)
		if err == nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			return conn, nil
		}
		last = fmt.Errorf("anam signalling %s: %w%s", redact(target), err, refusal(resp))
		if resp == nil || resp.StatusCode < 400 || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, last
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 2*time.Second)
	}
	return nil, last
}

// redact keeps only the scheme and host: the path carries routing tokens and the query the
// session id, which is all the socket asks for.
func redact(target string) string {
	parsed, err := url.Parse(target)
	if err != nil {
		return "the signalling socket"
	}
	return parsed.Scheme + "://" + parsed.Host
}

// refusal describes the HTTP answer to a refused upgrade, which says why Anam refused it.
func refusal(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Sprintf(" (%s: %s)", resp.Status, strings.TrimSpace(string(body)))
}
