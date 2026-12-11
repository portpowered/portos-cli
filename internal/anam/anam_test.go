package anam

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionTokenAndEngine(t *testing.T) {
	var tokenBody, engineBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/session-token":
			assert.Equal(t, "Bearer key", r.Header.Get("Authorization"))
			require.NoError(t, json.NewDecoder(r.Body).Decode(&tokenBody))
			_, _ = w.Write([]byte(`{"sessionToken":"token"}`))
		case "/v1/engine/session":
			assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
			require.NoError(t, json.NewDecoder(r.Body).Decode(&engineBody))
			_, _ = w.Write([]byte(`{"sessionId":"s 1","engineHost":"engine.example/","engineProtocol":"https","signallingEndpoint":"/ws",
				"clientConfig":{"heartbeatIntervalSeconds":7,"iceTransportPolicy":"relay",
				"iceServers":[{"urls":"turn:a"},{"urls":["stun:b","stun:c"],"username":"u","credential":"p"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := Client{APIKey: "key", BaseURL: server.URL}

	token, err := client.SessionToken(context.Background(), Persona{AvatarID: "avatar", MaxSessionLength: 90})
	require.NoError(t, err)
	assert.Equal(t, "token", token)
	persona := tokenBody["personaConfig"].(map[string]any)
	assert.Equal(t, "avatar", persona["avatarId"])
	assert.Equal(t, DefaultAvatarModel, persona["avatarModel"])
	assert.Equal(t, true, persona["enableAudioPassthrough"])
	assert.InDelta(t, 90, persona["maxSessionLengthSeconds"], 0)

	engine, err := client.StartEngine(context.Background(), token)
	require.NoError(t, err)
	assert.Equal(t, "s 1", engine.SessionID)
	assert.Equal(t, "wss://engine.example/ws?session_id=s+1", engine.SignallingURL)
	assert.Equal(t, 7, engine.HeartbeatSeconds)
	assert.Equal(t, "relay", engine.ICETransportPolicy)
	require.Len(t, engine.ICEServers, 2)
	assert.Equal(t, Strings{"turn:a"}, engine.ICEServers[0].URLs)
	assert.Equal(t, Strings{"stun:b", "stun:c"}, engine.ICEServers[1].URLs)
	assert.Equal(t, "p", engine.ICEServers[1].Credential)
	assert.NotContains(t, engineBody["clientMetadata"], "capabilities", "the offer goes over the socket, not SDP over HTTP")
}

func TestErrorsKeepTheAnswerShort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"Concurrent session limit reached"}` + strings.Repeat(" ", 4096)))
	}))
	defer server.Close()
	_, err := (&Client{APIKey: "key", BaseURL: server.URL}).StartEngine(context.Background(), "token")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "429")
	assert.Contains(t, err.Error(), "Concurrent session limit reached")
	assert.Less(t, len(err.Error()), 700)
}

func TestSessionTokenNeedsAnAvatar(t *testing.T) {
	_, err := (&Client{APIKey: "key"}).SessionToken(context.Background(), Persona{})
	require.Error(t, err)
}

func TestSignallingURL(t *testing.T) {
	assert.Equal(t, "ws://localhost:8080/ws?session_id=x", signallingURL("http", "localhost:8080", "", "x"))
	assert.Equal(t, "wss://h/signal?session_id=x", signallingURL("https", "h", "/signal", "x"))
	assert.Equal(t, "wss://connect.example/t/k/engines/e/ws?session_id=x",
		signallingURL("https", "connect.example/t/k/engines/e", "/t/k/engines/e/ws", "x"), "the endpoint replaces the host's path")
	assert.Equal(t, "wss://h", redact("wss://h/t/token/ws?session_id=secret"))
}
