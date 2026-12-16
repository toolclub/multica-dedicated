package agents

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
)

// WorkspaceSnapshot records runtime observations, not a claim of model quality.
// It is stored in the operation receipt and retained by registration's transaction.
type WorkspaceSnapshot struct {
	SchemaVersion int                  `json:"schema_version"`
	CapturedAt    string               `json:"captured_at"`
	Skills        []SnapshotSkill      `json:"skills"`
	Repositories  []SnapshotRepository `json:"repositories"`
	Clients       []string             `json:"clients"`
	Checks        []SnapshotCheck      `json:"checks"`
}
type SnapshotSkill struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Origin string `json:"origin"`
}
type SnapshotRepository struct {
	Path            string `json:"path"`
	Role            string `json:"role"`
	Status          string `json:"status"`
	Branch          string `json:"branch"`
	Commit          string `json:"commit"`
	SourceAvailable bool   `json:"source_available"`
	Index           string `json:"index"`
	Generation      string `json:"generation,omitempty"`
	Service         string `json:"service,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	Reason          string `json:"reason,omitempty"`
}
type SnapshotCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

func validateWorkspaceSnapshot(s *WorkspaceSnapshot) error {
	invalid := func() error { return problem(400, "invalid_workspace_snapshot") }
	if s == nil || s.SchemaVersion != 1 || len(s.Skills) > 512 || len(s.Repositories) > 2000 || len(s.Clients) > 20 || len(s.Checks) == 0 || len(s.Checks) > 512 {
		return invalid()
	}
	if _, err := time.Parse(time.RFC3339Nano, s.CapturedAt); err != nil {
		return invalid()
	}
	raw, err := json.Marshal(s)
	if err != nil || len(raw) > 1<<20 || ScanText(string(raw)) != "" {
		return invalid()
	}
	seen := map[string]bool{}
	for _, skill := range s.Skills {
		if !skillName.MatchString(skill.Name) || len(skill.SHA256) != 64 || !revision.MatchString(skill.SHA256) || seen[skill.Name] || (skill.Origin != "baseline" && skill.Origin != "package" && skill.Origin != "local") {
			return invalid()
		}
		seen[skill.Name] = true
	}
	seen = map[string]bool{}
	for _, repo := range s.Repositories {
		if !validPortablePath(repo.Path) || len(repo.Path) > 1024 || seen[repo.Path] || len(repo.Branch) > 255 || !skillName.MatchString(repo.Role) || len(repo.Index) > 64 {
			return invalid()
		}
		seen[repo.Path] = true
		switch repo.Status {
		case "remote-index":
			u, err := url.Parse(repo.Service)
			if repo.Role != "code" || repo.SourceAvailable || repo.Branch == "" || !revision.MatchString(repo.Commit) || len(repo.Generation) == 0 || len(repo.Generation) > 200 || !revision.MatchString(repo.SHA256) || len(repo.SHA256) != 64 || err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (repo.Reason != "git-permission-denied" && repo.Reason != "remote-only-requested") {
				return invalid()
			}
		case "source-unavailable":
			if repo.Role != "code" || repo.SourceAvailable || repo.Index != "not-applicable" ||
				repo.Branch != "" || repo.Commit != "" || repo.Generation != "" || repo.Service != "" || repo.SHA256 != "" || repo.Reason != "" {
				return invalid()
			}
		case "existing":
			if !repo.SourceAvailable {
				return invalid()
			}
		default:
			return invalid()
		}
	}
	for _, client := range s.Clients {
		if !skillName.MatchString(client) {
			return invalid()
		}
	}
	for _, check := range s.Checks {
		if len(check.Name) == 0 || len(check.Name) > 200 || check.Status != "pass" {
			return invalid()
		}
	}
	return nil
}

// capabilities exposes only reviewed release metadata. Private installation
// observations continue to use the owner-scoped operation endpoint.
func (s *Service) capabilities(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	id := chi.URLParam(r, "listingID")
	release := r.URL.Query().Get("release_id")
	if !validID(id) || (release != "" && !validID(release)) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	raw, sha, releaseID, err := s.Store.Release(r.Context(), a.WorkspaceID, id, release)
	if err != nil {
		failHTTP(w, err)
		return
	}
	var p Package
	if err = json.Unmarshal(raw, &p); err != nil {
		failHTTP(w, err)
		return
	}
	type entry struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Kind   string `json:"kind"`
	}
	files := make([]entry, 0, len(p.Files))
	for _, f := range p.Files {
		kind := "guidance"
		if strings.HasPrefix(f.Path, "skills/") {
			kind = "skill"
		}
		files = append(files, entry{f.Path, f.SHA256, kind})
	}
	respond(w, 200, map[string]any{"release_id": releaseID, "sha256": sha, "agent": p.Agent, "requirements": p.Requirements, "files": files})
}

func validPortablePath(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || path.Clean(value) != value || strings.ContainsAny(value, "\\:") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "." || part == ".." || part == "" {
			return false
		}
		for _, r := range part {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return false
			}
		}
	}
	return true
}
