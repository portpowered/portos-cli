package anam

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeEngine is a signalling socket that refuses the first upgrades (as an engine that has not
// registered the session yet) and then records what the client sends.
type fakeEngine struct {
	refusals atomic.Int32
	received chan envelope
	conn     chan *websocket.Conn
}

func newFakeEngine(t *testing.T, refusals int32) (*fakeEngine, Engine) {
	t.Helper()
	f := &fakeEngine{received: make(chan envelope, 16), conn: make(chan *websocket.Conn, 1)}
	f.refusals.Store(refusals)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.refusals.Add(-1) >= 0 {
			http.NotFound(w, r)
			return
		}
		assert.Equal(t, "s1", r.URL.Query().Get("session_id"))
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		f.conn <- conn
		for {
			var message envelope
			if err := conn.ReadJSON(&message); err != nil {
				return
			}
			f.received <- message
		}
	}))
	t.Cleanup(server.Close)
	host := strings.TrimPrefix(server.URL, "http://")
	return f, Engine{SessionID: "s1", SignallingURL: signallingURL("http", host, "/ws", "s1")}
}

func (f *fakeEngine) next(t *testing.T) (envelope, map[string]any) {
	t.Helper()
	select {
	case message := <-f.received:
		var payload map[string]any
		_ = json.Unmarshal(message.Payload, &payload)
		return message, payload
	case <-time.After(5 * time.Second):
		t.Fatal("the client sent nothing")
		return envelope{}, nil
	}
}

func TestSignallingSendsOfferAudioAndEnd(t *testing.T) {
	engine, config := newFakeEngine(t, 2)
	s, err := Dial(context.Background(), config, Events{})
	require.NoError(t, err, "a refused upgrade is retried")
	defer s.Close()

	require.NoError(t, s.Offer("v=0"))
	message, payload := engine.next(t)
	assert.Equal(t, actionOffer, message.ActionType)
	assert.Equal(t, "s1", message.SessionID)
	assert.Equal(t, map[string]any{"type": "offer", "sdp": "v=0"}, payload["connectionDescription"])
	assert.InDelta(t, 0, payload["negotiatedSessionDataChannelId"], 0)

	for i := range 2 {
		require.NoError(t, s.SendAudio([]byte{1, 2}))
		message, payload = engine.next(t)
		assert.Equal(t, actionAudioInput, message.ActionType)
		assert.InDelta(t, i, payload["sequenceNumber"], 0)
		assert.Equal(t, base64.StdEncoding.EncodeToString([]byte{1, 2}), payload["audioData"])
		assert.InDelta(t, AudioSampleRate, payload["sampleRate"], 0)
	}
	require.NoError(t, s.EndAudio())
	message, _ = engine.next(t)
	assert.Equal(t, actionAudioInputEnd, message.ActionType)
	require.NoError(t, s.SendAudio([]byte{3}))
	_, payload = engine.next(t)
	assert.InDelta(t, 0, payload["sequenceNumber"], 0, "a new sequence starts at 0")
}

func TestSignallingReportsWhatTheEngineSends(t *testing.T) {
	engine, config := newFakeEngine(t, 0)
	answers := make(chan string, 1)
	candidates := make(chan Candidate, 1)
	ready := make(chan struct{}, 1)
	ended := make(chan string, 1)
	s, err := Dial(context.Background(), config, Events{
		Answer:       func(sdp string) { answers <- sdp },
		Candidate:    func(c Candidate) { candidates <- c },
		SessionReady: func() { ready <- struct{}{} },
		Ended:        func(reason string) { ended <- reason },
	})
	require.NoError(t, err)
	defer s.Close()
	conn := <-engine.conn
	send := func(action string, payload any, reason string) {
		data, _ := json.Marshal(payload)
		require.NoError(t, conn.WriteJSON(envelope{ActionType: action, SessionID: "s1", Payload: data, ReasonCode: reason}))
	}

	send(actionAnswer, map[string]string{"type": "answer", "sdp": "v=0 answer"}, "")
	assert.Equal(t, "v=0 answer", <-answers)
	send(actionCandidate, map[string]any{"candidate": "candidate:1", "sdpMid": "0", "sdpMLineIndex": 0}, "")
	candidate := <-candidates
	assert.Equal(t, "candidate:1", candidate.Candidate)
	require.NotNil(t, candidate.SDPMid)
	assert.Equal(t, "0", *candidate.SDPMid)
	send(actionSessionReady, "ready", "")
	<-ready
	send(actionEndSession, "max session length", "TIMEOUT")
	assert.Equal(t, "anam ended the session: TIMEOUT: max session length", <-ended)
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("Done is not closed after the engine ended the session")
	}
}

func TestDialGivesUpOnAnUnauthorizedUpgrade(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer server.Close()
	engine := Engine{SessionID: "s1", SignallingURL: signallingURL("http", strings.TrimPrefix(server.URL, "http://"), "/ws", "secret")}
	_, err := Dial(context.Background(), engine, Events{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")
	assert.NotContains(t, err.Error(), "secret", "the session id stays out of errors")
}

func TestInterruptMessage(t *testing.T) {
	data := InterruptMessage("s1", time.Date(2026, 12, 7, 1, 2, 3, 4e6, time.UTC))
	assert.JSONEq(t, `{"message_type":"interrupt","session_id":"s1","timestamp":"2026-12-07T01:02:03.004Z"}`, string(data))
}
