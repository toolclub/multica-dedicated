package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type piExtractionCompat struct {
	MaxTokensField string `json:"maxTokensField"`
}

type extractionCatalog struct {
	runtime         string
	defaultSelector string
	routes          map[string]extractionModel
}

type piExtractionConfig struct {
	Providers map[string]struct {
		API     string
		BaseURL string
		APIKey  string
		Headers map[string]string
		OAuth   string
		Compat  piExtractionCompat
		Models  []struct {
			ID        string
			API       string
			BaseURL   string
			Headers   map[string]string
			MaxTokens int
			Compat    piExtractionCompat
		}
	}
}

func loadPiExtractionModel(home, selector string) (extractionModel, bool) {
	p := extractionModel{provider: "pi", catalog: &extractionCatalog{runtime: "pi", routes: make(map[string]extractionModel)}}
	settingsRaw, settingsOK := readConnectionSettings(home, "settings.json")
	modelsRaw, modelsOK := readConnectionSettings(home, "models.json")
	authRaw, authOK := readConnectionSettings(home, "auth.json")
	var config piExtractionConfig
	var settings struct{ DefaultProvider, DefaultModel string }
	var auth map[string]struct{ Type, Key string }
	if !modelsOK || !settingsOK || !authOK || json.Unmarshal(modelsRaw, &config) != nil ||
		(len(settingsRaw) != 0 && json.Unmarshal(settingsRaw, &settings) != nil) ||
		(len(authRaw) != 0 && json.Unmarshal(authRaw, &auth) != nil) {
		return p, false
	}
	selector = strings.TrimSpace(selector)
	if selector == "" || selector == "default" {
		selector = ""
		if settings.DefaultProvider != "" && settings.DefaultModel != "" {
			selector = settings.DefaultProvider + "/" + settings.DefaultModel
		}
	}
	p.catalog.defaultSelector = selector
	valid := false
	for name, provider := range config.Providers {
		if name == "" || strings.Contains(name, "/") {
			continue
		}
		key := provider.APIKey
		if stored, exists := auth[name]; exists {
			key = ""
			if stored.Type == "api_key" {
				key = stored.Key
			}
		}
		token := piExtractionToken(key)
		for _, model := range provider.Models {
			if model.ID == "" {
				continue
			}
			qualified := name + "/" + model.ID
			if _, exists := p.catalog.routes[qualified]; exists {
				return p, false
			}
			// Keep unavailable model names in the catalog to detect ambiguous
			// bare IDs even when only one of their providers can be called.
			p.catalog.routes[qualified] = extractionModel{}
			if token == "" || provider.OAuth != "" || len(provider.Headers) != 0 || len(model.Headers) != 0 {
				continue
			}
			api := model.API
			if api == "" {
				api = provider.API
			}
			if api != "openai-completions" {
				continue
			}
			base := model.BaseURL
			if base == "" {
				base = provider.BaseURL
			}
			endpoint, ok := extractionEndpoint(base, "chat/completions")
			if !ok {
				continue
			}
			limitField := model.Compat.MaxTokensField
			if limitField == "" {
				limitField = provider.Compat.MaxTokensField
			}
			if limitField == "" {
				limitField = "max_tokens"
			}
			if limitField != "max_tokens" && limitField != "max_completion_tokens" {
				continue
			}
			headers := make(http.Header)
			headers.Set("Authorization", "Bearer "+token)
			p.catalog.routes[qualified] = extractionModel{provider: "pi", endpoint: endpoint, model: model.ID, headers: headers, tokenField: limitField, tokenCap: model.MaxTokens}
			valid = true
		}
	}
	return p, valid
}

var piKeyVariable = regexp.MustCompile(`^\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))$`)

func piExtractionToken(key string) string {
	if env := piKeyVariable.FindStringSubmatch(key); env != nil {
		return os.Getenv(env[1] + env[2])
	}
	if strings.Contains(key, "$") || strings.HasPrefix(key, "!") {
		return ""
	}
	return key
}

func (p extractionCatalog) route() string {
	routes := make(map[string]string, len(p.routes))
	for name, target := range p.routes {
		routes[name] = target.route()
	}
	// JSON orders string keys, so discovery and claim produce the same stamp
	// regardless of provider enumeration order. Only keyed digests are included.
	raw, _ := json.Marshal([]any{p.runtime, p.defaultSelector, routes})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (p extractionCatalog) selectModel(selector string) (extractionModel, bool) {
	if selector == "" || selector == "default" {
		selector = p.defaultSelector
	}
	if target, exists := p.routes[selector]; exists {
		return target, target.endpoint != ""
	}
	if p.runtime == "opencode" {
		return extractionModel{}, false
	}
	var target extractionModel
	found := false
	for qualified, route := range p.routes {
		_, model, _ := strings.Cut(qualified, "/")
		if model == selector {
			if found {
				return extractionModel{}, false
			}
			target, found = route, true
		}
	}
	return target, found && target.endpoint != ""
}

func (p extractionModel) chatPayload(model, instruction, input string, limit int) map[string]any {
	if p.tokenCap > 0 {
		limit = min(limit, p.tokenCap)
	}
	return map[string]any{
		"model": model, p.tokenField: limit,
		"messages": []map[string]string{{"role": "system", "content": instruction}, {"role": "user", "content": input}},
	}
}

type chatExtractionReply struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Role, Content, Refusal string
			ToolCalls              []struct {
				Type     string
				Function struct{ Name, Arguments string }
			} `json:"tool_calls"`
		}
	}
}

func (p extractionModel) chatComplete(ctx context.Context, payload map[string]any) (chatExtractionReply, error) {
	var reply chatExtractionReply
	raw, err := p.postExtraction(ctx, payload)
	if err != nil {
		return reply, err
	}
	if json.Unmarshal(raw, &reply) != nil || len(reply.Choices) != 1 || reply.Choices[0].Message.Role != "assistant" {
		return reply, errArchiveToolReply
	}
	switch {
	case reply.Choices[0].Message.Refusal != "" || reply.Choices[0].FinishReason == "content_filter":
		return reply, &extractionProviderFailure{Kind: "provider_declined"}
	case reply.Choices[0].FinishReason == "length":
		return reply, &extractionProviderFailure{Kind: "output_limit"}
	}
	return reply, nil
}

func (p extractionModel) chatToolTurn(ctx context.Context, model, instruction, input string, tools []archiveTool, limit int) ([]archiveToolCall, error) {
	payload := p.chatPayload(model, instruction, input, limit)
	wireTools := make([]map[string]any, 0, len(tools))
	for _, spec := range tools {
		wireTools = append(wireTools, map[string]any{
			"type": "function", "function": map[string]any{"name": spec.name, "description": spec.description, "parameters": spec.schema},
		})
	}
	payload["tools"] = wireTools
	// DeepSeek reasoning endpoints can reject forced selection. The caller
	// still requires the expected structured tool call to accept a result.
	payload["tool_choice"] = "auto"
	reply, err := p.chatComplete(ctx, payload)
	if err != nil {
		return nil, err
	}
	choice := reply.Choices[0]
	if choice.FinishReason != "tool_calls" || len(choice.Message.ToolCalls) == 0 {
		return nil, errArchiveToolReply
	}
	out := make([]archiveToolCall, 0, len(choice.Message.ToolCalls))
	for _, call := range choice.Message.ToolCalls {
		if call.Type != "function" || !json.Valid([]byte(call.Function.Arguments)) {
			return nil, errArchiveToolReply
		}
		out = append(out, archiveToolCall{call.Function.Name, json.RawMessage(call.Function.Arguments)})
	}
	return out, nil
}

func piExtractionHome() string {
	return connectionHome("PI_CODING_AGENT_DIR", filepath.Join(".pi", "agent"))
}
