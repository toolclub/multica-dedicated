package agents

import (
	"context"
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"net/http"
	"time"
)

type Actor struct {
	UserID         string
	WorkspaceID    string
	AgentID        string
	TaskID         string
	WorkspaceAdmin bool
	Human          bool
}

type Selection struct {
	MemoryEntries  *[]PublicationMemoryRef `json:"memory_entries,omitempty"`
	WorkspaceID    string                  `json:"workspace_id"`
	RuntimeID      string                  `json:"runtime_id"`
	HelperID       string                  `json:"helper_agent_id"`
	SourceID       string                  `json:"source_agent_id,omitempty"`
	Root           string                  `json:"local_root"`
	Name           string                  `json:"name"`
	Role           string                  `json:"role,omitempty"`
	MemoryMode     string                  `json:"memory_mode,omitempty"`
	PersonalSkills bool                    `json:"personal_skills"`
	RuleExtensions bool                    `json:"rule_extensions"`
	Model          string                  `json:"model,omitempty"`
	ListingID      string                  `json:"listing_id,omitempty"`
	RequestKey     string                  `json:"request_key"`
	ProductLine    string                  `json:"product_line,omitempty"`
	InstallMode    string                  `json:"install_mode,omitempty"`
	FullAccess     bool                    `json:"full_access"`
	ProjectID      string                  `json:"project_id,omitempty"`
	TargetAgentID  string                  `json:"target_agent_id,omitempty"`
}

type Context struct {
	InstalledSkills     map[string]string   `json:"installed_skills,omitempty"`
	MemoryBundle        *agentmemory.Bundle `json:"memory_bundle,omitempty"`
	PlatformFiles       []File              `json:"platform_files,omitempty"`
	OwnerName           string              `json:"owner_name"`
	DaemonID            string              `json:"daemon_id"`
	Provider            string              `json:"provider"`
	Version             string              `json:"runtime_version"`
	Blueprint           Blueprint           `json:"blueprint"`
	ExecutorID          string              `json:"executor_id,omitempty"`
	PreviousOperationID string              `json:"previous_operation_id,omitempty"`
	PreviousReleaseID   string              `json:"previous_release_id,omitempty"`
}

type Operation struct {
	BootstrapVersionID  string              `json:"bootstrap_version_id,omitempty"`
	RequestFingerprint  string              `json:"request_fingerprint"`
	ID                  string              `json:"id"`
	OwnerID             string              `json:"owner_id"`
	WorkspaceID         string              `json:"workspace_id"`
	Kind                string              `json:"kind"`
	State               string              `json:"state"`
	Selection           Selection           `json:"selection"`
	Context             Context             `json:"context"`
	SessionID           string              `json:"session_id,omitempty"`
	TaskID              string              `json:"task_id,omitempty"`
	ReleaseID           string              `json:"release_id,omitempty"`
	AgentID             string              `json:"agent_id,omitempty"`
	ErrorCode           string              `json:"error_code,omitempty"`
	MissingRepositories []string            `json:"missing_repositories,omitempty"`
	WorkspaceConflicts  []WorkspaceConflict `json:"workspace_conflicts,omitempty"`
	Stage               string              `json:"stage,omitempty"`
	Attempt             int                 `json:"attempt"`
	Draft               *Package            `json:"draft,omitempty"`
	Receipt             json.RawMessage     `json:"receipt,omitempty"`
	CreatedAt           time.Time           `json:"created_at"`
	UpdatedAt           time.Time           `json:"updated_at"`
}

type WorkspaceConflict struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type Listing struct {
	ID           string       `json:"id"`
	OwnerID      string       `json:"owner_id"`
	Author       string       `json:"author"`
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Role         string       `json:"role"`
	ProductLine  string       `json:"product_line"`
	ReleaseID    string       `json:"release_id"`
	Version      int          `json:"version"`
	SHA256       string       `json:"sha256"`
	Requirements Requirements `json:"requirements"`
	FileCount    int          `json:"file_count"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`
	CanManage    bool         `json:"can_manage"`
	CanWithdraw  bool         `json:"can_withdraw"`
	CanPublish   bool         `json:"can_publish"`
}

type Receipt struct {
	MemoryFiles          map[string]string  `json:"memory_files,omitempty"`
	Snapshot             *WorkspaceSnapshot `json:"snapshot,omitempty"`
	BootstrapSHA256      string             `json:"bootstrap_sha256"`
	BootstrapFiles       map[string]string  `json:"bootstrap_files"`
	Format               string             `json:"format"`
	OperationID          string             `json:"operation_id"`
	PackageSHA256        string             `json:"package_sha256"`
	RequestedRoot        string             `json:"requested_root"`
	ResolvedRoot         string             `json:"resolved_root"`
	Platform             string             `json:"platform"`
	ProductLine          string             `json:"product_line"`
	ComposeVersion       string             `json:"compose_version"`
	Files                map[string]string  `json:"files"`
	MaterializedFiles    map[string]string  `json:"materialized_files,omitempty"`
	WorkspaceStatus      string             `json:"workspace_status"`
	ExecutionPermissions string             `json:"execution_permissions"`
	Doctor               DoctorReceipt      `json:"doctor"`
}

type DoctorReceipt struct {
	Status string `json:"status"`
	Checks int    `json:"checks"`
}

// GitLabCredentials never belongs in Selection, Operation or an Agent prompt.
type GitLabCredentials struct {
	Server string `json:"server"`
	User   string `json:"user"`
	Token  string `json:"token"`
}

type Bootstrap struct {
	Content []byte
	Version string
	Format  string
}

type Binding struct {
	Generation         string // Nonempty for an explicitly connected personal workspace.
	MemoryReaderSHA256 string
	ProjectID          string
	AgentID            string
	OwnerID            string
	WorkspaceID        string
	RuntimeID          string
	DaemonID           string
	LocalRoot          string
}

type TaskRef struct{ SessionID, TaskID, AgentID string }

// Host keeps Multica-specific authorization and dispatch in one thin adapter.
// No daemon protocol or execution lease is replaced by this extension.
type Host interface {
	Actor(*http.Request) (Actor, error)
	Options(context.Context, Actor, string) (any, error)
	AuthorizeSelection(*http.Request, Actor, Selection, string) (Context, error)
	PrepareOperation(*http.Request, Actor, Operation) (TaskRef, error)
	StartOperation(*http.Request, Actor, Operation, string) (TaskRef, error)
	AuthorizeWorker(context.Context, Actor, Operation) error
	TaskStatus(context.Context, Operation) (string, error)
	Register(context.Context, Actor, Operation, Package, Receipt) (string, error)
	Cancel(context.Context, Actor, Operation) error
}

type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string           { return e.Code }
func problem(status int, code string) error { return &APIError{Status: status, Code: code} }

type Installation struct {
	AgentID       string `json:"agent_id"`
	Name          string `json:"name"`
	WorkspaceID   string `json:"workspace_id"`
	RuntimeID     string `json:"runtime_id"`
	LocalRoot     string `json:"local_root"`
	ListingID     string `json:"listing_id"`
	ReleaseID     string `json:"release_id"`
	OperationID   string `json:"operation_id"`
	Version       int    `json:"version"`
	ProductLine   string `json:"product_line"`
	PackageSHA256 string `json:"package_sha256"`
}
