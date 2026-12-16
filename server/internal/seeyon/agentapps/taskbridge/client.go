package taskbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// PrivateResultMarker lets log persistence summarize CLI output while the model
// still receives the original application result.
const PrivateResultMarker = "_multica_private_tool_result"

const MaxArgumentsBytes = 4 << 20
const maxResponseBytes = 16 << 20

const (
	ToolTimeoutCode      = -32004
	ToolReconnectCode    = -32005
	ToolTimeoutMessage   = "Application tool call timed out. Check whether the operation completed before retrying."
	ToolReconnectMessage = "Application authorization is required. Reconnect the app and restart the task."
)

// ValidateArguments requires one JSON object, including when read from stdin.
func ValidateArguments(raw []byte) error {
	if len(raw) > MaxArgumentsBytes {
		return errors.New("application arguments exceed the size limit")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return errors.New("application arguments must be a JSON object")
	}
	return nil
}

func (config *Config) Tools(ctx context.Context, appID string) (json.RawMessage, error) {
	return config.request(ctx, appID, "tools/list", json.RawMessage(`{}`))
}

// Call preserves the native result's isError field instead of turning a tool
// failure into an apparently successful content response.
func (config *Config) Call(ctx context.Context, appID, tool string, arguments json.RawMessage) (json.RawMessage, error) {
	if tool == "" || len(tool) > 512 || strings.ContainsAny(tool, "\r\n\x00") {
		return nil, errors.New("invalid application tool name")
	}
	if err := ValidateArguments(arguments); err != nil {
		return nil, err
	}
	params, err := json.Marshal(struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}{tool, arguments})
	if err != nil {
		return nil, errors.New("invalid application arguments")
	}
	return config.request(ctx, appID, "tools/call", params)
}

func (config *Config) request(ctx context.Context, appID, method string, params json.RawMessage) (json.RawMessage, error) {
	endpoint, bound := config.endpoints[appID]
	if !bound || !validEndpoint(endpoint) {
		return nil, errors.New("application is not bound to this task")
	}
	body, _ := json.Marshal(struct {
		Version string          `json:"jsonrpc"`
		ID      int             `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}{"2.0", 1, method, params})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("application request could not be created")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, DisableKeepAlives: true, ResponseHeaderTimeout: 125 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 130 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("application redirects are disabled") }}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("application connection is unavailable; restart the task or reconnect the app")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("application connection rejected the request; restart the task or reconnect the app")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return nil, errors.New("application response is unavailable or exceeds the size limit")
	}
	var envelope struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	failed := errors.New("application request failed; inspect the connection or enabled tools")
	if json.Unmarshal(raw, &envelope) != nil || envelope.Version != "2.0" || string(envelope.ID) != "1" {
		return nil, failed
	}
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		var failure struct{ Code int }
		if json.Unmarshal(envelope.Error, &failure) == nil {
			// Only locally defined messages cross the command boundary.
			switch failure.Code {
			case ToolTimeoutCode:
				return nil, errors.New(ToolTimeoutMessage)
			case ToolReconnectCode:
				return nil, errors.New(ToolReconnectMessage)
			}
		}
		return nil, failed
	}
	if len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return nil, failed
	}
	return envelope.Result, nil
}
