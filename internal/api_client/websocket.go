package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/endpointid"
	"go.uber.org/zap"
)

const (
	// writeWait is the time allowed to write a message to the peer.
	writeWait = 10 * time.Second
	// pongWait is the time allowed to read the next pong message from the peer.
	pongWait = 60 * time.Second
	// pingPeriod is how often to send pings. Must be less than pongWait.
	pingPeriod = (pongWait * 9) / 10
	// maxMessageSize is the maximum message size allowed from the peer (8 MB).
	maxMessageSize = 8000000
	// MaxRecordSize mirrors the port.messages.v1 server limit.
	MaxRecordSize = 256 << 10
)

// WebSocketClientImpl provides a WebSocket connection to the Port OS backend.
type WebSocketClientImpl struct {
	client *ClientImpl

	mu      sync.Mutex
	writeMu sync.Mutex
	conn    *websocket.Conn
}

const MessagesProtocol = "port.messages.v1"

var ErrMessageProtocol = errors.New("server did not negotiate " + MessagesProtocol)

// ConnectMessages authenticates the upgrade without putting credentials in the URL.
func (ws *WebSocketClientImpl) ConnectMessages(ctx context.Context, listenerID string) error {
	if !endpointid.FullListener(listenerID) {
		return NewSetupError("a full listener endpoint ID is required")
	}
	return ws.dial(ctx, listenerID)
}

// Connect establishes a WebSocket connection to the backend's /websockets endpoint.
// The auth token is passed as a query parameter as required by the backend.
func (ws *WebSocketClientImpl) Connect(ctx context.Context) error {
	return ws.dial(ctx, "")
}

func (ws *WebSocketClientImpl) dial(ctx context.Context, listenerID string) error {
	messages := listenerID != ""
	if err := ws.client.ensureInited(); err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	if messages && !config.SecureListenerURL(ws.client.baseURL) {
		return NewSetupError("listener connections require HTTPS")
	}
	token, err := ws.client.authService.GetAccessToken(ctx)
	if err != nil {
		return fmt.Errorf("failed to get access token: %w", err)
	}
	if token == "" {
		return &SetupError{Message: "no access token — authenticate with \"port auth login\", \"port auth set-token <token>\", or PORTOS_ACCESS_TOKEN", Err: auth.ErrNoCredentials}
	}

	// Convert http(s) URL to ws(s) URL
	wsURL := "ws" + strings.TrimPrefix(ws.client.baseURL, "http") + "/websockets"

	ws.client.logger.Logger().Debug("WebSocket connecting", zap.String("url", ws.client.baseURL+"/websockets"))

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		Proxy:            http.ProxyFromEnvironment,
	}

	headers := http.Header{}
	if messages {
		headers.Set("Authorization", "Bearer "+token)
		headers.Set("X-Portos-Listener", listenerID)
		dialer.Subprotocols = []string{MessagesProtocol}
	} else {
		wsURL += "?token=" + url.QueryEscape(token)
	}
	conn, resp, err := dialer.DialContext(ctx, wsURL, headers)
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if err != nil {
		if resp == nil {
			return fmt.Errorf("websocket connection failed: %w", err)
		}
		return refusedHandshake(resp, err)
	}

	if messages && conn.Subprotocol() != MessagesProtocol {
		_ = conn.Close()
		return ErrMessageProtocol
	}
	ws.mu.Lock()
	ws.conn = conn
	ws.mu.Unlock()

	// Configure the connection
	if messages {
		conn.SetReadLimit(MaxRecordSize)
	} else {
		conn.SetReadLimit(maxMessageSize)
	}
	conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	ws.client.logger.Logger().Debug("WebSocket connection established")
	return nil
}

// refusedHandshake keeps what the server says about a refusal. The handshake error alone says only "bad handshake".
func refusedHandshake(resp *http.Response, err error) error {
	body, _ := io.ReadAll(resp.Body)
	var said APIError
	if json.Unmarshal(body, &said) == nil && said.Message != nil && *said.Message != "" {
		err = errors.New(*said.Message)
	}
	refusal := &APIError{StatusCode: resp.StatusCode, Message: said.Message, RetryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		refusal.Err = errors.New("the server refused the access token (status: 401)")
	case resp.StatusCode == http.StatusForbidden && (len(bytes.TrimSpace(body)) == 0 || err.Error() == ErrForbidden.Error()):
		refusal.Err = ErrNoReason
	default:
		refusal.Err = fmt.Errorf("websocket connection failed (status: %d): %w", resp.StatusCode, err)
	}
	return refusal
}

// retryAfter reads both forms of the header, whole seconds and an HTTP date. Anything else counts as absent.
func retryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 31); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, at.Sub(now))
	}
	return 0
}

// ReadMessage reads the next message from the WebSocket connection.
// It blocks until a message is received, an error occurs, or the connection is closed.
func (ws *WebSocketClientImpl) ReadMessage() ([]byte, error) {
	ws.mu.Lock()
	conn := ws.conn
	ws.mu.Unlock()

	if conn == nil {
		return nil, fmt.Errorf("websocket not connected")
	}

	kind, message, err := conn.ReadMessage()
	if err == nil && conn.Subprotocol() == MessagesProtocol && kind != websocket.TextMessage {
		return nil, fmt.Errorf("%w: expected a text message", ErrMessageProtocol)
	}
	if err != nil {
		return nil, err
	}
	return message, nil
}

// WriteMessage sends a text message over the WebSocket connection.
func (ws *WebSocketClientImpl) WriteMessage(message []byte) error {
	ws.mu.Lock()
	conn := ws.conn
	ws.mu.Unlock()

	if conn == nil {
		return fmt.Errorf("websocket not connected")
	}

	ws.writeMu.Lock()
	defer ws.writeMu.Unlock()
	conn.SetWriteDeadline(time.Now().Add(writeWait))
	return conn.WriteMessage(websocket.TextMessage, message)
}

// StartPingLoop sends periodic ping frames to keep the connection alive.
// It blocks until the context is cancelled or a ping write fails.
// Should be called in a separate goroutine.
func (ws *WebSocketClientImpl) StartPingLoop(ctx context.Context) error {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			ws.mu.Lock()
			conn := ws.conn
			ws.mu.Unlock()

			if conn == nil {
				return fmt.Errorf("websocket not connected")
			}

			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				return fmt.Errorf("ping failed: %w", err)
			}
		}
	}
}

// Close performs a graceful WebSocket close handshake.
func (ws *WebSocketClientImpl) Close() error {
	ws.mu.Lock()
	conn := ws.conn
	ws.conn = nil
	ws.mu.Unlock()

	if conn == nil {
		return nil
	}

	// Send close frame and wait briefly for acknowledgment
	err := conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		time.Now().Add(writeWait),
	)
	if err != nil {
		_ = conn.Close()
		return err
	}
	return conn.Close()
}
