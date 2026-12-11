package gptlive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

// DefaultModel is the GPT-Live model a ChatGPT sign-in gets.
const DefaultModel = "gpt-live-1.1-codex"

// sdpWait bounds the wait for the answer after the realtime start.
const sdpWait = 30 * time.Second

// Options configure a call.
type Options struct {
	CodexPath string    // the codex binary; "codex" on PATH by default
	Model     string    // GPT-Live model; DefaultModel when empty
	Voice     string    // a v3 voice; an unlisted voice is dropped so the default speaks
	Prompt    string    // the voice model's instructions
	Stderr    io.Writer // the app server's stderr; discarded when nil
}

// Event is something the call reported.
type Event struct {
	Kind EventKind
	Role string // transcript role: "user" or "assistant"
	Text string // transcript text, or the error or close reason
}

// EventKind names an Event.
type EventKind int

const (
	// SpeechStarted: the caller started speaking (barge-in).
	SpeechStarted EventKind = iota + 1
	// SpeechStopped: the caller stopped speaking.
	SpeechStopped
	// TranscriptDelta: part of a transcript.
	TranscriptDelta
	// TranscriptDone: a whole transcript; for the assistant, the end of a reply.
	TranscriptDone
	// Errored: the call reported an error.
	Errored
	// Closed: the call is over.
	Closed
)

// String names the kind, such as "transcript-done".
func (k EventKind) String() string {
	switch k {
	case SpeechStarted:
		return "speech-started"
	case SpeechStopped:
		return "speech-stopped"
	case TranscriptDelta:
		return "transcript-delta"
	case TranscriptDone:
		return "transcript-done"
	case Errored:
		return "error"
	case Closed:
		return "closed"
	}
	return "unknown"
}

// Call is one GPT-Live call through the app server.
type Call struct {
	rpc      *rpc
	threadID string
	sdp      chan string
	events   chan Event
}

// Start launches the app server, signs nothing in (it must already be signed in), and starts a
// call with offerSDP: a full offer with one sendrecv Opus track and an ordered "oai-events" data
// channel. It returns once the answer arrived.
func Start(ctx context.Context, opts Options, offerSDP string) (*Call, string, error) {
	codex := opts.CodexPath
	if codex == "" {
		codex = "codex"
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	c := &Call{sdp: make(chan string, 1), events: make(chan Event, 256)}
	var err error
	c.rpc, err = startRPC(ctx, codex, nil, stderr, c.onNotification, c.onRequest)
	if err != nil {
		return nil, "", err
	}
	answer, err := c.start(ctx, opts, offerSDP)
	if err != nil {
		c.rpc.close()
		return nil, "", err
	}
	return c, answer, nil
}

func (c *Call) start(ctx context.Context, opts Options, offerSDP string) (string, error) {
	initialize := map[string]any{
		"clientInfo":   map[string]string{"name": "portos-avatar", "title": "Port OS avatar", "version": "0.1.0"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}
	if err := c.rpc.call(ctx, "initialize", initialize, nil); err != nil {
		return "", err
	}
	if err := c.rpc.notifyServer("initialized", nil); err != nil {
		return "", err
	}
	if err := c.checkSignedIn(ctx); err != nil {
		return "", err
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := c.rpc.call(ctx, "thread/start", threadSettings(), &thread); err != nil {
		return "", err
	}
	c.threadID = thread.Thread.ID
	if err := c.rpc.call(ctx, "thread/realtime/start", c.realtimeParams(ctx, opts, offerSDP), nil); err != nil {
		return "", err
	}
	select {
	case answer := <-c.sdp:
		return answer, nil
	case <-time.After(sdpWait):
		return "", errors.New("GPT-Live sent no answer in time")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *Call) checkSignedIn(ctx context.Context) error {
	var account struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
	}
	if err := c.rpc.call(ctx, "account/read", map[string]any{}, &account); err != nil {
		return err
	}
	if account.Account == nil {
		return errors.New("codex is not signed in: run `codex login` with the ChatGPT account first")
	}
	return nil
}

// threadSettings is a thread with every tool off: the voice model has nothing to delegate to.
func threadSettings() map[string]any {
	return map[string]any{
		"ephemeral": true, "approvalPolicy": "never", "sandbox": "read-only", "environments": []any{}, "dynamicTools": []any{},
		"config": map[string]any{
			"features.view_image": false, "features.shell_tool": false, "features.unified_exec": false,
			"features.multi_agent": false, "features.multi_agent_v2": false, "agents.enabled": false, "features.goals": false,
			"tools.experimental_request_user_input.enabled": false, "tools.update_plan.enabled": false,
			"web_search": "disabled", "mcp_servers": map[string]any{}, "skills.include_instructions": false,
		},
	}
}

func (c *Call) realtimeParams(ctx context.Context, opts Options, offerSDP string) map[string]any {
	model := opts.Model
	if model == "" {
		model = DefaultModel
	}
	params := map[string]any{
		"threadId": c.threadID, "outputModality": "audio", "version": "v3",
		"transport": map[string]string{"type": "webrtc", "sdp": offerSDP},
		"model":     model, "includeStartupContext": false, "clientManagedHandoffs": false,
	}
	if opts.Prompt != "" {
		params["prompt"] = opts.Prompt
		params["initialItems"] = []map[string]string{{"role": "developer", "text": opts.Prompt}}
	}
	if opts.Voice != "" && c.voiceListed(ctx, opts.Voice) {
		params["voice"] = opts.Voice
	}
	return params
}

func (c *Call) voiceListed(ctx context.Context, voice string) bool {
	var out struct {
		Voices struct {
			V3 []string `json:"v3"`
		} `json:"voices"`
	}
	if err := c.rpc.call(ctx, "thread/realtime/listVoices", map[string]any{}, &out); err != nil {
		return false
	}
	return slices.Contains(out.Voices.V3, voice)
}

// Events reports the call's events; it is closed when the call closed.
func (c *Call) Events() <-chan Event { return c.events }

// Stop ends the call and the app server.
func (c *Call) Stop(ctx context.Context) {
	if c.threadID != "" {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = c.rpc.call(stop, "thread/realtime/stop", map[string]string{"threadId": c.threadID}, nil)
		cancel()
	}
	c.rpc.close()
}

func (c *Call) onNotification(method string, params json.RawMessage) {
	var p struct {
		SDP     string          `json:"sdp"`
		Role    string          `json:"role"`
		Delta   string          `json:"delta"`
		Text    string          `json:"text"`
		Message string          `json:"message"`
		Reason  string          `json:"reason"`
		Item    json.RawMessage `json:"item"`
	}
	_ = json.Unmarshal(params, &p)
	switch method {
	case "thread/realtime/sdp":
		select {
		case c.sdp <- p.SDP:
		default:
		}
	case "thread/realtime/itemAdded":
		c.onItem(p.Item)
	case "thread/realtime/transcript/delta":
		c.emit(Event{Kind: TranscriptDelta, Role: p.Role, Text: p.Delta})
	case "thread/realtime/transcript/done":
		c.emit(Event{Kind: TranscriptDone, Role: p.Role, Text: p.Text})
	case "thread/realtime/error":
		c.emit(Event{Kind: Errored, Text: p.Message})
	case "thread/realtime/closed":
		c.emit(Event{Kind: Closed, Text: p.Reason})
	}
}

func (c *Call) onItem(raw json.RawMessage) {
	var item struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &item)
	switch item.Type {
	case "input_audio_buffer.speech_started":
		c.emit(Event{Kind: SpeechStarted})
	case "input_audio_buffer.speech_stopped":
		c.emit(Event{Kind: SpeechStopped})
	}
}

// onRequest refuses every tool call: this call offers none.
func (c *Call) onRequest(id json.RawMessage, method string, _ json.RawMessage) {
	if method == "item/tool/call" {
		_ = c.rpc.respond(id, map[string]any{"contentItems": []any{}, "success": false})
		return
	}
	_ = c.rpc.write(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": fmt.Sprintf("%s is not supported", method)}})
}

func (c *Call) emit(e Event) {
	select {
	case c.events <- e:
	default:
	}
}
