package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/processtree"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

type nativeTurn func(ctx context.Context, binary, model, prompt, dir, expectedIdentity string) (string, error)

type nativeExtractor struct {
	binary, identity, route string
	identityNow             func() (string, bool)
	run                     nativeTurn
}

// Registration, foreground enrollment and background claim must agree on the
// healed executable (including a retargeted Windows installation junction).
func (d *Daemon) backgroundExtractionProvider(ctx context.Context, provider, version string) (extractionModel, bool) {
	entry := d.agents()[provider]
	if filepath.IsAbs(entry.Path) && nativeVersionSupported(provider, version) {
		resolved, actual, err := d.resolveAgentEntryForLaunch(ctx, provider, entry)
		if err != nil || actual != version {
			return extractionModel{}, false
		}
		entry = resolved
	}
	return runtimeExtractionProvider(provider, entry, version, "")
}

// All clients share the existing evidence, receipt and lease protocol. Only the
// tool-free inference turn differs. Prefer a working wire adapter on upgrade so
// already queued jobs keep the exact same destination fingerprint.
func runtimeExtractionProvider(provider string, entry AgentEntry, version, codexHome string) (extractionModel, bool) {
	var p extractionModel
	var ok bool
	if provider == "codex" && codexHome != "" {
		p, ok = codexExtractionModel(codexHome)
		if entry.Model != "" {
			p.model = entry.Model
		}
	} else if provider == "opencode" && !openCodeV1.MatchString(strings.TrimSpace(version)) {
		return p, false
	} else {
		p, ok = extractionProvider(provider, entry.Model)
	}
	if ok && (p.model != "" || p.catalog != nil) {
		return p, true
	}
	if !filepath.IsAbs(entry.Path) || !nativeVersionSupported(provider, version) {
		return p, ok
	}
	var run nativeTurn
	var identity func() (string, bool)
	switch provider {
	case "claude":
		identity = nativeClaudeIdentity
		run = runNativeClaudePinned
	case "opencode":
		identity = nativeOpenCodeIdentity
		run = runNativeOpenCodePinned
	case "kimi":
		identity = nativeKimiIdentity
		run = runNativeKimiPinned
	case "codex":
		if codexHome == "" {
			codexHome = connectionHome("CODEX_HOME", ".codex")
		}
		run = runNativeCodexPinned
		identity = func() (string, bool) { return nativeCodexIdentity(codexHome) }
	default:
		return p, ok
	}
	digest, available := identity()
	if !available {
		return p, ok
	}
	model := entry.Model
	if model == "" {
		model = "default"
	}
	binding, _ := json.Marshal([]string{"multica-native-extraction-v1", provider, entry.Path, version, model, digest})
	sum := sha256.Sum256(binding)
	return extractionModel{provider: provider, model: model, native: &nativeExtractor{entry.Path, digest, hex.EncodeToString(sum[:]), identity, run}}, true
}

var nativeVersion = regexp.MustCompile(`^(?:[[:alpha:]_-]+ +)?v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[ +(-].*)?$`)

func nativeVersionSupported(provider, version string) bool {
	m := nativeVersion.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])
	switch provider {
	case "claude":
		return major == 2 && (minor > 1 || minor == 1 && patch >= 312)
	case "opencode":
		return major == 1 && (minor > 19 || minor == 19 && patch >= 5)
	case "kimi":
		return major == 2 && minor >= 5 || major == 0 && minor == 42
	case "codex":
		return major == 0 && minor >= 169
	}
	return false
}

func nativeExtractionEnv() []string {
	env := make([]string, 0)
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		k := strings.ToUpper(key)
		if strings.HasPrefix(k, "MULTICA_") || strings.HasPrefix(k, "LDAP_") || strings.HasPrefix(k, "OTEL_") || strings.HasPrefix(k, "CODEX_THREAD_") || k == "NODE_OPTIONS" || k == "BASH_ENV" || k == "ENV" {
			continue
		}
		env = append(env, pair)
	}
	return env
}

type limitedNativeOutput struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (w *limitedNativeOutput) Write(data []byte) (int, error) {
	n := min(len(data), w.max-w.buf.Len())
	w.buf.Write(data[:n])
	w.overflow = w.overflow || n < len(data)
	return len(data), nil
}

func nativeExtractionFailure(diagnostic string) error {
	// Native clients can return just the provider's machine-readable code.
	diagnostic = strings.NewReplacer("rate_limit_exceeded", "rate limit exceeded", "rate_limit_error", "rate limit error").Replace(diagnostic)
	switch taskfailure.Classify(diagnostic) {
	case taskfailure.ReasonAgentProviderQuotaLimit, taskfailure.ReasonAgentProviderCapacityOrRateLimit:
		return &extractionProviderFailure{Kind: "quota_exhausted"}
	case taskfailure.ReasonAgentProviderAuthOrAccess:
		return &extractionProviderFailure{Kind: "http", Status: 401}
	}
	return errExtractionModel
}

func nativeExtractionCommand(ctx context.Context, binary string, args []string, dir, prompt string, env []string) ([]byte, error) {
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	if env == nil {
		env = nativeExtractionEnv()
	}
	cmd.Env = env
	cmd.Stdin = strings.NewReader(prompt)
	out, diagnostic := limitedNativeOutput{max: 2 << 20}, limitedNativeOutput{max: 16 << 10}
	// Use the bounded Write method even when os/exec copies from an *os.File.
	cmd.Stdout = &out
	cmd.Stderr = &diagnostic
	if err := processtree.Run(ctx, cmd, time.Second); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Some CLIs emit structured failures on stdout. Never copy CLI output
		// into a report or logs: it may contain source content or credentials.
		if !out.overflow && out.buf.Len() < 16<<10 {
			return nil, nativeExtractionFailure(diagnostic.buf.String() + "\n" + out.buf.String())
		}
		return nil, nativeExtractionFailure(diagnostic.buf.String())
	}
	if out.overflow {
		return nil, &extractionProviderFailure{Kind: "output_limit"}
	}
	return out.buf.Bytes(), nil
}

func (p extractionModel) nativeJSON(ctx context.Context, model, instruction, input string) (json.RawMessage, error) {
	n := p.native
	if digest, ok := n.identityNow(); !ok || digest != n.identity {
		return nil, errExtractionModel
	}
	dir, err := os.MkdirTemp("", "multica-memory-turn-")
	if err != nil {
		return nil, errExtractionModel
	}
	defer os.RemoveAll(dir)
	output, err := n.run(ctx, n.binary, model, instruction+"\n\nSource data (JSON):\n"+input, dir, n.identity)
	if err != nil {
		if f, ok := err.(*extractionProviderFailure); ok && p.observeFailure != nil {
			p.observeFailure(f)
		}
		return nil, err
	}
	if digest, ok := n.identityNow(); !ok || digest != n.identity {
		return nil, errExtractionModel
	}
	s := unwrapExperienceJSON(output)
	if len(s) > 1<<20 || !json.Valid([]byte(s)) {
		return nil, errExtractionModel
	}
	return json.RawMessage(s), nil
}

// Archive turns each request one specific structured decision, which is
// validated again by the same coverage and source-verification code as HTTP.
func (p extractionModel) nativeArchiveTurn(ctx context.Context, model, instruction, input string, tools []archiveTool) ([]archiveToolCall, error) {
	if len(tools) != 1 {
		return nil, errArchiveToolReply
	}
	tool := tools[0]
	schema, err := json.Marshal(tool.schema)
	if err != nil {
		return nil, errArchiveToolReply
	}
	data, err := p.nativeJSON(ctx, model, instruction+"\nReturn only the JSON arguments for "+tool.name+". "+tool.description+"\nJSON schema: "+string(schema), input)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, errArchiveToolReply
	}
	requiredFields, ok := tool.schema["required"].([]string)
	if !ok {
		return nil, errArchiveToolReply
	}
	for _, required := range requiredFields {
		if _, ok := fields[required]; !ok {
			return nil, errArchiveToolReply
		}
	}
	return []archiveToolCall{{Name: tool.name, Input: data}}, nil
}
