package agents

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/seeyon/privatescan"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

const bootstrapArchiveLimit = 8 << 20
const bootstrapContentLimit = 16 << 20

// The last embedded version before defaults began following the server.
const lastLegacyEmbeddedVersion = "2026.11.10.2"

type BootstrapRegistry struct {
	Pool     *pgxpool.Pool
	Embedded *Bootstrap
}
type BootstrapVersion struct {
	ID           string    `json:"id"`
	Version      string    `json:"version"`
	SHA256       string    `json:"sha256"`
	SourceCommit string    `json:"source_commit"`
	Source       string    `json:"source"`
	CreatedBy    *string   `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
	IsDefault    bool      `json:"is_default"`
}
type BootstrapEvent struct {
	ID                string    `json:"id"`
	Action            string    `json:"action"`
	VersionID         string    `json:"version_id"`
	PreviousVersionID *string   `json:"previous_version_id"`
	ActorID           string    `json:"actor_id"`
	CreatedAt         time.Time `json:"created_at"`
}

var bootstrapRequired = []string{"SKILL.md", "scripts/workspace-config.mjs", "scripts/workspace-actions.mjs", "scripts/workspace-compose.mjs", "scripts/workspace-tools.mjs", "scripts/integrate-workspace.mjs", "scripts/workspace-session.mjs", "scripts/workspace-binding.mjs", "scripts/yaml.mjs", "vendor/js-yaml.mjs", "assets/workspace.yaml.template", "assets/package-version.json"}
var bootstrapRelativeImport = regexp.MustCompile(`(?m)(?:import|export)\s+[^;]*?\sfrom\s*['"](\.[^'"]+)['"]`)
var bootstrapSideImport = regexp.MustCompile(`(?m)\bimport\s*['"]([^'"]+)['"]`)
var bootstrapStaticImport = regexp.MustCompile(`(?m)(?:^|\n)\s*import\s+(?:[^;]*?\s+from\s+)?["']([^"']+)["']`)
var bootstrapVersionPattern = regexp.MustCompile(`^\d{4}\.\d{2}\.\d{2}\.\d{1,4}$`)
var bootstrapPrivateName = regexp.MustCompile(`(?i)^(?:node_modules|logininfo\.txt|_user_meta\.json|credentials?\.json|.*(?:personal|team)[-_]preset.*)$`)
var templatePlaceholder = regexp.MustCompile(`^YOUR_[A-Z_]+$`)
var credentialField = regexp.MustCompile(`(?i)^(?:token|password|api[_-]?key|client[_-]?secret|private[_-]?key|access[_-]?key|secret[_-]?key)$`)

func bootstrapPath(name string) bool {
	if name == "" || path.Clean(name) != name || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\:") {
		return false
	}
	for _, c := range name {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if bootstrapPrivateName.MatchString(part) {
			return false
		}
		if part == "" || part == ".." || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.ContainsAny(part, `<>"|?*`) {
			return false
		}
		stem := strings.ToLower(strings.SplitN(part, ".", 2)[0])
		if stem == "con" || stem == "prn" || stem == "aux" || stem == "nul" || windowsDevice.MatchString(norm.NFKC.String(stem)) {
			return false
		}
	}
	return name == "SKILL.md" || strings.HasPrefix(name, "scripts/") || strings.HasPrefix(name, "assets/") || strings.HasPrefix(name, "vendor/") || strings.HasPrefix(name, "references/")
}
func hasConfigurationSecret(value any) bool {
	unsafeSecret := func(x any) bool {
		if x == nil {
			return false
		}
		s, ok := x.(string)
		if !ok {
			return true
		}
		return strings.TrimSpace(s) != "" && !privatescan.IsPlaceholder(s) && !templatePlaceholder.MatchString(s) && s != "REDACTED"
	}
	switch v := value.(type) {
	case map[string]any:
		for k, x := range v {
			if credentialField.MatchString(k) {
				if unsafeSecret(x) {
					return true
				}
			}
			if hasConfigurationSecret(x) {
				return true
			}
		}
	case map[any]any:
		for k, x := range v {
			if key, ok := k.(string); ok && credentialField.MatchString(key) && unsafeSecret(x) {
				return true
			}
			if hasConfigurationSecret(x) {
				return true
			}
		}
	case []any:
		for _, x := range v {
			if hasConfigurationSecret(x) {
				return true
			}
		}
	}
	return false
}

// DecodeBootstrapArchive validates data only; it never executes uploaded code.
// Administrators publish the executable baseline their workspace has approved.
func DecodeBootstrapArchive(raw []byte) (*Bootstrap, error) {
	if len(raw) == 0 || len(raw) > bootstrapArchiveLimit {
		return nil, problem(400, "bootstrap_archive_size")
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) > 600 {
		return nil, problem(400, "bootstrap_archive_invalid")
	}
	prefix := ""
	rootEntry := false
	for _, f := range z.File {
		if f.Name == "SKILL.md" {
			rootEntry = true
		}
		if f.Name == "workspace-compose/SKILL.md" {
			prefix = "workspace-compose/"
		}
	}
	if rootEntry && prefix != "" {
		return nil, problem(400, "bootstrap_archive_invalid")
	}
	if !rootEntry && prefix == "" {
		return nil, problem(400, "bootstrap_entry_missing")
	}
	files := []File{}
	names := map[string]bool{}
	content := map[string]string{}
	total := 0
	for _, f := range z.File {
		if prefix != "" && !strings.HasPrefix(f.Name, prefix) {
			return nil, problem(400, "bootstrap_path_invalid")
		}
		name := strings.TrimPrefix(f.Name, prefix)
		if f.FileInfo().IsDir() {
			if name != "" && !bootstrapPath(strings.TrimSuffix(name, "/")+"/directory-entry") {
				return nil, problem(400, "bootstrap_path_invalid")
			}
			continue
		}
		if !f.Mode().IsRegular() || !bootstrapPath(name) {
			return nil, problem(400, "bootstrap_path_invalid")
		}
		key := strings.ToLower(norm.NFKC.String(name))
		if names[key] {
			return nil, problem(400, "bootstrap_path_collision")
		}
		names[key] = true
		if f.UncompressedSize64 > 4<<20 {
			return nil, problem(400, "bootstrap_archive_size")
		}
		r, err := f.Open()
		if err != nil {
			return nil, problem(400, "bootstrap_archive_invalid")
		}
		body, readErr := io.ReadAll(io.LimitReader(r, (4<<20)+1))
		closeErr := r.Close()
		if readErr != nil || closeErr != nil || len(body) > 4<<20 || !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
			return nil, problem(400, "bootstrap_archive_invalid")
		}
		total += len(body)
		if total > bootstrapArchiveLimit {
			return nil, problem(400, "bootstrap_archive_size")
		}
		// The distributed skill may carry a private reader preset. It is never
		// retained in the registry or sent to employees by the marketplace.
		if name == "assets/workspace.yaml" {
			continue
		}
		if privatescan.HasSecretLiteral(body) {
			return nil, problem(400, "bootstrap_contains_credentials")
		}
		if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml.template") || strings.HasSuffix(name, ".yml.template") {
			var config any
			if yaml.Unmarshal(body, &config) != nil {
				return nil, problem(400, "bootstrap_configuration_invalid")
			}
			if hasConfigurationSecret(config) {
				return nil, problem(400, "bootstrap_contains_credentials")
			}
		}
		content[name] = string(body)
		files = append(files, File{Path: name, Content: string(body), SHA256: Digest(body)})
	}
	if len(files) > 512 {
		return nil, problem(400, "bootstrap_archive_size")
	}
	for name := range names {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if names[parent] {
				return nil, problem(400, "bootstrap_path_collision")
			}
		}
	}
	for _, name := range bootstrapRequired {
		if _, ok := content[name]; !ok {
			return nil, problem(400, "bootstrap_dependency_missing")
		}
	}
	var version struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(content["assets/package-version.json"]), &version) != nil || version.Name != "workspace-compose" || !bootstrapVersionPattern.MatchString(version.Version) {
		return nil, problem(400, "bootstrap_version_invalid")
	}
	var front struct {
		Name string `yaml:"name"`
	}
	match := frontmatter.FindStringSubmatch(strings.ReplaceAll(content["SKILL.md"], "\r\n", "\n"))
	if len(match) != 2 || yaml.Unmarshal([]byte(match[1]), &front) != nil || front.Name != "workspace-compose" {
		return nil, problem(400, "bootstrap_entry_invalid")
	}
	if !strings.Contains(content["scripts/workspace-compose.mjs"], "--personal-identity") && !(versionAtLeast(version.Version, "2026.10.19.1") && strings.Contains(content["scripts/workspace-config.mjs"], "workspace-yaml-personal-identity-not-allowed") && strings.Contains(content["scripts/workspace-compose.mjs"], "project-personal-for-all-repositories")) {
		return nil, problem(400, "bootstrap_personal_identity_required")
	}
	for name, text := range content {
		if strings.HasSuffix(name, ".mjs") || strings.HasSuffix(name, ".js") {
			if strings.HasPrefix(name, "scripts/") {
				for _, m := range bootstrapStaticImport.FindAllStringSubmatch(text, -1) {
					if strings.HasPrefix(m[1], "node:") {
						continue
					}
					if !strings.HasPrefix(m[1], ".") {
						return nil, problem(400, "bootstrap_dependency_missing")
					}
					target := path.Clean(path.Join(path.Dir(name), m[1]))
					if _, ok := content[target]; !ok {
						return nil, problem(400, "bootstrap_dependency_missing")
					}
				}
			}
			for _, m := range bootstrapRelativeImport.FindAllStringSubmatch(text, -1) {
				target := path.Clean(path.Join(path.Dir(name), m[1]))
				if _, ok := content[target]; !ok {
					return nil, problem(400, "bootstrap_dependency_missing")
				}
			}
			for _, m := range bootstrapSideImport.FindAllStringSubmatch(text, -1) {
				if strings.HasPrefix(m[1], "node:") {
					continue
				}
				if !strings.HasPrefix(m[1], ".") {
					return nil, problem(400, "bootstrap_dependency_missing")
				}
				target := path.Clean(path.Join(path.Dir(name), m[1]))
				if _, ok := content[target]; !ok {
					return nil, problem(400, "bootstrap_dependency_missing")
				}
			}
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	encoded, err := json.Marshal(struct {
		Format  string `json:"format"`
		Version string `json:"compose_version"`
		Files   []File `json:"files"`
	}{"seeyon.workspace-compose-bootstrap/v1", version.Version, files})
	if err != nil || len(encoded) > bootstrapContentLimit {
		return nil, problem(400, "bootstrap_archive_size")
	}
	return &Bootstrap{Content: encoded, Version: version.Version, Format: "seeyon.workspace-compose-bootstrap/v1"}, nil
}

func sameBootstrapFiles(a, b []byte) bool {
	var left, right struct {
		Format  string `json:"format"`
		Version string `json:"compose_version"`
		Files   []File `json:"files"`
	}
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil || left.Format != right.Format || left.Version != right.Version || len(left.Files) != len(right.Files) {
		return false
	}
	files := map[string]File{}
	for _, f := range left.Files {
		files[f.Path] = f
	}
	for _, f := range right.Files {
		previous, ok := files[f.Path]
		if !ok || previous.Content != f.Content || previous.SHA256 != f.SHA256 {
			return false
		}
	}
	return true
}

func (r *BootstrapRegistry) role(ctx context.Context, q db.DBTX, a Actor, manage bool) (string, error) {
	if !a.Human || !validID(a.UserID) || !validID(a.WorkspaceID) {
		return "", problem(403, "workspace_access_required")
	}
	role, err := db.New(q).SeeyonPlazaBootstrapMemberRole(ctx, db.SeeyonPlazaBootstrapMemberRoleParams{
		WorkspaceID: a.WorkspaceID, UserID: a.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", problem(404, "workspace_not_found")
	}
	if err != nil {
		return "", err
	}
	if manage && role != "owner" && role != "admin" {
		return "", problem(403, "workspace_admin_required")
	}
	return role, nil
}
func (r *BootstrapRegistry) ensure(ctx context.Context, workspace string) (string, error) {
	if r.Embedded == nil {
		return "", problem(503, "bootstrap_unavailable")
	}
	shouldPromote := func(current db.SeeyonPlazaBootstrapDefaultRow) bool {
		return current.Source == "embedded" && !current.ExplicitlySelected && !versionAtLeast(current.Version, r.Embedded.Version)
	}
	current, err := db.New(r.Pool).SeeyonPlazaBootstrapDefault(ctx, workspace)
	if err == nil && !shouldPromote(current) {
		return current.VersionID, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err = q.SeeyonPlazaBootstrapLockWorkspace(ctx, workspace); err != nil {
		return "", translateStoreError(err)
	}
	// Recheck under the workspace lock to serialize with admin activation.
	current, err = q.SeeyonPlazaBootstrapDefault(ctx, workspace)
	if err == nil && !shouldPromote(current) {
		return current.VersionID, tx.Commit(ctx)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	initialize := errors.Is(err, pgx.ErrNoRows)
	id, err := q.SeeyonPlazaBootstrapEnsureEmbedded(ctx, db.SeeyonPlazaBootstrapEnsureEmbeddedParams{
		ID: NewID(), WorkspaceID: workspace, Version: r.Embedded.Version,
		PackageSha256: Digest(r.Embedded.Content), Content: r.Embedded.Content,
	})
	if err != nil {
		return "", err
	}
	// A version uploaded earlier may have different bytes for the same label.
	// Never auto-select one unless it contains the reviewed embedded files.
	stored, err := r.bootstrapContent(ctx, q, workspace, id)
	if err != nil {
		return "", err
	}
	if !sameBootstrapFiles(stored.Content, r.Embedded.Content) {
		if !initialize {
			// Leave version management accessible so an administrator can
			// explicitly choose a different compatible capsule.
			return current.VersionID, tx.Commit(ctx)
		}
		return "", problem(409, "bootstrap_version_conflict")
	}
	if !initialize {
		if err = q.SeeyonPlazaBootstrapPromoteEmbeddedDefault(ctx, db.SeeyonPlazaBootstrapPromoteEmbeddedDefaultParams{
			WorkspaceID: workspace, VersionID: id,
		}); err != nil {
			return "", err
		}
		return id, tx.Commit(ctx)
	}
	defaultID, err := q.SeeyonPlazaBootstrapEnsureDefault(ctx, db.SeeyonPlazaBootstrapEnsureDefaultParams{
		WorkspaceID: workspace, VersionID: id,
	})
	if err != nil {
		return "", err
	}
	return defaultID, tx.Commit(ctx)
}
func (r *BootstrapRegistry) get(ctx context.Context, workspace, id string) (*Bootstrap, error) {
	return r.bootstrapContent(ctx, db.New(r.Pool), workspace, id)
}

func (r *BootstrapRegistry) bootstrapContent(ctx context.Context, q *db.Queries, workspace, id string) (*Bootstrap, error) {
	row, err := q.SeeyonPlazaBootstrapContent(ctx, db.SeeyonPlazaBootstrapContentParams{
		ID: id, WorkspaceID: workspace,
	})
	if err != nil {
		return nil, translateStoreError(err)
	}
	if Digest(row.Content) != row.PackageSha256 {
		return nil, problem(503, "bootstrap_integrity_error")
	}
	return &Bootstrap{Version: row.Version, Content: row.Content, Format: "seeyon.workspace-compose-bootstrap/v1"}, nil
}

func bootstrapOptionalID(id pgtype.UUID) *string {
	if !id.Valid {
		return nil
	}
	value := util.UUIDToString(id)
	return &value
}
func (r *BootstrapRegistry) List(ctx context.Context, a Actor) ([]BootstrapVersion, string, bool, error) {
	role, err := r.role(ctx, r.Pool, a, false)
	if err != nil {
		return nil, "", false, err
	}
	id, err := r.ensure(ctx, a.WorkspaceID)
	if err != nil {
		return nil, "", false, err
	}
	rows, err := db.New(r.Pool).SeeyonPlazaBootstrapListVersions(ctx, a.WorkspaceID)
	if err != nil {
		return nil, "", false, err
	}
	out := []BootstrapVersion{}
	for _, row := range rows {
		out = append(out, BootstrapVersion{
			ID: row.ID, Version: row.Version, SHA256: row.PackageSha256,
			SourceCommit: row.SourceCommit, Source: row.Source,
			CreatedBy: bootstrapOptionalID(row.CreatedBy), CreatedAt: row.CreatedAt.Time,
			IsDefault: row.ID == id,
		})
	}
	return out, id, role == "owner" || role == "admin", nil
}
func (r *BootstrapRegistry) mutation(ctx context.Context, a Actor) (pgx.Tx, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	q := db.New(tx)
	if _, err = q.SeeyonPlazaBootstrapLockWorkspaceReference(ctx, a.WorkspaceID); err != nil {
		tx.Rollback(ctx)
		return nil, translateStoreError(err)
	}
	role, err := q.SeeyonPlazaBootstrapLockMemberRole(ctx, db.SeeyonPlazaBootstrapLockMemberRoleParams{
		WorkspaceID: a.WorkspaceID, UserID: a.UserID,
	})
	if err != nil {
		tx.Rollback(ctx)
		return nil, translateStoreError(err)
	}
	if role != "owner" && role != "admin" {
		tx.Rollback(ctx)
		return nil, problem(403, "workspace_admin_required")
	}
	return tx, nil
}
func (r *BootstrapRegistry) Publish(ctx context.Context, a Actor, b *Bootstrap, sourceCommit string) (BootstrapVersion, error) {
	if _, err := r.role(ctx, r.Pool, a, true); err != nil {
		return BootstrapVersion{}, err
	}
	if _, err := r.ensure(ctx, a.WorkspaceID); err != nil {
		return BootstrapVersion{}, err
	}
	tx, err := r.mutation(ctx, a)
	if err != nil {
		return BootstrapVersion{}, err
	}
	defer tx.Rollback(ctx)
	v := BootstrapVersion{ID: NewID(), Version: b.Version, SHA256: Digest(b.Content), SourceCommit: sourceCommit, Source: "uploaded", CreatedBy: &a.UserID}
	q := db.New(tx)
	createdAt, err := q.SeeyonPlazaBootstrapInsertVersion(ctx, db.SeeyonPlazaBootstrapInsertVersionParams{
		ID: v.ID, WorkspaceID: a.WorkspaceID, Version: b.Version,
		PackageSha256: v.SHA256, Content: b.Content,
		SourceCommit: sourceCommit, CreatedBy: a.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		previous, err := q.SeeyonPlazaBootstrapFindVersion(ctx, db.SeeyonPlazaBootstrapFindVersionParams{
			WorkspaceID: a.WorkspaceID, Version: b.Version,
		})
		if err != nil {
			return v, err
		}
		v.ID, v.CreatedAt, v.Source = previous.ID, previous.CreatedAt.Time, previous.Source
		v.CreatedBy, v.SourceCommit = bootstrapOptionalID(previous.CreatedBy), previous.SourceCommit
		if previous.PackageSha256 != v.SHA256 && !sameBootstrapFiles(previous.Content, b.Content) {
			return v, problem(409, "bootstrap_version_immutable")
		}
		v.SHA256 = previous.PackageSha256
		return v, tx.Commit(ctx)
	}
	if err != nil {
		return v, err
	}
	v.CreatedAt = createdAt.Time
	err = q.SeeyonPlazaBootstrapRecordPublish(ctx, db.SeeyonPlazaBootstrapRecordPublishParams{
		ID: NewID(), WorkspaceID: a.WorkspaceID, VersionID: v.ID, ActorID: a.UserID,
	})
	if err != nil {
		return v, err
	}
	return v, tx.Commit(ctx)
}
func (r *BootstrapRegistry) Activate(ctx context.Context, a Actor, id string) (BootstrapVersion, error) {
	if _, err := r.role(ctx, r.Pool, a, true); err != nil {
		return BootstrapVersion{}, err
	}
	if _, err := r.ensure(ctx, a.WorkspaceID); err != nil {
		return BootstrapVersion{}, err
	}
	tx, err := r.mutation(ctx, a)
	if err != nil {
		return BootstrapVersion{}, err
	}
	defer tx.Rollback(ctx)
	v := BootstrapVersion{ID: id, IsDefault: true}
	q := db.New(tx)
	row, err := q.SeeyonPlazaBootstrapVersionMetadata(ctx, db.SeeyonPlazaBootstrapVersionMetadataParams{
		ID: id, WorkspaceID: a.WorkspaceID,
	})
	if err != nil {
		return v, translateStoreError(err)
	}
	v.Version, v.SHA256, v.SourceCommit, v.Source = row.Version, row.PackageSha256, row.SourceCommit, row.Source
	v.CreatedBy, v.CreatedAt = bootstrapOptionalID(row.CreatedBy), row.CreatedAt.Time
	previous, err := q.SeeyonPlazaBootstrapLockDefault(ctx, a.WorkspaceID)
	if err != nil {
		return v, err
	}
	if previous == id {
		return v, tx.Commit(ctx)
	}
	if err = q.SeeyonPlazaBootstrapUpdateDefault(ctx, db.SeeyonPlazaBootstrapUpdateDefaultParams{
		VersionID: id, UpdatedBy: a.UserID, WorkspaceID: a.WorkspaceID,
	}); err != nil {
		return v, err
	}
	if err = q.SeeyonPlazaBootstrapRecordActivation(ctx, db.SeeyonPlazaBootstrapRecordActivationParams{
		ID: NewID(), WorkspaceID: a.WorkspaceID, VersionID: id,
		PreviousVersionID: previous, ActorID: a.UserID,
	}); err != nil {
		return v, err
	}
	return v, tx.Commit(ctx)
}
func (r *BootstrapRegistry) Events(ctx context.Context, a Actor) ([]BootstrapEvent, error) {
	if _, err := r.role(ctx, r.Pool, a, true); err != nil {
		return nil, err
	}
	rows, err := db.New(r.Pool).SeeyonPlazaBootstrapListEvents(ctx, a.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := []BootstrapEvent{}
	for _, row := range rows {
		out = append(out, BootstrapEvent{
			ID: row.ID, Action: row.Action, VersionID: row.VersionID,
			PreviousVersionID: bootstrapOptionalID(row.PreviousVersionID),
			ActorID:           row.ActorID, CreatedAt: row.CreatedAt.Time,
		})
	}
	return out, nil
}

func (s *Service) pinBootstrap(ctx context.Context, a Actor, op *Operation) error {
	if s.Registry == nil {
		return nil
	}
	if _, err := s.Registry.role(ctx, s.Registry.Pool, a, false); err != nil {
		return err
	}
	id, err := s.Registry.ensure(ctx, a.WorkspaceID)
	if err != nil {
		return err
	}
	op.BootstrapVersionID = id
	return nil
}
func (s *Service) bootstrapForOperation(ctx context.Context, op Operation) (*Bootstrap, error) {
	if op.BootstrapVersionID != "" {
		if s.Registry == nil {
			return nil, problem(503, "bootstrap_registry_unavailable")
		}
		return s.Registry.get(ctx, op.WorkspaceID, op.BootstrapVersionID)
	}
	// Legacy operations keep the embedded release they started with. They
	// never silently switch to an administrator's current default version.
	if s.Registry != nil {
		id, err := db.New(s.Registry.Pool).SeeyonPlazaBootstrapLegacyPin(ctx, db.SeeyonPlazaBootstrapLegacyPinParams{
			OperationID: op.ID, WorkspaceID: op.WorkspaceID,
		})
		if err == nil {
			return s.Registry.get(ctx, op.WorkspaceID, id)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		return nil, problem(409, "bootstrap_pin_missing")
	}
	if s.Bootstrap == nil {
		return nil, problem(503, "bootstrap_unavailable")
	}
	return s.Bootstrap, nil
}

// CaptureLegacy pins pre-registry operations before the new server accepts
// requests. Pins live separately so old operation JSON cannot erase them.
func (r *BootstrapRegistry) CaptureLegacy(ctx context.Context) error {
	q := db.New(r.Pool)
	all, err := q.SeeyonPlazaBootstrapListUnpinnedOperations(ctx)
	if err != nil {
		return err
	}
	for _, op := range all {
		baseline, err := q.SeeyonPlazaBootstrapOldestEmbedded(ctx, op.WorkspaceID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		// A workspace newly seeded by the upgraded server has no recorded
		// historical baseline. Require a new operation rather than guessing.
		if !versionAtLeast(lastLegacyEmbeddedVersion, baseline.Version) {
			continue
		}
		if err = q.SeeyonPlazaBootstrapInsertLegacyPin(ctx, db.SeeyonPlazaBootstrapInsertLegacyPinParams{
			OperationID: op.ID, WorkspaceID: op.WorkspaceID, VersionID: baseline.ID,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) registerBootstrapRoutes(r chi.Router) {
	r.Get("/operations/{operationID}/bootstrap", s.operationBootstrap)
	r.Get("/bootstrap-versions", s.bootstrapVersions)
	r.Post("/bootstrap-versions", s.uploadBootstrap)
	r.Get("/bootstrap-versions/events", s.bootstrapEvents)
	r.Post("/bootstrap-versions/{versionID}/activate", s.activateBootstrap)
	r.Get("/bootstrap/versions/{versionID}/content", s.bootstrapVersionContent)
}

func (s *Service) operationBootstrap(w http.ResponseWriter, r *http.Request) {
	_, op, ok := s.ownOperation(w, r, true)
	if !ok {
		return
	}
	b, err := s.bootstrapForOperation(r.Context(), op)
	if err != nil {
		failHTTP(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-SHA256", Digest(b.Content))
	w.Write(b.Content)
}

func CleanupBootstrapWorkspace(ctx context.Context, tx pgx.Tx, workspace string) error {
	q := db.New(tx)
	for _, cleanup := range []func(context.Context, string) error{
		q.SeeyonPlazaBootstrapDeleteWorkspacePins,
		q.SeeyonPlazaBootstrapDeleteWorkspaceEvents,
		q.SeeyonPlazaBootstrapDeleteWorkspaceDefault,
		q.SeeyonPlazaBootstrapDeleteWorkspaceVersions,
	} {
		if err := cleanup(ctx, workspace); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) registryActor(w http.ResponseWriter, r *http.Request) (Actor, bool) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return a, false
	}
	if s.Registry == nil {
		failHTTP(w, problem(503, "bootstrap_registry_unavailable"))
		return a, false
	}
	return a, true
}
func (s *Service) bootstrapVersions(w http.ResponseWriter, r *http.Request) {
	a, ok := s.registryActor(w, r)
	if !ok {
		return
	}
	items, id, manage, err := s.Registry.List(r.Context(), a)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]any{"versions": items, "default_version_id": id, "can_manage": manage})
}
func (s *Service) uploadBootstrap(w http.ResponseWriter, r *http.Request) {
	a, ok := s.registryActor(w, r)
	if !ok {
		return
	}
	if _, err := s.Registry.role(r.Context(), s.Registry.Pool, a, true); err != nil {
		failHTTP(w, err)
		return
	}
	commit := r.URL.Query().Get("source_commit")
	if commit != "" && !revision.MatchString(commit) {
		failHTTP(w, problem(400, "invalid_source_commit"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, bootstrapArchiveLimit)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		failHTTP(w, problem(400, "bootstrap_archive_size"))
		return
	}
	b, err := DecodeBootstrapArchive(body)
	if err != nil {
		failHTTP(w, err)
		return
	}
	v, err := s.Registry.Publish(r.Context(), a, b, commit)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 201, map[string]any{"version": v})
}
func (s *Service) activateBootstrap(w http.ResponseWriter, r *http.Request) {
	a, ok := s.registryActor(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "versionID")
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	v, err := s.Registry.Activate(r.Context(), a, id)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]any{"version": v})
}
func (s *Service) bootstrapEvents(w http.ResponseWriter, r *http.Request) {
	a, ok := s.registryActor(w, r)
	if !ok {
		return
	}
	v, err := s.Registry.Events(r.Context(), a)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": v})
}
func (s *Service) bootstrapVersionContent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, false)
	if !ok {
		return
	}
	if a.Human || s.Registry == nil {
		failHTTP(w, problem(403, "task_identity_required"))
		return
	}
	id := chi.URLParam(r, "versionID")
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	opID, err := db.New(s.Registry.Pool).SeeyonPlazaBootstrapWorkerOperation(r.Context(), db.SeeyonPlazaBootstrapWorkerOperationParams{
		WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, TaskID: a.TaskID, VersionID: id,
	})
	if err != nil {
		failHTTP(w, problem(404, "not_found"))
		return
	}
	op, err := s.Store.Operation(r.Context(), opID)
	if err == nil {
		err = s.Host.AuthorizeWorker(r.Context(), a, op)
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	b, err := s.Registry.get(r.Context(), a.WorkspaceID, id)
	if err != nil {
		failHTTP(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-SHA256", Digest(b.Content))
	w.Write(b.Content)
}
