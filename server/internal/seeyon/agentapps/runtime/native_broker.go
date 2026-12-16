package appsruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/taskbridge"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const nativeBrokerMaxBody = (4 << 20) + (64 << 10)

type nativeToolBroker struct {
	path      string
	tools     []protocol.AgentAppTool
	allowed   map[string]bool
	client    nativeAccountClient
	lifetime  context.Context
	semaphore chan struct{}
	calls     atomic.Int64
}

func serveNativeAccountTools(ctx context.Context, name string, available []protocol.AgentAppTool, selected []string, client nativeAccountClient) (json.RawMessage, func(), error) {
	byName := map[string]protocol.AgentAppTool{}
	for _, tool := range available {
		if tool.Name == "" || byName[tool.Name].Name != "" || !json.Valid(tool.InputSchema) {
			return nil, nil, errors.New("invalid_tool_catalog")
		}
		byName[tool.Name] = tool
	}
	broker := &nativeToolBroker{path: "/" + rand.Text(), client: client, lifetime: ctx, allowed: map[string]bool{}, semaphore: make(chan struct{}, 4)}
	for _, tool := range selected {
		if byName[tool].Name == "" || broker.allowed[tool] {
			return nil, nil, errors.New("tool_selection_changed")
		}
		broker.allowed[tool] = true
		broker.tools = append(broker.tools, byName[tool])
	}
	sort.Slice(broker.tools, func(i, j int) bool { return broker.tools[i].Name < broker.tools[j].Name })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, errors.New("broker_unavailable")
	}
	server := &http.Server{Handler: broker, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	var once sync.Once
	done := make(chan struct{})
	stop := func() { once.Do(func() { close(done); _ = server.Close(); _ = listener.Close() }) }
	go func() { _ = server.Serve(listener) }()
	go func() {
		select {
		case <-ctx.Done():
			stop()
		case <-done:
		}
	}()
	config, err := json.Marshal(map[string]any{"mcpServers": map[string]any{name: map[string]any{"type": "http", "url": "http://" + listener.Addr().String() + broker.path}}})
	if err != nil {
		stop()
		return nil, nil, errors.New("broker_unavailable")
	}
	return config, stop, nil
}

type nativeBrokerRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (broker *nativeToolBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != broker.path || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if broker.lifetime.Err() != nil {
		nativeBrokerError(w, nil, -32000, "Application task has ended")
		return
	}
	if broker.calls.Add(1) > 4096 {
		nativeBrokerError(w, nil, -32002, "Application call limit exceeded")
		return
	}
	select {
	case broker.semaphore <- struct{}{}:
		defer func() { <-broker.semaphore }()
	default:
		nativeBrokerError(w, nil, -32003, "Application is busy")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, nativeBrokerMaxBody+1))
	if err != nil || len(raw) > nativeBrokerMaxBody {
		nativeBrokerError(w, nil, -32600, "Invalid application request")
		return
	}
	var request nativeBrokerRequest
	if json.Unmarshal(raw, &request) != nil || request.Version != "2.0" || request.Method == "" {
		nativeBrokerError(w, nil, -32600, "Invalid application request")
		return
	}
	if len(request.ID) == 0 || string(request.ID) == "null" {
		if request.Method == "notifications/initialized" || request.Method == "notifications/cancelled" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		nativeBrokerError(w, nil, -32600, "A request identifier is required")
		return
	}
	var result any
	switch request.Method {
	case "initialize":
		var params struct {
			Version string `json:"protocolVersion"`
		}
		if json.Unmarshal(request.Params, &params) != nil || params.Version == "" {
			nativeBrokerError(w, request.ID, -32602, "A protocol version is required")
			return
		}
		result = map[string]any{"protocolVersion": params.Version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "multica-agent-application", "version": "1"}}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		tools := make([]map[string]any, 0, len(broker.tools))
		for _, tool := range broker.tools {
			tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema})
		}
		result = map[string]any{"tools": tools}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(request.Params, &params) != nil || !broker.allowed[params.Name] {
			nativeBrokerError(w, request.ID, -32602, "Application tool is not enabled")
			return
		}
		if len(params.Arguments) == 0 {
			params.Arguments = json.RawMessage(`{}`)
		}
		callCtx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		stopLifetime := context.AfterFunc(broker.lifetime, cancel)
		defer stopLifetime()
		if broker.lifetime.Err() != nil || callCtx.Err() != nil {
			nativeBrokerError(w, request.ID, -32000, "Application task has ended")
			return
		}
		value, err := broker.client.CallTool(callCtx, params.Name, params.Arguments)
		switch {
		case broker.lifetime.Err() != nil:
			nativeBrokerError(w, request.ID, -32000, "Application task has ended")
			return
		case errors.Is(callCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
			nativeBrokerError(w, request.ID, taskbridge.ToolTimeoutCode, taskbridge.ToolTimeoutMessage)
			return
		case err != nil && err.Error() == "reauthorization_required":
			nativeBrokerError(w, request.ID, taskbridge.ToolReconnectCode, taskbridge.ToolReconnectMessage)
			return
		case err != nil || len(value) > 16<<20 || !json.Valid(value):
			nativeBrokerError(w, request.ID, -32000, "Application tool call failed")
			return
		}
		result = value
	default:
		nativeBrokerError(w, request.ID, -32601, "Application method is unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

func nativeBrokerError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}
