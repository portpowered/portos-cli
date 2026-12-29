package serve

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"github.com/portpowered/portos-cli/internal/api"
	client "github.com/portpowered/portos-cli/internal/api_client"
)

type inputLine struct {
	data []byte
	err  error
}

type streamError struct{ error }

func terminal(err error) bool {
	var setup *client.SetupError
	var apiErr *client.APIError
	if errors.As(err, &setup) || errors.Is(err, websocket.ErrReadLimit) {
		return true
	}
	if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
		return apiErr.StatusCode != http.StatusTooManyRequests && apiErr.StatusCode != http.StatusRequestTimeout
	}
	var local streamError
	return errors.As(err, &local) || errors.Is(err, client.ErrMessageProtocol) || errors.Is(err, client.ErrForbidden) || websocket.IsCloseError(err, websocket.ClosePolicyViolation, websocket.CloseUnsupportedData, websocket.CloseProtocolError, websocket.CloseMessageTooBig, websocket.CloseInvalidFramePayloadData)
}

// One scanner owns stdin across reconnects. No lines are replayed after a write.
func scanLines(ctx context.Context, reader io.Reader) <-chan inputLine {
	lines := make(chan inputLine)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 4096), client.MaxRecordSize+2)
		for scanner.Scan() {
			line := bytes.Clone(scanner.Bytes())
			select {
			case lines <- inputLine{data: line}:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case lines <- inputLine{err: err}:
			case <-ctx.Done():
			}
		}
	}()
	return lines
}

// motionRecord is the one received name that the event catalog does not build from the header.
const motionRecord = "camera.motion_detected."

// Validate the envelope before forwarding the original bytes. The server
// validates each capability body against its catalog and the caller's grant.
func validateRecord(raw []byte, sending bool) error {
	var record struct {
		Name           string          `json:"name"`
		Timestamp      json.RawMessage `json:"timestamp"`
		SubscriptionID json.RawMessage `json:"subscriptionId"`
		Data           struct {
			Header struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
				Version   string `json:"version"`
			} `json:"header"`
			Endpoint struct {
				ID string `json:"id"`
			} `json:"endpoint"`
			Body json.RawMessage `json:"body"`
		} `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if sending {
		dec.DisallowUnknownFields() // a typo; a received field this version does not know is passed on
	}
	if len(raw) > client.MaxRecordSize || !utf8.Valid(raw) || !json.Valid(raw) || dec.Decode(&record) != nil {
		return errors.New("expected one JSON message with a valid envelope of at most 256 KiB")
	}
	h := record.Data.Header
	prefix, ok := strings.CutPrefix(h.Namespace, "port1/systems/zero/capability-interfaces/")
	if !ok || prefix == "" || strings.TrimSpace(h.ID) == "" || h.Name == "" || h.Version == "" || strings.TrimSpace(record.Data.Endpoint.ID) == "" || len(record.Data.Body) == 0 || record.Data.Body[0] != '{' {
		return errors.New("message requires name, data.header, data.endpoint.id and data.body")
	}
	name := prefix + "." + h.Name + "." + h.Version
	motion := !sending && h.Namespace == api.INTERFACE_PORTOS_MOTION_SENSOR && h.Name == api.INTERFACE_PORTOS_MOTION_SENSOR_MOTION_DETECTED && record.Name == motionRecord+h.Version
	if record.Name != name && record.Name != name+".changed" && !motion {
		return errors.New("message name does not match data.header")
	}
	if sending && (record.Timestamp != nil || record.SubscriptionID != nil) {
		return errors.New("timestamp and subscriptionId are set by the server")
	}
	if record.Timestamp != nil {
		var stamp string
		const format = "2006-01-02T15:04:05.000Z"
		if json.Unmarshal(record.Timestamp, &stamp) != nil {
			return errors.New("timestamp must be a string")
		}
		if parsed, err := time.Parse(format, stamp); err != nil || parsed.Format(format) != stamp {
			return errors.New("timestamp must use UTC with millisecond precision")
		}
	}
	if record.SubscriptionID != nil {
		var id string
		if json.Unmarshal(record.SubscriptionID, &id) != nil || strings.TrimSpace(id) == "" {
			return errors.New("subscriptionId must be a non-empty string")
		}
	}
	return nil
}

// closedByServer words the policy close of a paired session. Right after a send it refuses that message, which
// is not repeated. Otherwise it is routine: the server closes a session when its access token runs out.
func closedByServer(err error, lastSend time.Time) error {
	if !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		return err
	}
	if !lastSend.IsZero() && time.Since(lastSend) < refusalWindow {
		return streamError{fmt.Errorf("the server refused a message sent on standard input: %w", err)}
	}
	return errSessionEnded
}

// printRecord writes a received message as one line. A message this version cannot read is reported and skipped,
// so it never stops an unattended listener.
func printRecord(p ServeParams, raw []byte) error {
	if err := validateRecord(raw, false); err != nil {
		_, _ = fmt.Fprintf(p.Notices, "Skipped a message: %v\n", err)
		return nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return streamError{err}
	}
	compact.WriteByte('\n')
	if _, err := compact.WriteTo(p.Output); err != nil {
		return streamError{err}
	}
	return nil
}

func exchange(ctx context.Context, ws client.WebSocketClient, p ServeParams, ping <-chan error) error {
	var lastSend time.Time
	received := make(chan inputLine)
	go func() {
		for {
			data, err := ws.ReadMessage()
			select {
			case received <- inputLine{data, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ping:
			return err
		case line, ok := <-p.input:
			if !ok {
				p.input = nil
				continue
			}
			if line.err != nil {
				return streamError{line.err}
			}
			if len(bytes.TrimSpace(line.data)) == 0 {
				continue
			}
			if p.ReadOnly {
				return streamError{errors.New("this listener lacks message:send permission, pair a new listener with port auth login --device --events --allow-send")}
			}
			if err := validateRecord(line.data, true); err != nil {
				return streamError{err}
			}
			lastSend = time.Now()
			if err := ws.WriteMessage(line.data); err != nil {
				return streamError{fmt.Errorf("message delivery unknown, stopped without retry: %w", err)}
			}
		case line := <-received:
			if line.err != nil {
				return closedByServer(line.err, lastSend)
			}
			if err := printRecord(p, line.data); err != nil {
				return err
			}
		}
	}
}
