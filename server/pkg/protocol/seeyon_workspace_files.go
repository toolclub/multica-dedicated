package protocol

import (
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SeeyonWorkspaceFilesCapability gates deterministic, owner-authorized file IO.
const SeeyonWorkspaceFilesCapability = "seeyon-workspace-files-v1"
const SeeyonMemorySyncCapability = "seeyon-agent-memory-sync-v1"

type MemorySyncResult struct {
	Checksum    string `json:"checksum"`
	IndexPath   string `json:"index_path"`
	ConfirmedAt string `json:"confirmed_at"`
}

type WorkspaceFileResult struct {
	Path           string `json:"path"`
	Content        string `json:"content"`
	Checksum       string `json:"checksum"`
	ReadAt         string `json:"read_at"`
	Writable       bool   `json:"writable"`
	ReadonlyReason string `json:"readonly_reason"`
	Source         string `json:"source"`
	Scope          string `json:"scope"`
}

type WorkspaceFileCommand struct {
	MemoryBundle     *agentmemory.Bundle `json:"memory_bundle,omitempty"`
	MemoryChecksum   string              `json:"memory_checksum,omitempty"`
	ID               string              `json:"id"`
	AgentID          string              `json:"agent_id"`
	WorkspaceID      string              `json:"workspace_id"`
	RuntimeID        string              `json:"runtime_id"`
	Root             string              `json:"root"`
	Path             string              `json:"path"`
	Action           string              `json:"action"`
	ExpectedChecksum string              `json:"expected_checksum"`
	Content          string              `json:"content"`
	ClaimToken       string              `json:"claim_token"`
	ExpiresAt        int64               `json:"expires_at"`
}

type WorkspaceFileReport struct {
	Import     *WorkspaceMemoryImport `json:"import,omitempty"`
	MemorySync *MemorySyncResult      `json:"memory_sync,omitempty"`
	ClaimToken string                 `json:"claim_token"`
	ErrorCode  string                 `json:"error_code,omitempty"`
	Result     *WorkspaceFileResult   `json:"result,omitempty"`
}

// Workspace memory imports are opt-in, bounded reads of the owner's authored Markdown.
const SeeyonWorkspaceMemoryImportCapability = "seeyon-workspace-memory-import-v1"
const WorkspaceMemoryEntriesPath = ".memory/entries"

const (
	MaxWorkspaceMemoryFiles = 100
	MaxWorkspaceMemoryBytes = 256 << 10
)

type WorkspaceMemoryDocument struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type WorkspaceMemoryImport struct {
	Documents []WorkspaceMemoryDocument `json:"documents"`
	Skipped   int                       `json:"skipped"`
}

func ValidWorkspaceMemoryName(name string) bool {
	return utf8.ValidString(name) && len(name) <= 255 && path.Base(name) == name &&
		strings.HasSuffix(name, ".md") && !strings.Contains(name, "\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}
