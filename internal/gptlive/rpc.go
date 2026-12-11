// Package gptlive starts a GPT-Live voice call through a local `codex app-server` (the Codex CLI's
// JSON-RPC server, signed in with the owner's ChatGPT account). The app server owns sign-in, call
// creation and the call's control channel; the caller brings its own WebRTC peer, whose offer the
// app server sends to OpenAI and whose answer comes back as a notification. Protocol: newline
// delimited JSON objects on stdio, without a "jsonrpc" field (portos-echo's echo-codex crate).
package gptlive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
)

// maxLine bounds one JSON-RPC line; SDP and transcripts are far smaller.
const maxLine = 8 << 20

type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("app server error %d: %s", e.Code, e.Message) }

// rpc is one app-server child process and its JSON-RPC stream.
type rpc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	nextID atomic.Int64

	mu      sync.Mutex
	pending map[string]chan rpcMessage
	writeMu sync.Mutex

	notify  func(method string, params json.RawMessage)
	request func(id json.RawMessage, method string, params json.RawMessage)
	exited  chan struct{}
	exitErr error
}

func startRPC(ctx context.Context, codexPath string, args []string, stderr io.Writer, notify func(string, json.RawMessage), request func(json.RawMessage, string, json.RawMessage)) (*rpc, error) {
	cmd := exec.CommandContext(ctx, codexPath, append([]string{"app-server", "--listen", "stdio://"}, args...)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = stderr
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}
	r := &rpc{cmd: cmd, stdin: stdin, pending: map[string]chan rpcMessage{}, exited: make(chan struct{}), notify: notify, request: request}
	go r.read(stdout)
	return r, nil
}

// call sends a request and waits for its response.
func (r *rpc) call(ctx context.Context, method string, params, out any) error {
	id := r.nextID.Add(1)
	key := fmt.Sprint(id)
	reply := make(chan rpcMessage, 1)
	r.mu.Lock()
	r.pending[key] = reply
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.pending, key)
		r.mu.Unlock()
	}()
	if err := r.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case message := <-reply:
		if message.Error != nil {
			return fmt.Errorf("%s: %w", method, message.Error)
		}
		if out != nil && len(message.Result) > 0 {
			return json.Unmarshal(message.Result, out)
		}
		return nil
	case <-r.exited:
		return fmt.Errorf("%s: the app server exited: %v", method, r.exitErr)
	case <-ctx.Done():
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

func (r *rpc) notifyServer(method string, params any) error {
	message := map[string]any{"method": method}
	if params != nil {
		message["params"] = params
	}
	return r.write(message)
}

func (r *rpc) respond(id json.RawMessage, result any) error {
	return r.write(map[string]any{"id": id, "result": result})
}

func (r *rpc) write(message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if _, err = r.stdin.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write to the app server: %w", err)
	}
	return nil
}

func (r *rpc) read(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), maxLine)
	for scanner.Scan() {
		var message rpcMessage
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			continue
		}
		r.dispatch(message)
	}
	r.exitErr = r.cmd.Wait()
	if r.exitErr == nil {
		r.exitErr = errors.New("stdout closed")
	}
	close(r.exited)
}

func (r *rpc) dispatch(message rpcMessage) {
	switch {
	case message.Method != "" && len(message.ID) > 0:
		if r.request != nil {
			r.request(message.ID, message.Method, message.Params)
		}
	case message.Method != "":
		if r.notify != nil {
			r.notify(message.Method, message.Params)
		}
	case len(message.ID) > 0:
		var key any
		_ = json.Unmarshal(message.ID, &key)
		r.mu.Lock()
		reply := r.pending[fmt.Sprint(key)]
		r.mu.Unlock()
		if reply != nil {
			reply <- message
		}
	}
}

func (r *rpc) close() {
	_ = r.stdin.Close()
	if r.cmd.Process != nil {
		_ = r.cmd.Process.Kill()
	}
	<-r.exited
}
