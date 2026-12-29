package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

var wsTestUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// newWSTestServer creates an httptest server that upgrades to WebSocket and calls handler.
func newWSTestServer(t *testing.T, handler func(*websocket.Conn)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsTestUpgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade error: %v", err)
			return
		}
		defer conn.Close()
		handler(conn)
	}))
}

func newWSTestClientImpl(t *testing.T, serverURL string) *WebSocketClientImpl {
	t.Helper()
	client, _ := newTestClient(t, serverURL)
	return &WebSocketClientImpl{client: client}
}

func TestWebSocketClient_ConnectAndClose(t *testing.T) {
	server := newWSTestServer(t, func(conn *websocket.Conn) {
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				return
			}
		}
	})
	defer server.Close()

	ws := newWSTestClientImpl(t, server.URL)

	ctx := context.Background()
	if err := ws.Connect(ctx); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	if err := ws.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

func TestWebSocketClient_ReadWriteMessage(t *testing.T) {
	server := newWSTestServer(t, func(conn *websocket.Conn) {
		for {
			mt, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			conn.WriteMessage(mt, msg)
		}
	})
	defer server.Close()

	ws := newWSTestClientImpl(t, server.URL)

	ctx := context.Background()
	if err := ws.Connect(ctx); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer ws.Close()

	testMsg := []byte("hello websocket")
	if err := ws.WriteMessage(testMsg); err != nil {
		t.Fatalf("WriteMessage failed: %v", err)
	}

	msg, err := ws.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage failed: %v", err)
	}
	if string(msg) != "hello websocket" {
		t.Errorf("expected 'hello websocket', got %q", string(msg))
	}
}

func TestWebSocketClient_ConnectFailsWithEmptyToken(t *testing.T) {
	client := &ClientImpl{
		baseURL:     "http://localhost:1",
		authService: &stubAuthService{token: ""},
	}
	client.initOnce.Do(func() {})

	ws := &WebSocketClientImpl{client: client}
	err := ws.Connect(context.Background())
	if err == nil {
		t.Fatal("expected error when token is empty")
	}
}

func TestWebSocketClient_ConnectTellsARefusedTokenFromAFailure(t *testing.T) {
	for status, refused := range map[int]bool{http.StatusUnauthorized: true, http.StatusServiceUnavailable: false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		err := newWSTestClientImpl(t, server.URL).Connect(t.Context())
		server.Close()
		if err == nil || errors.Is(err, ErrUnauthorized) != refused || strings.Contains(err.Error(), testAccessToken) {
			t.Errorf("status %d: err = %v, want unauthorized %t", status, err, refused)
		}
		if err != nil && !strings.Contains(err.Error(), fmt.Sprintf("status: %d", status)) {
			t.Errorf("status %d: the error does not name it: %v", status, err)
		}
	}
}

func TestWebSocketClient_KeepsWhatARefusalSays(t *testing.T) {
	refuse := func(status int, retry, body string) error {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if retry != "" {
				w.Header().Set("Retry-After", retry)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		defer server.Close()
		return newWSTestClientImpl(t, server.URL).Connect(t.Context())
	}
	for body, silent := range map[string]bool{
		"": true, `{"code":"FORBIDDEN","family":"FORBIDDEN","message":"forbidden"}`: true,
		"inactive installation\n": false, `{"code":"FORBIDDEN","message":"inactive installation"}`: false,
	} {
		if err := refuse(http.StatusForbidden, "", body); !errors.Is(err, ErrForbidden) || errors.Is(err, ErrNoReason) != silent {
			t.Errorf("403 with body %q: %v", body, err)
		}
	}
	for value, want := range map[string]time.Duration{"": 0, "7": 7 * time.Second, "-7": 0, "soon": 0} {
		var refused *APIError
		err := refuse(http.StatusTooManyRequests, value, `{"code":"TOO_MANY_REQUESTS","message":"full","retryAfter":9}`)
		if !errors.As(err, &refused) || refused.RetryAfter != want || !strings.Contains(err.Error(), "(status: 429): full") {
			t.Errorf("Retry-After %q: %v", value, err)
		}
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{"Tue, 29 Dec 2026 10:01:00 GMT": time.Minute, "Tue, 29 Dec 2026 09:00:00 GMT": 0} {
		if got := retryAfter(value, now); got != want {
			t.Errorf("Retry-After %q = %s, want %s", value, got, want)
		}
	}
}

func TestWebSocketClient_ReadMessageWhenNotConnected(t *testing.T) {
	ws := &WebSocketClientImpl{client: &ClientImpl{}}

	_, err := ws.ReadMessage()
	if err == nil {
		t.Fatal("expected error when reading from nil connection")
	}
}

func TestWebSocketClient_WriteMessageWhenNotConnected(t *testing.T) {
	ws := &WebSocketClientImpl{client: &ClientImpl{}}

	err := ws.WriteMessage([]byte("test"))
	if err == nil {
		t.Fatal("expected error when writing to nil connection")
	}
}

func TestWebSocketClient_CloseWhenNotConnected(t *testing.T) {
	ws := &WebSocketClientImpl{client: &ClientImpl{}}

	if err := ws.Close(); err != nil {
		t.Fatalf("Close on nil connection should not error, got: %v", err)
	}
}

func TestWebSocketClient_GracefulClose(t *testing.T) {
	closeReceived := make(chan struct{}, 1)

	server := newWSTestServer(t, func(conn *websocket.Conn) {
		conn.SetCloseHandler(func(code int, text string) error {
			select {
			case closeReceived <- struct{}{}:
			default:
			}
			return nil
		})
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				return
			}
		}
	})
	defer server.Close()

	ws := newWSTestClientImpl(t, server.URL)

	if err := ws.Connect(context.Background()); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	if err := ws.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	select {
	case <-closeReceived:
		// Good — close frame was sent
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for close frame")
	}
}

func TestMessageProtocolRequiresNegotiationAndText(t *testing.T) {
	const listener = "port1/principals/fixture/endpoints/01900000-0000-7000-8000-000000000002"
	for _, negotiated := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Portos-Listener") != listener || r.URL.RawQuery != "" || r.Header.Get("Authorization") == "" {
				t.Error("missing paired upgrade")
			}
			up := websocket.Upgrader{}
			if negotiated {
				up.Subprotocols = []string{MessagesProtocol}
			}
			conn, err := up.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = conn.Close() }()
			if negotiated {
				if err := conn.WriteMessage(websocket.BinaryMessage, []byte("{}")); err != nil {
					t.Error(err)
				}
			}
		}))
		defer server.Close()
		ws := newWSTestClientImpl(t, server.URL)
		err := ws.ConnectMessages(t.Context(), listener)
		if negotiated {
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ws.Close() }()
			_, err = ws.ReadMessage()
		}
		if !errors.Is(err, ErrMessageProtocol) {
			t.Fatalf("unexpected protocol outcome %v", err)
		}
	}
}
