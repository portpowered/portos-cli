package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	client "github.com/portpowered/portos-cli/internal/api_client"
	"github.com/portpowered/portos-cli/internal/commands/commandtest"
)

const message = `{"name":"speaker.set-mute.1.0","data":{"header":{"id":"one","namespace":"port1/systems/zero/capability-interfaces/speaker","name":"set-mute","version":"1.0"},"endpoint":{"id":"port1/principals/test/endpoints/speaker"},"body":{"mute":true}}}`

func TestRecordValidation(t *testing.T) {
	delivery := `{"timestamp":"2026-01-01T00:00:00.000Z","subscriptionId":"one",` + message[1:]
	if validateRecord([]byte(delivery), false) != nil || validateRecord([]byte(message), true) != nil {
		t.Fatal("valid record rejected")
	}
	newer := `{"region":"eu",` + message[1:]
	if validateRecord([]byte(newer), false) != nil || validateRecord([]byte(newer), true) == nil {
		t.Fatal("an unknown field is passed on when received and refused when sent")
	}
	if validateRecord([]byte(delivery), true) == nil {
		t.Fatal("sending server metadata")
	}
	motion := strings.NewReplacer("speaker.set-mute.1.0", "camera.motion_detected.1.0", "capability-interfaces/speaker", "capability-interfaces/motion-sensor", "set-mute", "motion-detected", `{"mute":true}`, `{"value":"DETECTED"}`).Replace(message)
	if validateRecord([]byte(motion), false) != nil || validateRecord([]byte(motion), true) == nil {
		t.Fatal("motion has a catalog name when received and is not a message to send")
	}
	for _, input := range []string{
		strings.Replace(motion, "camera.motion_detected.1.0", "camera.motion_detected.2.0", 1),
		strings.Replace(message, "speaker.set-mute.1.0", "camera.motion_detected.1.0", 1),
		message + message,
		strings.Replace(message, "set-mute", "other", 1),
		strings.Replace(message, `{"mute":true}`, "null", 1),
		strings.Replace(delivery, ".000Z", "Z", 1),
		strings.Replace(delivery, `"one"`, "false", 1),
		strings.Repeat(" ", client.MaxRecordSize) + message,
	} {
		if validateRecord([]byte(input), false) == nil {
			t.Error("accepted malformed record")
		}
	}
}

func TestPermanentSocketFailures(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 426, 408, 429, 500, 503} {
		err := fmt.Errorf("upgrade: %w", &client.APIError{StatusCode: code, Err: errors.New("refused")})
		if terminal(err) != (code < 500 && code != 408 && code != 429) {
			t.Errorf("wrong retry for %d", code)
		}
	}
	for _, err := range []error{client.NewSetupError("bad URL"), client.ErrMessageProtocol, &websocket.CloseError{Code: 1009}, websocket.ErrReadLimit} {
		if !terminal(err) {
			t.Errorf("would retry %v", err)
		}
	}
}

type failedWriter struct{ *mockWebSocketClient }

func (w failedWriter) WriteMessage(data []byte) error {
	_ = w.mockWebSocketClient.WriteMessage(data)
	return io.ErrClosedPipe
}

func TestFailedSendNeverReplayed(t *testing.T) {
	ws := failedWriter{&mockWebSocketClient{readBlock: make(chan struct{})}}
	defer close(ws.readBlock)
	cmd := NewServeCommand(&mockAPIClient{ws: ws}, &commandtest.LockedFormatter{}, &commandtest.SignedInAuth{}, commandtest.NewLogger())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := cmd.Serve(ctx, ServeParams{EndpointID: "paired", Input: strings.NewReader(message + "\n" + message + "\n"), Output: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "delivery unknown") || len(ws.writeMessages) != 1 || ws.connectCount != 1 {
		t.Fatalf("send was not terminal: %v", err)
	}
}

func TestListenerWithoutSendPermission(t *testing.T) {
	ws := &mockWebSocketClient{readBlock: make(chan struct{})}
	defer close(ws.readBlock)
	cmd := NewServeCommand(&mockAPIClient{ws: ws}, &commandtest.LockedFormatter{}, &commandtest.SignedInAuth{}, commandtest.NewLogger())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := cmd.Serve(ctx, ServeParams{EndpointID: "paired", ReadOnly: true, Input: strings.NewReader(message + "\n")})
	if err == nil || !strings.Contains(err.Error(), "--allow-send") || len(ws.writeMessages) != 0 || ws.connectCount != 1 {
		t.Fatalf("unauthorized send: %v", err)
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestBrokenOutputDoesNotReconnect(t *testing.T) {
	ws := &mockWebSocketClient{messages: [][]byte{[]byte(message)}}
	cmd := NewServeCommand(&mockAPIClient{ws: ws}, &commandtest.LockedFormatter{}, &commandtest.SignedInAuth{}, commandtest.NewLogger())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := cmd.Serve(ctx, ServeParams{EndpointID: "paired", Input: strings.NewReader(""), Output: brokenPipe{}})
	if err == nil || !strings.Contains(err.Error(), io.ErrClosedPipe.Error()) || ws.connectCount != 1 || !ws.closed {
		t.Fatalf("did not stop on closed pipe: %v, connections %d, closed %v", err, ws.connectCount, ws.closed)
	}
}
