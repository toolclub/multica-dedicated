package agents

import (
	"encoding/json"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/internal/variables"
)

var mcpName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,160}$`)
var mcpCredentialKey = regexp.MustCompile(`(?i)(token|password|passwd|secret|credential|authorization|cookie|user[_-]?name|api[_-]?key|^key$)`)
var variableCharacters = regexp.MustCompile(`[^A-Z0-9_]+`)
var mcpCredentialReference = regexp.MustCompile(`^(?:(?:Bearer|Basic) )?\$(?:[A-Z_][A-Z0-9_]*|\{[A-Z_][A-Z0-9_]*\})$`)

func mcpDocument(raw []byte) (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	doc := map[string]json.RawMessage{}
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "[]" {
		return doc, map[string]json.RawMessage{}, nil
	}
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return nil, nil, problem(409, "source_mcp_invalid")
	}
	servers := map[string]json.RawMessage{}
	for _, container := range []string{"mcp", "mcpServers"} {
		if value := doc[container]; len(value) > 0 && string(value) != "null" {
			var entries map[string]json.RawMessage
			if json.Unmarshal(value, &entries) != nil {
				return nil, nil, problem(409, "source_mcp_invalid")
			}
			for name, entry := range entries {
				servers[name] = entry
			}
		}
	}
	return doc, servers, nil
}

func portableMCP(raw []byte) (map[string]json.RawMessage, error) {
	_, entries, err := mcpDocument(raw)
	if err != nil {
		return nil, err
	}
	result := map[string]json.RawMessage{}
	for name, value := range entries {
		if !mcpName.MatchString(name) {
			return nil, problem(409, "source_mcp_invalid")
		}
		var config map[string]any
		if json.Unmarshal(value, &config) != nil || len(config) == 0 {
			return nil, problem(409, "source_mcp_invalid")
		}
		if config["enabled"] == false || config["disabled"] == true {
			continue
		}
		prefix := variableCharacters.ReplaceAllString(strings.ToUpper(name), "_")
		prefix = prefix[:min(len(prefix), 48)]
		clean := sanitizeMCP(config, "", "MCP_"+prefix+"_"+strings.ToUpper(Digest([]byte(name))[:8]))
		encoded, e := json.Marshal(clean)
		if e != nil || validateMCPEntry(name, encoded) != nil {
			return nil, problem(409, "source_mcp_requires_review")
		}
		result[name] = encoded
	}
	return result, nil
}

func mapMCPStrings(raw []byte, replace func(string) string) ([]byte, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, problem(409, "source_mcp_invalid")
	}
	var visit func(any) any
	visit = func(item any) any {
		switch v := item.(type) {
		case string:
			return replace(v)
		case []any:
			for i := range v {
				v[i] = visit(v[i])
			}
		case map[string]any:
			for key, entry := range v {
				v[key] = visit(entry)
			}
		}
		return item
	}
	return json.Marshal(visit(value))
}

func mcpWorkspaceTemplate(raw []byte, root string) ([]byte, error) {
	if root == "" || len(raw) == 0 {
		return raw, nil
	}
	return mapMCPStrings(raw, func(value string) string {
		if value == root {
			return "${WORKSPACE}"
		}
		return strings.ReplaceAll(strings.ReplaceAll(value, strings.TrimRight(root, "/")+"/", "${WORKSPACE}/"), strings.TrimRight(root, "\\")+"\\", "${WORKSPACE}\\")
	})
}

func resolveMCPWorkspace(entries map[string]json.RawMessage, root string) (map[string]json.RawMessage, error) {
	resolved := make(map[string]json.RawMessage, len(entries))
	for name, raw := range entries {
		value, err := mapMCPStrings(raw, func(value string) string { return strings.ReplaceAll(value, "${WORKSPACE}", root) })
		if err != nil {
			return nil, err
		}
		resolved[name] = value
	}
	return resolved, nil
}

func mcpReference(value string) bool {
	return strings.Contains(value, "$") && len(variables.ParseRefs(value)) > 0 && ScanText(value) == ""
}

func sanitizeMCP(value any, key, variable string) any {
	switch v := value.(type) {
	case map[string]any:
		clean := make(map[string]any, len(v))
		for name, item := range v {
			field := name
			if key == "headers" && !strings.EqualFold(name, "Accept") && !strings.EqualFold(name, "Content-Type") {
				field = "credential"
			}
			clean[name] = sanitizeMCP(item, field, variable+"_"+variableCharacters.ReplaceAllString(strings.ToUpper(name), "_"))
		}
		return clean
	case []any:
		clean := make([]any, len(v))
		for i, item := range v {
			field := key
			if i > 0 {
				if flag, ok := v[i-1].(string); ok && strings.HasPrefix(flag, "-") && !strings.Contains(flag, "=") && mcpCredentialKey.MatchString(flag) {
					field = "credential"
				}
			}
			clean[i] = sanitizeMCP(item, field, variable+"_"+strconv.Itoa(i))
		}
		return clean
	case string:
		if v == "" {
			return v
		}
		if key == "url" {
			if u, err := url.Parse(v); err == nil {
				if u.User != nil {
					return "${" + variable + "}"
				}
				query := u.Query()
				changed := u.Fragment != ""
				u.Fragment = ""
				for name := range query {
					if mcpCredentialKey.MatchString(name) && !mcpCredentialReference.MatchString(query.Get(name)) {
						query.Set(name, "${"+variable+"_"+variableCharacters.ReplaceAllString(strings.ToUpper(name), "_")+"}")
						changed = true
					}
				}
				if changed {
					u.RawQuery = query.Encode()
					return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(u.String(), "%24", "$"), "%7B", "{"), "%7D", "}")
				}
			}
		}
		if mcpReference(v) && (!mcpCredentialKey.MatchString(key) || mcpCredentialReference.MatchString(v)) {
			return v
		}
		if mcpCredentialKey.MatchString(key) || ScanText(v) == "credential_literal" {
			if strings.HasPrefix(v, "Bearer ") {
				return "Bearer ${" + variable + "}"
			}
			return "${" + variable + "}"
		}
		if key == "args" && strings.HasPrefix(v, "-") {
			if flag, _, ok := strings.Cut(v, "="); ok && mcpCredentialKey.MatchString(flag) {
				return flag + "=${" + variable + "}"
			}
		}
		return v
	default:
		if value != nil && mcpCredentialKey.MatchString(key) {
			return "${" + variable + "}"
		}
		return v
	}
}

func validateMCPEntry(name string, raw []byte) error {
	var config map[string]any
	if !mcpName.MatchString(name) || len(raw) > 64<<10 || json.Unmarshal(raw, &config) != nil || len(config) == 0 {
		return problem(400, "invalid_platform_capabilities")
	}
	var inspect func(any, string) bool
	inspect = func(v any, key string) bool {
		switch item := v.(type) {
		case map[string]any:
			for k, val := range item {
				if !inspect(val, k) {
					return false
				}
			}
		case []any:
			for _, val := range item {
				if !inspect(val, key) {
					return false
				}
			}
		case string:
			finding := ScanText(item)
			if key == "url" && finding == "credential_assignment" {
				if parsed, err := url.Parse(item); err == nil && parsed.User == nil {
					finding = ""
				}
			}
			if finding != "" || (mcpCredentialKey.MatchString(key) && item != "" && !mcpReference(item)) {
				return false
			}
		}
		return true
	}
	if !inspect(config, "") {
		return problem(400, "private_content_detected")
	}
	if !reflect.DeepEqual(config, sanitizeMCP(config, "", "MCP_CREDENTIAL")) {
		return problem(400, "private_content_detected")
	}
	return nil
}
