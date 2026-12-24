package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	apiclient "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/auth"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
)

// mockWebSocketClient implements apiclient.WebSocketClient for testing
type mockWebSocketClient struct {
	mu            sync.Mutex
	connectErr    error
	connectCount  int
	messages      [][]byte
	readIdx       int
	readErr       error
	readBlock     chan struct{} // if non-nil, ReadMessage blocks until closed
	writeMessages [][]byte
	closed        bool
}

func (m *mockWebSocketClient) Connect(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connectCount++
	if m.connectErr != nil {
		return m.connectErr
	}
	m.closed = false
	return nil
}

func (m *mockWebSocketClient) ReadMessage() ([]byte, error) {
	if m.readBlock != nil {
		<-m.readBlock
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readErr != nil {
		return nil, m.readErr
	}
	if m.readIdx < len(m.messages) {
		msg := m.messages[m.readIdx]
		m.readIdx++
		return msg, nil
	}
	return nil, fmt.Errorf("connection closed")
}

func (m *mockWebSocketClient) WriteMessage(msg []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.writeMessages = append(m.writeMessages, msg)
	return nil
}

func (m *mockWebSocketClient) StartPingLoop(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (m *mockWebSocketClient) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

// mockAPIClient implements apiclient.Client for testing
type mockAPIClient struct {
	ws apiclient.WebSocketClient
}

func (m *mockAPIClient) Endpoints() apiclient.EndpointsClient { return nil }

func (m *mockAPIClient) Groups() apiclient.GroupsClient { return nil }

func (m *mockAPIClient) Messages() apiclient.MessagesClient { return nil }

func (m *mockAPIClient) Resources() apiclient.ResourcesClient { return nil }

func (m *mockAPIClient) Relay() apiclient.RelayClient { return nil }

func (m *mockAPIClient) Rules() apiclient.RulesClient { return nil }

func (m *mockAPIClient) RulesFor(string) apiclient.RulesClient { return nil }

func (m *mockAPIClient) PrincipalsFor(string) apiclient.PrincipalsClient { return nil }

func (m *mockAPIClient) WebSocket() apiclient.WebSocketClient { return m.ws }

func TestServeCommand_ContextCancellation(t *testing.T) {
	ws := &mockWebSocketClient{
		readBlock: make(chan struct{}),
	}
	api := &mockAPIClient{ws: ws}
	formatter := &commandtest.LockedFormatter{}

	cmd := NewServeCommand(api, formatter, &commandtest.SignedInAuth{}, commandtest.NewLogger())

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- cmd.Serve(ctx, ServeParams{})
	}()

	// Give time for connection to establish
	time.Sleep(50 * time.Millisecond)
	cancel()
	close(ws.readBlock)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil error on context cancellation, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for serve to stop")
	}
}

// `port serve` runs under systemd: without a login the server takes it must fail, not retry in silence for ever.
func TestServeCommand_NoLoginIsAnError(t *testing.T) {
	for _, want := range []error{auth.ErrNoCredentials, auth.ErrTokenExpired, auth.ErrTokenInvalid, apiclient.ErrUnauthorized} {
		ws := &mockWebSocketClient{connectErr: fmt.Errorf("failed to get access token: %w", want)}
		cmd := NewServeCommand(&mockAPIClient{ws: ws}, &commandtest.LockedFormatter{}, &commandtest.SignedInAuth{}, commandtest.NewLogger())
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		err := cmd.Serve(ctx, ServeParams{})
		cancel()
		if !errors.Is(err, want) || ws.connectCount != 1 {
			t.Fatalf("Serve = %v after %d attempts, want %v after 1", err, ws.connectCount, want)
		}
	}
}

func TestServeCommand_MessageReceived(t *testing.T) {
	ws := &mockWebSocketClient{
		messages: [][]byte{[]byte(`{"type":"event","data":"test"}`)},
	}
	api := &mockAPIClient{ws: ws}
	formatter := &commandtest.LockedFormatter{}

	cmd := NewServeCommand(api, formatter, &commandtest.SignedInAuth{}, commandtest.NewLogger())

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- cmd.Serve(ctx, ServeParams{})
	}()

	// Wait for message to be processed and reconnect to happen
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}

	formatter.Mu.Lock()
	defer formatter.Mu.Unlock()

	// Check that the message was printed
	found := false
	for _, o := range formatter.Outputs {
		if s, ok := o.(string); ok && s == "{\"type\":\"event\",\"data\":\"test\"}\n" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected message to be printed, got outputs: %v", formatter.Outputs)
	}
}

func TestServeCommand_JSONOutput(t *testing.T) {
	ws := &mockWebSocketClient{
		messages: [][]byte{[]byte(`{"type":"event"}`)},
	}
	api := &mockAPIClient{ws: ws}
	formatter := &commandtest.LockedFormatter{JSON: true}

	cmd := NewServeCommand(api, formatter, &commandtest.SignedInAuth{}, commandtest.NewLogger())

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- cmd.Serve(ctx, ServeParams{})
	}()

	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}

	formatter.Mu.Lock()
	defer formatter.Mu.Unlock()

	// Find a ServeEvent in the outputs
	found := false
	for _, o := range formatter.Outputs {
		if evt, ok := o.(ServeEvent); ok {
			var msg map[string]interface{}
			if err := json.Unmarshal(evt.Message, &msg); err == nil {
				if msg["type"] == "event" {
					found = true
					break
				}
			}
		}
	}
	if !found {
		t.Errorf("expected ServeEvent with JSON message, got outputs: %v", formatter.Outputs)
	}
}

func TestServeCommand_ReconnectsOnDisconnect(t *testing.T) {
	ws := &mockWebSocketClient{
		// Return error immediately to trigger reconnect
		readErr: fmt.Errorf("connection reset"),
	}
	api := &mockAPIClient{ws: ws}
	formatter := &commandtest.LockedFormatter{}

	cmd := NewServeCommand(api, formatter, &commandtest.SignedInAuth{}, commandtest.NewLogger())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- cmd.Serve(ctx, ServeParams{})
	}()

	// Wait for at least 2 connect attempts (initial + 1 reconnect)
	time.Sleep(1500 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}

	ws.mu.Lock()
	count := ws.connectCount
	ws.mu.Unlock()

	if count < 2 {
		t.Errorf("expected at least 2 connect attempts (reconnection), got %d", count)
	}
}

func TestServeCommand_ConnectFailureTriggersReconnect(t *testing.T) {
	ws := &mockWebSocketClient{
		connectErr: fmt.Errorf("connection refused"),
	}
	api := &mockAPIClient{ws: ws}
	formatter := &commandtest.LockedFormatter{}

	cmd := NewServeCommand(api, formatter, &commandtest.SignedInAuth{}, commandtest.NewLogger())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- cmd.Serve(ctx, ServeParams{})
	}()

	time.Sleep(1500 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}

	ws.mu.Lock()
	count := ws.connectCount
	ws.mu.Unlock()

	if count < 2 {
		t.Errorf("expected at least 2 connect attempts on connection failure, got %d", count)
	}
}

func TestServeEvent_JSON(t *testing.T) {
	event := ServeEvent{
		Timestamp: "2026-03-21T12:00:00Z",
		Message:   json.RawMessage(`{"type":"test"}`),
	}

	data, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("failed to marshal ServeEvent: %v", err)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if result["timestamp"] != "2026-03-21T12:00:00Z" {
		t.Errorf("expected timestamp '2026-03-21T12:00:00Z', got %q", result["timestamp"])
	}

	msg, ok := result["message"].(map[string]interface{})
	if !ok {
		t.Fatal("expected message to be an object")
	}
	if msg["type"] != "test" {
		t.Errorf("expected message.type 'test', got %q", msg["type"])
	}
}

func TestServeCommand_SaysWhyItReconnects(t *testing.T) {
	ws := &mockWebSocketClient{connectErr: errors.New("websocket connection failed (status: 503)")}
	formatter := &commandtest.LockedFormatter{}
	cmd := NewServeCommand(&mockAPIClient{ws: ws}, formatter, &commandtest.SignedInAuth{}, commandtest.NewLogger())

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := cmd.Serve(ctx, ServeParams{}); err != nil {
		t.Fatalf("Serve = %v, want nil when stopped while retrying", err)
	}

	formatter.Mu.Lock()
	defer formatter.Mu.Unlock()
	if out := fmt.Sprint(formatter.Outputs...); !strings.Contains(out, "status: 503") {
		t.Errorf("the reconnect notice does not say why: %q", out)
	}
}
