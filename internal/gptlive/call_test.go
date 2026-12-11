package gptlive

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeServerEnv makes the test binary act as `codex app-server`; its value is a file the fake
// writes what it received to.
const fakeServerEnv = "GPTLIVE_FAKE_APP_SERVER"

func TestMain(m *testing.M) {
	if record := os.Getenv(fakeServerEnv); record != "" {
		fakeAppServer(record)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeAppServer answers the call's requests the way the app server does, then plays a short
// conversation and a tool call, and records the realtime start and the tool call's answer.
func fakeAppServer(record string) {
	out := json.NewEncoder(os.Stdout)
	recorded := map[string]json.RawMessage{}
	save := func() {
		data, _ := json.Marshal(recorded)
		_ = os.WriteFile(record, data, 0o600)
	}
	notify := func(method string, params any) { _ = out.Encode(map[string]any{"method": method, "params": params}) }
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 1<<16), maxLine)
	for in.Scan() {
		var message rpcMessage
		if json.Unmarshal(in.Bytes(), &message) != nil {
			continue
		}
		result := any(map[string]any{})
		switch message.Method {
		case "account/read":
			result = map[string]any{"account": map[string]string{"type": "chatgpt"}}
		case "thread/start":
			recorded["thread"] = message.Params
			result = map[string]any{"thread": map[string]string{"id": "thread-1"}}
		case "thread/realtime/listVoices":
			result = map[string]any{"voices": map[string]any{"v3": []string{"marin"}}}
		case "thread/realtime/start":
			recorded["realtime"] = message.Params
			save()
		case "":
			if string(message.ID) == `"tool-1"` {
				recorded["tool"] = message.Result
				save()
			}
			continue
		}
		if message.Method == "initialized" {
			continue
		}
		_ = out.Encode(map[string]any{"id": message.ID, "result": result})
		if message.Method == "thread/realtime/start" {
			notify("thread/realtime/sdp", map[string]string{"threadId": "thread-1", "sdp": "v=0 answer"})
			notify("thread/realtime/itemAdded", map[string]any{"item": map[string]string{"type": "input_audio_buffer.speech_started"}})
			notify("thread/realtime/transcript/done", map[string]string{"role": "assistant", "text": "Hello."})
			_ = out.Encode(map[string]any{"id": "tool-1", "method": "item/tool/call", "params": map[string]string{"tool": "shell"}})
		}
	}
}

func TestStartRunsTheCallThroughTheAppServer(t *testing.T) {
	record := filepath.Join(t.TempDir(), "record.json")
	t.Setenv(fakeServerEnv, record)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	call, answer, err := Start(ctx, Options{CodexPath: os.Args[0], Voice: "marin", Prompt: "Be brief."}, "v=0 offer")
	require.NoError(t, err)
	defer call.Stop(ctx)
	assert.Equal(t, "v=0 answer", answer)

	next := func() Event {
		select {
		case e := <-call.Events():
			return e
		case <-ctx.Done():
			t.Fatal("no event")
			return Event{}
		}
	}
	assert.Equal(t, Event{Kind: SpeechStarted}, next())
	assert.Equal(t, Event{Kind: TranscriptDone, Role: "assistant", Text: "Hello."}, next())

	var recorded map[string]json.RawMessage
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(record)
		return err == nil && json.Unmarshal(data, &recorded) == nil && recorded["tool"] != nil
	}, 10*time.Second, 50*time.Millisecond, "the tool call is answered")
	assert.JSONEq(t, `{"contentItems":[],"success":false}`, string(recorded["tool"]))

	var realtime map[string]any
	require.NoError(t, json.Unmarshal(recorded["realtime"], &realtime))
	assert.Equal(t, "thread-1", realtime["threadId"])
	assert.Equal(t, DefaultModel, realtime["model"])
	assert.Equal(t, "marin", realtime["voice"])
	assert.Equal(t, "Be brief.", realtime["prompt"])
	assert.Equal(t, map[string]any{"type": "webrtc", "sdp": "v=0 offer"}, realtime["transport"])

	var thread map[string]any
	require.NoError(t, json.Unmarshal(recorded["thread"], &thread))
	assert.Equal(t, true, thread["ephemeral"])
	assert.Equal(t, []any{}, thread["dynamicTools"], "the voice model gets no tools")
}

func TestOnNotificationIgnoresUnknownMethods(t *testing.T) {
	c := &Call{sdp: make(chan string, 1), events: make(chan Event, 4)}
	c.onNotification("thread/realtime/somethingNew", json.RawMessage(`{}`))
	c.onNotification("thread/realtime/closed", json.RawMessage(`{"reason":"done"}`))
	assert.Equal(t, Event{Kind: Closed, Text: "done"}, <-c.Events())
	assert.Empty(t, c.events)
}
