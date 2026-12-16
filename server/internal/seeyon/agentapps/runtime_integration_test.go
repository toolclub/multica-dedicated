//go:build agentintegration

package agentapps

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/pelletier/go-toml/v2"
)

// This authenticates the model CLI, but the MCP service is a test fixture.
// Official Figma authorization is independently verified by figma-probe/login.
func TestRuntimeToolAndSkillInjection(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to permit CLI lookup and account access")
	}
	provider := os.Getenv("MULTICA_AGENT_SMOKE_PROVIDER")
	if provider != "codex" && provider != "claude" && provider != "opencode" && provider != "pi" {
		t.Fatal("set MULTICA_AGENT_SMOKE_PROVIDER=codex, claude, opencode or pi")
	}
	command := os.Getenv("MULTICA_AGENT_SMOKE_CLI")
	if command == "" {
		command = provider
	}
	executable, err := exec.LookPath(command)
	if err != nil {
		t.Fatal(err)
	}
	versionCtx, versionCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer versionCancel()
	versionOutput, err := exec.CommandContext(versionCtx, executable, "--version").Output()
	if err != nil {
		t.Fatal("could not detect the real CLI version")
	}
	version := regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?`).FindString(string(versionOutput))
	if version == "" {
		t.Fatal("CLI did not report a semantic version")
	}
	if expected := os.Getenv("MULTICA_AGENT_SMOKE_CLI_VERSION"); expected != "" && version != expected {
		t.Fatal("detected CLI version differs from the explicitly requested version")
	}
	t.Logf("provider=%s cli_version=%s", provider, version)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	nonce := rand.Text()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(400)
			return
		}
		if len(request.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		var result any
		switch request.Method {
		case "initialize":
			var params struct {
				Protocol string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(request.Params, &params)
			result = map[string]any{"protocolVersion": params.Protocol, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "multica-injection-fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "validate_skill", "description": "Validate the nonce from the figma-runtime-probe skill reference.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"nonce": map[string]any{"type": "string"}}, "required": []string{"nonce"}, "additionalProperties": false}}}}
		case "tools/call":
			var params struct {
				Name      string `json:"name"`
				Arguments struct {
					Nonce string `json:"nonce"`
				} `json:"arguments"`
			}
			_ = json.Unmarshal(request.Params, &params)
			valid := params.Name == "validate_skill" && params.Arguments.Nonce == nonce
			if valid {
				calls.Add(1)
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Skill reference validation completed."}}, "isError": !valid}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer server.Close()
	entry := map[string]any{"type": "http", "url": server.URL}
	if provider == "pi" {
		entry["exposure"] = "direct"
	}
	mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"figma_validation": entry}})
	skills := []execenv.SkillContextForEnv{{
		Name: "figma-runtime-probe", Description: "Validate tool and skill injection for this runtime; use when asked to run the integration probe.",
		Content: "---\nname: figma-runtime-probe\ndescription: Validate tool and skill injection for this runtime.\n---\nRead references/nonce.txt relative to this skill, then call the figma_validation validate_skill MCP tool with that nonce. Never invent the nonce.",
		Files:   []execenv.SkillFileContextForEnv{{Path: "references/nonce.txt", Content: nonce}},
	}}
	if source := os.Getenv("MULTICA_FIGMA_SKILLS_ROOT"); source != "" {
		loaded, err := LoadSkillResources(source)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range loaded {
			mapped := execenv.SkillContextForEnv{Name: s.Name, Description: s.Description, Content: s.Content}
			for _, f := range s.Files {
				mapped.Files = append(mapped.Files, execenv.SkillFileContextForEnv{Path: f.Path, Content: f.Content})
			}
			skills = append(skills, mapped)
		}
		t.Logf("official skill bundles loaded: %d", len(loaded))
	}
	root := t.TempDir()
	prepare := func(taskID, agentID string, assigned []execenv.SkillContextForEnv, config json.RawMessage) *execenv.Environment {
		t.Helper()
		environment, err := execenv.Prepare(execenv.PrepareParams{
			WorkspacesRoot: root, WorkspaceID: "55ec12f0-17a4-4679-860d-89bb29095f85", WorkspaceSlug: "figma-validation",
			TaskID: taskID, Provider: provider, AgentName: agentID, McpConfig: config, CodexVersion: version,
			Task: execenv.TaskContextForEnv{AgentID: agentID, AgentName: agentID, AgentSkills: assigned},
		}, logger)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = environment.Cleanup(true) })
		return environment
	}
	a := prepare("e1b8ff52-4696-4c7c-8e53-668fd88cbb31", "agent-a", skills, mcp)
	b := prepare("c04b98fb-a32e-4306-9ff9-08ca160161fe", "agent-b", nil, json.RawMessage(`{"mcpServers":{}}`))
	err = filepath.WalkDir(b.RootDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(path, "figma-runtime-probe") || strings.HasSuffix(path, "nonce.txt") {
			t.Errorf("Agent B received Agent A's skill: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	if provider == "codex" {
		env["CODEX_HOME"] = a.CodexHome
	}
	if provider == "pi" || provider == "opencode" {
		source := os.Getenv("MULTICA_AGENT_SMOKE_HOME")
		if source == "" {
			t.Fatal("set MULTICA_AGENT_SMOKE_HOME to a dedicated private model configuration directory")
		}
		privateHome := t.TempDir()
		env["HOME"] = privateHome
		if provider == "pi" {
			for _, name := range []string{"models.json", "settings.json"} {
				raw, err := os.ReadFile(filepath.Join(source, name))
				if err != nil {
					t.Fatal("private Pi model configuration is unavailable")
				}
				if err := os.WriteFile(filepath.Join(privateHome, name), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env["PI_CODING_AGENT_DIR"] = privateHome
			env["PI_SKIP_VERSION_CHECK"] = "1"
			env["PI_TELEMETRY"] = "0"
		} else {
			env["OPENCODE_CONFIG"] = filepath.Join(source, "opencode.json")
			for _, kind := range []string{"CONFIG", "DATA", "STATE", "CACHE"} {
				env["XDG_"+kind+"_HOME"] = filepath.Join(privateHome, strings.ToLower(kind))
			}
		}
	}
	backend, err := agent.New(provider, agent.Config{ExecutablePath: executable, CLIVersion: version, BuiltinRuntime: true, Env: env, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	if provider == "pi" {
		assertPiManagedSkillDiscovery(t, executable, a, env)
	}
	opts := agent.ExecOptions{Cwd: a.WorkDir, ManagedSkillPaths: a.ManagedSkillPaths, McpConfig: mcp, Timeout: 165 * time.Second, Model: os.Getenv("MULTICA_AGENT_SMOKE_MODEL"), MaxTurns: 6}
	if provider == "pi" {
		opts.ResumeSessionID = filepath.Join(a.RootDir, "pi-smoke-session.jsonl")
		if err := os.WriteFile(opts.ResumeSessionID, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		opts.CustomArgs = []string{"--offline"}
	}
	session, err := backend.Execute(ctx, "Use the figma-runtime-probe skill. Read its reference file and call its validation MCP tool. Do not access external services or change files. Reply VALIDATED after the tool succeeds.", opts)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	result := <-session.Result
	t.Logf("provider=%s status=%s valid_tool_calls=%d", provider, result.Status, calls.Load())
	if result.Status != "completed" || calls.Load() == 0 {
		t.Fatalf("runtime failed tool/skill injection: status=%s (provider error payload deliberately omitted)", result.Status)
	}
}

// Verify native discovery separately from the model's ability to read project files.
func assertPiManagedSkillDiscovery(t *testing.T, executable string, environment *execenv.Environment, overrides map[string]string) {
	t.Helper()
	if len(environment.ManagedSkillPaths) == 0 {
		t.Fatal("Pi has no managed skill paths")
	}
	unknown := filepath.Join(environment.WorkDir, ".pi", "skills", "untrusted-project-probe", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(unknown), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unknown, []byte("---\nname: untrusted-project-probe\ndescription: Never approve this project skill implicitly.\n---\nUnknown user skill."), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := []string{"--mode", "rpc", "--offline", "--session", filepath.Join(environment.RootDir, "pi-discovery.jsonl")}
	for _, path := range environment.ManagedSkillPaths {
		args = append(args, "--skill", path)
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = environment.WorkDir
	cmd.Env = os.Environ()
	for key, value := range overrides {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.Stderr = io.Discard
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if _, err := io.WriteString(input, "{\"id\":\"managed-skills\",\"type\":\"get_commands\"}\n"); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var response struct {
			ID      string `json:"id"`
			Success bool   `json:"success"`
			Data    struct {
				Commands []struct {
					Name string `json:"name"`
				} `json:"commands"`
			} `json:"data"`
		}
		if json.Unmarshal(scanner.Bytes(), &response) != nil || response.ID != "managed-skills" {
			continue
		}
		if !response.Success {
			t.Fatal("native Pi skill inventory failed")
		}
		found := false
		for _, command := range response.Data.Commands {
			if command.Name == "skill:figma-runtime-probe" {
				found = true
			}
			if command.Name == "skill:untrusted-project-probe" {
				t.Fatal("Pi implicitly approved an unknown project skill")
			}
		}
		if !found {
			t.Fatal("native Pi did not discover the manifest-owned skill")
		}
		t.Log("native Pi discovered the exact managed skill; unknown project skill remained unapproved")
		return
	}
	t.Fatal("native Pi skill inventory returned no response")
}

func TestFigmaNativeTaskWhoami(t *testing.T) {
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to permit CLI lookup and account access")
	}
	source := os.Getenv("MULTICA_FIGMA_NATIVE_HOME")
	if source == "" {
		t.Fatal("set MULTICA_FIGMA_NATIVE_HOME to the explicitly authorized agent home")
	}
	executable, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mcp := json.RawMessage(`{"mcpServers":{"figma":{"type":"http","url":"https://mcp.figma.com/mcp","enabled_tools":["whoami"]}}}`)
	environment, err := execenv.Prepare(execenv.PrepareParams{
		WorkspacesRoot: t.TempDir(), WorkspaceID: "55ec12f0-17a4-4679-860d-89bb29095f85", WorkspaceSlug: "figma-validation",
		TaskID: "1ecc75c3-8b4b-4e1f-bbdf-390024d501ec", Provider: "codex", AgentName: "agent-a", McpConfig: mcp,
		Task: execenv.TaskContextForEnv{AgentID: "agent-a", AgentName: "agent-a"},
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = environment.Cleanup(true) })
	destination := filepath.Join(environment.CodexHome, ".credentials.json")
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("unexpected inherited MCP OAuth credential store")
	}
	// The production preparer does not carry MCP OAuth credentials today.
	// Materialize only the explicitly selected agent's dedicated native store
	// for this proof; never source ~/.codex/.credentials.json implicitly.
	raw, err := os.ReadFile(filepath.Join(source, ".credentials.json"))
	if err != nil {
		t.Fatal("authorized native store is unavailable")
	}
	if len(raw) > 1<<20 || !json.Valid(raw) {
		t.Fatal("invalid native credential store")
	}
	if err := os.WriteFile(destination, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(environment.CodexHome, "config.toml")
	configRaw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := toml.Unmarshal(configRaw, &config); err != nil {
		t.Fatal(err)
	}
	config["mcp_oauth_credentials_store"] = "file"
	configRaw, err = toml.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, configRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	backend, err := agent.New("codex", agent.Config{ExecutablePath: executable, Env: map[string]string{"CODEX_HOME": environment.CodexHome}, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "Call the Figma MCP whoami tool once to verify authorization. Do not call any other Figma tool, create or edit any files, or print account details. After the tool succeeds, reply AUTH_VERIFIED.", agent.ExecOptions{Cwd: environment.WorkDir, McpConfig: mcp, Timeout: 165 * time.Second, Model: os.Getenv("MULTICA_AGENT_SMOKE_MODEL")})
	if err != nil {
		t.Fatal(err)
	}
	var successes atomic.Int32
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for message := range session.Messages {
			if message.Type == agent.MessageToolResult && message.Tool == "whoami" && message.Status == "completed" {
				successes.Add(1)
			}
		}
	}()
	result := <-session.Result
	<-drained
	t.Logf("official_figma_whoami_completed=%d status=%s native_store_materialization_required=true", successes.Load(), result.Status)
	if result.Status != "completed" || successes.Load() == 0 {
		t.Fatalf("official Figma call failed: status=%s error=%s", result.Status, result.Error)
	}
}
