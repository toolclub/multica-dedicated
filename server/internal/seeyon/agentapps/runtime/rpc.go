package appsruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// nativeRPC only exposes the native client's public protocol. Stderr and raw
// protocol errors are deliberately discarded because they can contain tokens.
type nativeRPC struct {
	cmd           *exec.Cmd
	in            io.WriteCloser
	out           io.ReadCloser
	process       *ownedNativeProcess
	closeError    error
	mu            sync.Mutex
	pending       map[int]chan rpcReply
	next          int
	notifications chan rpcNotification
	done          chan struct{}
	closeOnce     sync.Once
}

type rpcReply struct {
	result json.RawMessage
	failed bool
	code   string
}

type rpcNotification struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func startNative(ctx context.Context, executable, home string) (*nativeRPC, error) {
	if executable == "" {
		return nil, errors.New("executable_unavailable")
	}
	cmd := exec.CommandContext(ctx, executable, "app-server")
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "CODEX_HOME=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "CODEX_HOME="+home)
	return startNativeRPC(ctx, cmd)
}

func startNativeRPC(ctx context.Context, cmd *exec.Cmd) (*nativeRPC, error) {
	cmd.Stderr = io.Discard
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.New("native_start_failed")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, errors.New("native_start_failed")
	}
	process := startNativeProcess(ctx, cmd)
	r := &nativeRPC{cmd: cmd, in: in, out: out, process: process, pending: make(map[int]chan rpcReply), notifications: make(chan rpcNotification, 32), done: make(chan struct{})}
	go func() {
		defer close(r.done)
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 64<<10), 16<<20)
		for scanner.Scan() {
			var message struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(scanner.Bytes(), &message) != nil {
				continue
			}
			if message.ID != nil {
				if message.Method != "" {
					_ = r.send(map[string]any{"id": *message.ID, "error": map[string]any{"code": -32601, "message": "Interactive requests are unavailable in application authorization"}})
					continue
				}
				r.mu.Lock()
				ch := r.pending[*message.ID]
				delete(r.pending, *message.ID)
				r.mu.Unlock()
				if ch != nil {
					ch <- rpcReply{result: message.Result, failed: len(message.Error) > 0, code: classifyRPCError(message.Error)}
				}
			} else if message.Method == "mcpServer/oauthLogin/completed" {
				select {
				case r.notifications <- rpcNotification{Method: message.Method, Params: message.Params}:
				default:
				}
			}
		}
		<-process.done
	}()
	if err = r.request(ctx, "initialize", map[string]any{"clientInfo": map[string]any{"name": "multica-agent-sdk", "version": "0.2.0"}, "capabilities": map[string]any{"experimentalApi": true}}, nil); err != nil {
		r.Close()
		return nil, err
	}
	if err = r.send(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

func (r *nativeRPC) send(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return errors.New("native_protocol_failed")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err = r.in.Write(append(raw, '\n')); err != nil {
		return errors.New("native_protocol_failed")
	}
	return nil
}

func (r *nativeRPC) request(ctx context.Context, method string, params any, target any) error {
	r.mu.Lock()
	r.next++
	id := r.next
	ch := make(chan rpcReply, 1)
	r.pending[id] = ch
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.pending, id); r.mu.Unlock() }()
	if err := r.send(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case reply := <-ch:
		if reply.failed {
			return errors.New(reply.code)
		}
		if target != nil && json.Unmarshal(reply.result, target) != nil {
			return errors.New("native_protocol_failed")
		}
		return nil
	case <-ctx.Done():
		return errors.New("native_request_expired")
	case <-r.done:
		return errors.New("native_process_exited")
	}
}

func classifyRPCError(raw json.RawMessage) string {
	var failure struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &failure) != nil {
		return "native_request_failed"
	}
	message := strings.ToLower(failure.Message)
	switch {
	case failure.Code == -32601:
		return "native_oauth_unsupported"
	case strings.Contains(message, "403") && (strings.Contains(message, "register") || strings.Contains(message, "registration")):
		return "oauth_client_registration_denied"
	case strings.Contains(message, "redirect"):
		return "oauth_callback_rejected"
	case strings.Contains(message, "address already in use"):
		return "native_callback_busy"
	default:
		return "native_request_failed"
	}
}

func (r *nativeRPC) Close() error {
	r.closeOnce.Do(func() {
		_ = r.in.Close()
		r.closeError = r.process.Stop()
		_ = r.out.Close()
	})
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
	}
	return r.closeError
}
