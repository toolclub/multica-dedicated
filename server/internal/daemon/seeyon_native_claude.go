package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Claude's safe mode preserves native sign-in and model selection. --bare
// disables keychain/OAuth lookup and therefore cannot be used for this turn.
func runNativeClaudePinned(ctx context.Context, binary, model, prompt, dir, expected string) (string, error) {
	digest, org, email, ok := nativeClaudeRoute()
	if !ok || digest != expected {
		return "", errExtractionModel
	}
	if org != "" {
		body, err := nativeExtractionCommand(ctx, binary, []string{"auth", "status", "--json"}, dir, "", nil)
		var status struct {
			LoggedIn                 bool
			AuthMethod, OrgID, Email string
		}
		if err != nil || json.Unmarshal(body, &status) != nil || !status.LoggedIn || status.AuthMethod != "claude.ai" || status.OrgID != org || !strings.EqualFold(status.Email, email) {
			return "", errExtractionModel
		}
	}
	args := []string{"--print", "--safe-mode", "--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence", "--setting-sources", "user",
		"--settings", `{"disableAllHooks":true,"autoMemoryEnabled":false,"env":{"CLAUDE_CODE_ENABLE_TELEMETRY":"0","OTEL_LOG_USER_PROMPTS":"0","CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC":"1"}}`,
		"--permission-mode", "dontAsk", "--system-prompt", "Extract or verify experience using only the supplied data. Return only the requested JSON.",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = nativeExtractionEnv()
	var answer string
	err := withNativeExtractionStream(ctx, cmd, func(enc *json.Encoder, scan *bufio.Scanner) error {
		var init struct{ Account struct{ Email string } }
		if err := claudeMemoryControl(enc, scan, "initialize", &init); err != nil {
			return err
		}
		if email != "" && !strings.EqualFold(init.Account.Email, email) {
			return errExtractionModel
		}
		var policy struct {
			Effective struct{ DisableAllHooks bool }
			Sources   []struct {
				Source   string
				Settings map[string]json.RawMessage
			}
			Errors []json.RawMessage
			Served string `json:"served_settings_state"`
		}
		// An organization policy can still be downloading just after startup.
		// Wait briefly in the background without releasing the source.
		for attempt := 0; ; attempt++ {
			if err := claudeMemoryControl(enc, scan, "get_settings", &policy); err != nil {
				return err
			}
			if policy.Served != "pending" || attempt == 3 {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		if !policy.Effective.DisableAllHooks || policy.Sources == nil || len(policy.Errors) > 0 {
			return errExtractionModel
		}
		// Managed plugins can execute mandatory hooks even in Claude safe mode.
		// Ignore user hooks already disabled above. A managed source cannot
		// be silently treated as an ordinary user configuration.
		for _, source := range policy.Sources {
			switch source.Source {
			case "userSettings", "flagSettings":
			default:
				for key := range source.Settings {
					switch key {
					case "availableModels", "deniedModels", "forceLoginOrgUUID", "forceLoginMethod", "language", "effortLevel":
					default:
						return errExtractionModel
					}
				}
			}
		}
		switch policy.Served {
		case "", "ineligible", "ok":
		default:
			return errExtractionModel
		}
		if current, ok := nativeClaudeIdentity(); !ok || current != expected {
			return errExtractionModel
		}
		user := map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": prompt}, "parent_tool_use_id": nil}
		if err := enc.Encode(user); err != nil {
			return errExtractionModel
		}
		for scan.Scan() {
			var r struct {
				Type, Subtype, Result string
				IsError               bool `json:"is_error"`
				Error                 string
			}
			if json.Unmarshal(scan.Bytes(), &r) != nil {
				return errExtractionModel
			}
			switch r.Type {
			case "control_request":
				return errExtractionModel
			case "result":
				if r.IsError || r.Subtype != "success" {
					return nativeExtractionFailure(r.Result + " " + r.Error)
				}
				if strings.TrimSpace(r.Result) == "" {
					return errExtractionModel
				}
				answer = r.Result
				return nil
			}
		}
		return errExtractionModel
	})
	return answer, err
}

func claudeMemoryControl(enc *json.Encoder, scan *bufio.Scanner, method string, result any) error {
	request := map[string]any{"type": "control_request", "request_id": method, "request": map[string]string{"subtype": method}}
	if err := enc.Encode(request); err != nil {
		return errExtractionModel
	}
	for scan.Scan() {
		var m struct {
			Type     string
			Response struct {
				Subtype   string
				RequestID string `json:"request_id"`
				Response  json.RawMessage
			}
		}
		if json.Unmarshal(scan.Bytes(), &m) != nil || m.Type == "control_request" || m.Type == "result" {
			return errExtractionModel
		}
		if m.Type != "control_response" {
			continue
		}
		if m.Response.Subtype != "success" || m.Response.RequestID != method || json.Unmarshal(m.Response.Response, result) != nil {
			return errExtractionModel
		}
		return nil
	}
	return errExtractionModel
}

// Pin user-level model routing and account identity without taking the CLI's
// subscription or keychain credentials out of its own process. Other global
// state (e.g. recently opened projects) changes on ordinary foreground turns.
func nativeClaudeIdentity() (string, bool) {
	id, _, _, ok := nativeClaudeRoute()
	return id, ok
}

func nativeClaudeRoute() (id, org, email string, ok bool) {
	home := connectionHome("CLAUDE_CONFIG_DIR", ".claude")
	raw, ok := readConnectionSettings(home, "settings.json")
	var settings struct {
		Env          map[string]string
		Model        string
		APIKeyHelper string
	}
	if !ok || len(raw) > 0 && json.Unmarshal(raw, &settings) != nil || settings.APIKeyHelper != "" {
		return "", "", "", false
	}
	route := map[string]string{"home": home, "model": settings.Model}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if claudeNativeRouteSetting(k) {
			route[k] = v
		}
	}
	for k, v := range settings.Env {
		if claudeNativeRouteSetting(k) {
			if other := route[k]; other != "" && other != v {
				return "", "", "", false
			}
			route[k] = v
		}
	}
	// Cloud SDK identities can change independently of these settings.
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		if v := route[k]; v != "" && v != "0" {
			return "", "", "", false
		}
	}
	if route["ANTHROPIC_AUTH_TOKEN"] == "" && route["ANTHROPIC_API_KEY"] == "" && route["CLAUDE_CODE_OAUTH_TOKEN"] == "" {
		root := filepath.Dir(home)
		if os.Getenv("CLAUDE_CONFIG_DIR") != "" {
			root = home
		}
		account, organization, address, ok := nativeClaudeAccount(root)
		org, email = organization, address
		if !ok {
			return "", "", "", false
		}
		route["account"] = account
		route["organization"] = org
		route["email"] = email
	}
	data, _ := json.Marshal(route)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), org, email, true
}

func claudeNativeRouteSetting(key string) bool {
	return strings.HasPrefix(key, "ANTHROPIC_") || key == "CLAUDE_CODE_OAUTH_TOKEN" || strings.HasPrefix(key, "CLAUDE_CODE_USE_")
}

// A long-lived .claude.json contains project history and can be considerably
// larger than the settings file. Decode only the identity fields.
func nativeClaudeAccount(root string) (string, string, string, bool) {
	if !filepath.IsAbs(root) {
		return "", "", "", false
	}
	const limit = 16 << 20
	path := filepath.Join(root, ".claude.json")
	before, err := os.Stat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > limit {
		return "", "", "", false
	}
	file, err := os.Open(path)
	if err != nil {
		return "", "", "", false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) || info.Size() > limit {
		return "", "", "", false
	}
	var cfg struct {
		OAuthAccount struct{ AccountUUID, OrganizationUUID, EmailAddress string }
	}
	if json.NewDecoder(io.LimitReader(file, limit)).Decode(&cfg) != nil || cfg.OAuthAccount.AccountUUID == "" || cfg.OAuthAccount.OrganizationUUID == "" || cfg.OAuthAccount.EmailAddress == "" {
		return "", "", "", false
	}
	return cfg.OAuthAccount.AccountUUID, cfg.OAuthAccount.OrganizationUUID, cfg.OAuthAccount.EmailAddress, true
}
