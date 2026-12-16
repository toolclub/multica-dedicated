// Package variables implements personal variables (spec: personal-variable
// credentials). A variable is a member's own free-named token/account, NOT
// bound to a workspace, referenced from an agent's instructions or config as
// $NAME / ${NAME} and resolved against the task's initiator at dispatch.
//
// Secrets are encrypted at rest with a dedicated secretbox key. Every list
// read exposes only the hint (last 4 characters); the plaintext is returned
// solely by the owner's explicit, audited reveal action.
//
// by AI.Coding
package variables

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// GitLabTokenName is the reserved variable name the deployment's GitLab
// integration consumes. Its value never enters the agent process environment:
// git operations go through an ASKPASS helper and MR operations through the
// server-side proxy (spec C-13).
const GitLabTokenName = "GITLAB_TOKEN"

// VariableInfo is the public (write-only) view of a stored variable: the API
// returns these fields and nothing else — never the value itself.
type VariableInfo struct {
	Name       string     `json:"name"`
	Hint       string     `json:"hint"`
	Status     string     `json:"status"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// AuditUse records one variable consumed during dispatch; written to the
// append-only audit table, never contains the value.
type AuditUse struct {
	Name       string
	VariableID pgtype.UUID
}

// Overlay is the decrypted set of variable values for one task, keyed by
// name. It exists only for the lifetime of the dispatch + claim pair and is
// cleared from the task row when the run reaches a terminal state.
type Overlay struct {
	Credentials map[string]string `json:"credentials"`
}

// MissingVariableError reports which referenced names the initiator has not
// configured (or whose value is unusable), so the enqueue path can fail fast
// with actionable guidance instead of dispatching a run that cannot work.
type MissingVariableError struct {
	Missing []string
}

func (e *MissingVariableError) Error() string {
	return "missing variables: " + strings.Join(e.Missing, ", ")
}

// VariableConflictError reports referenced names the agent itself also
// defines in its custom environment. Injecting the member's value under a
// name the author already set would silently shadow one of the two, so the
// enqueue is refused and the author fixes the name (spec C-4).
type VariableConflictError struct {
	Conflicts []string
}

func (e *VariableConflictError) Error() string {
	return "variable conflicts with agent environment: " + strings.Join(e.Conflicts, ", ")
}

// Service provides variable CRUD and dispatch-time resolution.
type Service struct {
	AgentSecrets *agentsecret.Codec
	Queries      *db.Queries
	// Box seals/opens values. A *secretbox.Box (single key) or a
	// *secretbox.Keyring (rotation-capable, reads legacy v0 data too).
	Box Sealer
}

// Sealer is the subset of secretbox used here so both the single-key Box and
// the multi-key Keyring plug in unchanged.
type Sealer interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(sealed []byte) ([]byte, error)
}

// SetVariable stores (or overwrites) one of the member's variables. The
// plaintext exists only inside this call and is never logged or returned.
//
// Reserved system names (PATH, HOME, ...) ARE accepted here: C-2 makes every
// name matching the pattern legal to save, and C-16 only says a reference to a
// reserved name is ignored. Refusing the save would be a restriction the spec
// does not define, so the name simply never resolves at dispatch.
func (s *Service) SetVariable(ctx context.Context, userID pgtype.UUID, name, secret string, expiresAt *time.Time, createdBy pgtype.UUID) (VariableInfo, error) {
	if !ValidName(name) {
		return VariableInfo{}, fmt.Errorf("variable name must match [A-Z_][A-Z0-9_]*, got %q", name)
	}
	if strings.TrimSpace(secret) == "" {
		return VariableInfo{}, fmt.Errorf("value must not be empty")
	}
	ciphertext, err := s.Box.Seal([]byte(secret))
	if err != nil {
		return VariableInfo{}, fmt.Errorf("encrypt variable: %w", err)
	}
	var expires pgtype.Timestamptz
	if expiresAt != nil {
		expires = pgtype.Timestamptz{Time: *expiresAt, Valid: true}
	}
	row, err := s.Queries.CreateUserVariable(ctx, db.CreateUserVariableParams{
		UserID:     userID,
		Name:       name,
		Ciphertext: ciphertext,
		Hint:       hintFrom(secret),
		ExpiresAt:  expires,
		CreatedBy:  createdBy,
	})
	if err != nil {
		return VariableInfo{}, fmt.Errorf("store variable: %w", err)
	}
	return toInfo(row), nil
}

// RevokeVariable marks the member's variable revoked. Idempotent.
func (s *Service) RevokeVariable(ctx context.Context, userID pgtype.UUID, name string) error {
	if _, err := s.Queries.RevokeUserVariable(ctx, db.RevokeUserVariableParams{UserID: userID, Name: name}); err != nil {
		return fmt.Errorf("revoke variable: %w", err)
	}
	return nil
}

// RevealVariable decrypts and returns one of the member's active variables for
// the owner. This is the ONLY path that returns plaintext, and it is an
// explicit, audited action: the value leaves the service only here, and the
// access is recorded (who, which name, when). An expired value is still
// revealed — the member may need to copy it before renewing.
func (s *Service) RevealVariable(ctx context.Context, userID pgtype.UUID, name string) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("variable name must match [A-Z_][A-Z0-9_]*, got %q", name)
	}
	row, err := s.Queries.GetActiveUserVariable(ctx, db.GetActiveUserVariableParams{UserID: userID, Name: name})
	if err != nil {
		return "", fmt.Errorf("variable not found: %w", err)
	}
	plaintext, err := s.Box.Open(row.Ciphertext)
	if err != nil {
		return "", fmt.Errorf("decrypt variable: %w", err)
	}
	// Durable audit (who/which/when; never the value). Best-effort: a failed
	// insert is logged, not surfaced — the owner reading their own secret must
	// not be blocked by an audit write, and the attempt is still visible.
	if aerr := s.Queries.InsertUserVariableReveal(ctx, db.InsertUserVariableRevealParams{
		UserID: userID,
		Name:   name,
	}); aerr != nil {
		slog.Error("personal variable reveal audit failed", "user_id", uuidToString(userID), "name", name, "error", aerr)
	}
	slog.Info("personal variable revealed", "user_id", uuidToString(userID), "name", name)
	return string(plaintext), nil
}

// uuidToString renders a pgtype.UUID for logs without importing the handler's
// helpers.
func uuidToString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	b := u.Bytes
	const hex = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i := 0; i < 16; i++ {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hex[b[i]>>4], hex[b[i]&0xf])
	}
	return string(out)
}

// ListVariables returns the member's variables across every workspace,
// write-only: name, hint, status and timestamps only.
func (s *Service) ListVariables(ctx context.Context, userID pgtype.UUID) ([]VariableInfo, error) {
	rows, err := s.Queries.ListUserVariables(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list variables: %w", err)
	}
	infos := make([]VariableInfo, 0, len(rows))
	for _, row := range rows {
		infos = append(infos, toInfo(row))
	}
	return infos, nil
}

// BuildTaskOverlay resolves the initiator's values for every variable the
// agent references, failing closed when one is missing, expired, unreadable,
// or shadows an agent-defined environment name (spec C-8..C-12). Only
// referenced names are resolved, so an unconfigured value never reaches the
// task (spec C-9). Returns a nil overlay when the agent references nothing.
func (s *Service) BuildTaskOverlay(ctx context.Context, userID pgtype.UUID, agent db.Agent) (*Overlay, []AuditUse, error) {
	settings, err := s.AgentSecrets.Settings(agent)
	if err != nil {
		return nil, nil, err
	}
	refs, err := s.EffectiveRefs(ctx, settings)
	if err != nil {
		return nil, nil, err
	}
	if len(refs) == 0 {
		return nil, nil, nil
	}
	envKeys := customEnvNames(settings.CustomEnv)
	var conflicts []string
	for _, name := range refs {
		if _, clash := envKeys[name]; clash {
			conflicts = append(conflicts, name)
		}
	}
	if len(conflicts) > 0 {
		return nil, nil, &VariableConflictError{Conflicts: conflicts}
	}

	rows, err := s.Queries.ListActiveUserVariablesByNames(ctx, db.ListActiveUserVariablesByNamesParams{
		UserID: userID,
		Names:  refs,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("resolve variables: %w", err)
	}
	byName := make(map[string]db.UserVariable, len(rows))
	for _, row := range rows {
		byName[row.Name] = row
	}

	overlay := &Overlay{Credentials: make(map[string]string, len(refs))}
	uses := make([]AuditUse, 0, len(refs))
	var missing []string
	now := time.Now()
	for _, name := range refs {
		row, ok := byName[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		// An expired value counts as not configured (spec failure table).
		if row.ExpiresAt.Valid && row.ExpiresAt.Time.Before(now) {
			missing = append(missing, name)
			continue
		}
		pt, oerr := s.Box.Open(row.Ciphertext)
		if oerr != nil {
			// Fail closed: a value that cannot be decrypted must never be
			// silently dropped.
			missing = append(missing, name)
			continue
		}
		overlay.Credentials[name] = string(pt)
		uses = append(uses, AuditUse{Name: name, VariableID: row.ID})
	}
	if len(missing) > 0 {
		return nil, nil, &MissingVariableError{Missing: missing}
	}
	// Last-used feeds the write-only list view; best-effort.
	for _, u := range uses {
		_ = s.Queries.TouchUserVariable(ctx, u.VariableID)
	}
	return overlay, uses, nil
}

// ConflictingNames returns the referenced names the agent also defines as its
// own environment keys. It is the read-only mirror of BuildTaskOverlay's
// conflict gate: same intersection, but no decryption, no audit, no writes.
func ConflictingNames(agent agentsecret.Settings, refs []string) []string {
	keys := customEnvNames(agent.CustomEnv)
	var out []string
	for _, name := range refs {
		if _, clash := keys[name]; clash {
			out = append(out, name)
		}
	}
	return out
}

// EffectiveRefs returns every variable name the agent references across its
// effective configuration: the agent row (instructions, MCP config, custom env
// values, custom args) plus every bound-and-enabled workspace MCP server, whose
// config the claim path merges into mcp_config. It exists so callers can answer
// "would an empty overlay silently drop a reference?" without resolving any
// value (spec CB-2 fail-closed branch).
func (s *Service) EffectiveRefs(ctx context.Context, agent agentsecret.Settings) ([]string, error) {
	refs := CollectRefs(agent)
	if s == nil || s.Queries == nil {
		return refs, nil
	}
	rows, err := s.Queries.ListEnabledAgentMcpServers(ctx, agent.ID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		raw, err := s.AgentSecrets.EnabledServer(row)
		if err != nil {
			return nil, err
		}
		refs = MergeRefs(refs, CollectRefsFromConfigs(raw))
	}
	return refs, nil
}

// SealOverlay encrypts every value in the overlay and returns the JSON
// envelope stored on the task row. Values at rest — even transiently in
// agent_task_queue — are always ciphertext; only the claim-time open turns
// them back into plaintext inside the claim response. by AI.Coding
func (s *Service) SealOverlay(o *Overlay) ([]byte, error) {
	if o == nil || len(o.Credentials) == 0 {
		return nil, nil
	}
	sealed := make(map[string]string, len(o.Credentials))
	for name, secret := range o.Credentials {
		ct, err := s.Box.Seal([]byte(secret))
		if err != nil {
			return nil, fmt.Errorf("seal %s: %w", name, err)
		}
		sealed[name] = base64.StdEncoding.EncodeToString(ct)
	}
	return json.Marshal(Overlay{Credentials: sealed})
}

// SealedOverlayNames returns the variable names a sealed overlay carries,
// without decrypting any value. A retry inherits the parent's sealed overlay
// verbatim, and when the parent predates the task_variable_use audit the
// envelope keys are still the exact set it injected (spec AU-1). A malformed
// envelope yields nil: the caller skips the audit write rather than guessing.
func SealedOverlayNames(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var envelope Overlay
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	names := make([]string, 0, len(envelope.Credentials))
	for name := range envelope.Credentials {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// OpenOverlay inverts SealOverlay: parses the sealed envelope from the task
// row and decrypts each entry. A single unreadable entry is skipped with the
// rest returned (the fail-closed gate already fired at enqueue); a fully
// unreadable envelope returns an error.
func (s *Service) OpenOverlay(raw []byte) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var envelope Overlay
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("parse overlay: %w", err)
	}
	out := make(map[string]string, len(envelope.Credentials))
	for name, encoded := range envelope.Credentials {
		ct, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			continue
		}
		pt, err := s.Box.Open(ct)
		if err != nil {
			continue
		}
		out[name] = string(pt)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("overlay had %d entries but none decrypted", len(envelope.Credentials))
	}
	return out, nil
}

// hintFrom extracts the last 4 characters of a value for display.
func hintFrom(secret string) string {
	runes := []rune(secret)
	if len(runes) <= 4 {
		return "…" + string(runes)
	}
	return "…" + string(runes[len(runes)-4:])
}

// toInfo maps a stored row to its write-only public view.
func toInfo(row db.UserVariable) VariableInfo {
	info := VariableInfo{
		Name:   row.Name,
		Hint:   row.Hint,
		Status: row.Status,
	}
	if row.ExpiresAt.Valid {
		t := row.ExpiresAt.Time
		info.ExpiresAt = &t
		// An elapsed value is still listed (so the member can see and refresh
		// it) but must not look usable, and dispatch treats it as missing.
		if t.Before(time.Now()) {
			info.Status = "expired"
		}
	}
	if row.LastUsedAt.Valid {
		t := row.LastUsedAt.Time
		info.LastUsedAt = &t
	}
	return info
}
