package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Read only the subscription principal for a route. Codex owns refresh and
// transport. An API-key gateway continues to use the existing Responses path.
func nativeCodexRoute(home string) (identity, model string, ok bool) {
	raw, ok := readConnectionSettings(home, "config.toml")
	if !ok {
		return "", "", false
	}
	var cfg map[string]any
	if len(raw) > 0 && toml.Unmarshal(raw, &cfg) != nil {
		return "", "", false
	}
	for _, k := range []string{"profile", "openai_base_url", "chatgpt_base_url", "forced_chatgpt_workspace_id", "forced_login_method", "model_catalog_json"} {
		if _, set := cfg[k]; set {
			return "", "", false
		}
	}
	if providers, found := cfg["model_providers"]; found {
		routes, ok := providers.(map[string]any)
		if !ok || routes["openai"] != nil {
			return "", "", false
		}
	}
	if p := cfg["model_provider"]; p != nil && p != "openai" {
		return "", "", false
	}
	if store := cfg["cli_auth_credentials_store"]; store != nil && store != "file" {
		return "", "", false
	}
	for _, key := range []string{"OPENAI_BASE_URL", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_AUTHAPI_BASE_URL", "CODEX_CHATGPT_BASE_URL", "CODEX_HOME_PROFILE", "CODEX_ACCESS_TOKEN"} {
		if os.Getenv(key) != "" {
			return "", "", false
		}
	}
	raw, ok = readConnectionSettings(home, "auth.json")
	if !ok {
		return "", "", false
	}
	var a struct {
		Mode   string `json:"auth_mode"`
		Tokens struct {
			Account string `json:"account_id"`
			ID      string `json:"id_token"`
		}
	}
	if json.Unmarshal(raw, &a) != nil || a.Mode != "chatgpt" || a.Tokens.Account == "" {
		return "", "", false
	}
	seg := strings.Split(a.Tokens.ID, ".")
	if len(seg) != 3 {
		return "", "", false
	}
	claims, err := base64.RawURLEncoding.DecodeString(seg[1])
	var c struct {
		Identity struct {
			Account string `json:"chatgpt_account_id"`
			User    string `json:"chatgpt_user_id"`
			UserID  string `json:"user_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if err != nil || json.Unmarshal(claims, &c) != nil || c.Identity.Account != a.Tokens.Account {
		return "", "", false
	}
	model, _ = cfg["model"].(string)
	user := c.Identity.User
	if user == "" {
		user = c.Identity.UserID
	}
	if user == "" {
		return "", "", false
	}
	return codexSubscriptionFingerprint(a.Tokens.Account, user, model), model, true
}

func codexSubscriptionFingerprint(account, user, model string) string {
	data, _ := json.Marshal([]string{"codex-native-sample-v1", account, user, model})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func nativeCodexIdentity(home string) (string, bool) {
	id, _, ok := nativeCodexRoute(home)
	return id, ok
}

func runNativeCodexPinned(ctx context.Context, binary, model, prompt, dir, expected string) (string, error) {
	shared := connectionHome("CODEX_HOME", ".codex")
	identity, configured, ok := nativeCodexRoute(shared)
	if !ok || identity != expected {
		return "", errExtractionModel
	}
	if model == "" || model == "default" {
		model = configured
	}
	private, err := os.MkdirTemp(dir, "codex-sample-")
	if err != nil {
		return "", errExtractionModel
	}
	defer os.RemoveAll(private)
	// Codex resolves auth.json symlinks before its atomic refresh write.
	// Share its file lock as well, so a parallel refresh serializes with the
	// original CLI. No bearer token is exported or copied by Multica.
	for _, name := range []string{"auth.json", "auth.lock"} {
		if err = os.Symlink(filepath.Join(shared, name), filepath.Join(private, name)); err != nil {
			return "", errExtractionModel
		}
	}
	cmd := exec.Command(binary, "app-server", "--listen", "stdio://", "-c", `cli_auth_credentials_store="file"`, "-c", `web_search="disabled"`, "-c", "analytics.enabled=false", "--disable", "apps", "--disable", "hooks", "--disable", "image_generation")
	cmd.Dir = dir
	for _, v := range nativeExtractionEnv() {
		k, _, _ := strings.Cut(v, "=")
		if k != "HOME" && k != "USERPROFILE" && !strings.HasPrefix(k, "CODEX_") && !strings.HasPrefix(k, "OPENAI_") && !strings.HasPrefix(k, "XDG_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "CODEX_HOME="+private, "HOME="+private, "USERPROFILE="+private)
	return nativeCodexSample(ctx, cmd, model, prompt, func(account, user string) bool {
		current, ok := nativeCodexIdentity(shared)
		return ok && current == identity && codexSubscriptionFingerprint(account, user, configured) == identity
	})
}

// thread/sample intercepts response items before the tool loop. On a tool
// call it returns null text. Its source must be persistent and have a prior
// turn, so create one in this call's disposable CODEX_HOME. The bootstrap
// command is constant. Never load a human session or run a normal model turn.
func nativeCodexSample(ctx context.Context, cmd *exec.Cmd, model, prompt string, sameRoute func(account, user string) bool) (string, error) {
	var answer string
	err := withNativeExtractionStream(ctx, cmd, func(enc *json.Encoder, scan *bufio.Scanner) error {
		var err error
		answer, err = codexSampleConversation(enc, scan, cmd.Dir, model, prompt, sameRoute)
		return err
	})
	return answer, err
}

func codexSampleConversation(enc *json.Encoder, scan *bufio.Scanner, dir, model, prompt string, sameRoute func(account, user string) bool) (string, error) {
	var id int
	var completed string
	var cleanBootstrap bool
	call := func(method string, params any, result any) error {
		id++
		if err := enc.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return errExtractionModel
		}
		seen := false
		for scan.Scan() {
			var m struct {
				ID     int
				Method string
				Error  *struct{ Message string }
				Result json.RawMessage
				Params struct {
					Turn struct{ ID, Status string }
					Item struct {
						Type, Status, Source, AggregatedOutput string
						ExitCode                               *int
					}
				}
			}
			if json.Unmarshal(scan.Bytes(), &m) != nil {
				return errExtractionModel
			}
			if m.ID != 0 && m.Method != "" {
				return errExtractionModel
			}
			if method == "thread/shellCommand" && m.Method == "item/completed" {
				i := m.Params.Item
				if i.Type != "commandExecution" || i.Status != "completed" || i.Source != "userShell" || i.ExitCode == nil || *i.ExitCode != 0 || strings.TrimSpace(i.AggregatedOutput) != "ready" {
					return errExtractionModel
				}
				cleanBootstrap = true
			}
			if m.Method == "turn/completed" {
				if m.Params.Turn.Status != "completed" {
					return errExtractionModel
				}
				completed = m.Params.Turn.ID
			}
			if m.ID == id {
				if m.Error != nil {
					return nativeExtractionFailure(m.Error.Message)
				}
				if result != nil && json.Unmarshal(m.Result, result) != nil {
					return errExtractionModel
				}
				seen = true
			}
			if seen && (method != "thread/shellCommand" || completed != "") {
				return nil
			}
		}
		return errExtractionModel
	}
	if err := call("initialize", map[string]any{"clientInfo": map[string]string{"name": "multica-memory", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}}, nil); err != nil {
		return "", err
	}
	if enc.Encode(map[string]any{"method": "initialized", "params": map[string]any{}}) != nil {
		return "", errExtractionModel
	}
	var thread struct{ Thread struct{ ID string } }
	start := map[string]any{"cwd": dir, "sandbox": "read-only", "approvalPolicy": "never", "historyMode": "legacy", "baseInstructions": "Return only the requested structured text from the supplied evidence."}
	if model != "" {
		start["model"] = model
	}
	if err := call("thread/start", start, &thread); err != nil {
		return "", err
	}
	if thread.Thread.ID == "" {
		return "", errExtractionModel
	}
	if err := call("thread/shellCommand", map[string]any{"threadId": thread.Thread.ID, "command": "echo ready", "timeoutMs": 2000}, nil); err != nil {
		return "", err
	}
	var active struct {
		Account          struct{ Type string }
		UserID           string
		WorkspaceRouting struct{ ChatGPTAccountID string }
	}
	if err := call("account/read", map[string]any{"refreshToken": false}, &active); err != nil {
		return "", err
	}
	account, user := active.WorkspaceRouting.ChatGPTAccountID, active.UserID
	if !cleanBootstrap || active.Account.Type != "chatgpt" || !sameRoute(account, user) {
		return "", errExtractionModel
	}
	// Older samples allow 4000 prompt bytes. Inject the full, bounded source as
	// one data item into our own disposable thread. Sampling itself stays short.
	items := []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]string{"type": "input_text", "text": prompt}}}}
	if err := call("thread/inject_items", map[string]any{"threadId": thread.Thread.ID, "items": items}, nil); err != nil {
		return "", err
	}
	var result struct {
		SourceTurnID string
		Text         string
	}
	if err := call("thread/sample", map[string]any{"threadId": thread.Thread.ID, "expectedTurnId": completed, "disableMcp": true, "prompt": "Return the requested JSON from the supplied evidence. Do not use tools."}, &result); err != nil {
		return "", err
	}
	if result.SourceTurnID != completed || strings.TrimSpace(result.Text) == "" || !sameRoute(account, user) {
		return "", errExtractionModel
	}
	return result.Text, nil
}
