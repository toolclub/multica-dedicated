package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentAppOnlyMcpRetainsUnrelatedRuntimeServers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte("[mcp_servers.local_docs]\ncommand = \"test-created-command\"\n[mcp_servers.figma]\nurl = \"https://runtime.example/mcp\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	raw := d.mergeSeeyonRuntimeMcp("codex", "", json.RawMessage(`{"mcpServers":{"figma":{"type":"http","url":"https://mcp.figma.com/mcp","enabled_tools":["whoami"]}}}`), nil)
	var document struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if document.Servers["local_docs"]["command"] != "test-created-command" {
		t.Fatal("app-only config discarded an unrelated runtime server")
	}
	if document.Servers["figma"]["url"] != "https://mcp.figma.com/mcp" {
		t.Fatal("runtime credentials shadowed the explicitly bound app")
	}
}
