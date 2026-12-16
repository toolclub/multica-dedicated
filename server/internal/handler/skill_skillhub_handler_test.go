package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func requireSkillHubTestDB(t *testing.T) {
	t.Helper()
	if testHandler == nil || testPool == nil {
		t.Skip("no database available")
	}
}

// The registry answer used by the tests below: a published 1.6.0 whose
// fingerprint differs from the installed 1.5.0.
func newSkillHubResolveServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/skills/v5-dev/demo/resolve" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer ucpat_test" {
			t.Errorf("authorization = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"skillId": 1, "namespace": "v5-dev", "slug": "demo",
				"version": "1.6.0", "versionId": 300,
				"fingerprint": "sha256:new",
				"downloadUrl": "/api/v1/skills/v5-dev/demo/download",
			},
		})
	}))
}

func updateSkillOriginForTest(t *testing.T, skillID, originJSON string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(),
		`UPDATE skill SET config = $1::jsonb WHERE id = $2`, originJSON, skillID); err != nil {
		t.Fatalf("update skill origin: %v", err)
	}
}

func TestCheckSkillUpdatesReportsNewerVersion(t *testing.T) {
	requireSkillHubTestDB(t)
	resetSkillHubResolveCache()
	t.Cleanup(resetSkillHubResolveCache)

	server := newSkillHubResolveServer(t)
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	skillID := insertHandlerTestSkill(t, "skillhub-update", "body")
	updateSkillOriginForTest(t, skillID, `{
		"origin": {
			"type": "skillhub",
			"registry": "`+server.URL+`",
			"namespace": "v5-dev",
			"slug": "demo",
			"version": "1.5.0",
			"version_id": "294",
			"fingerprint": "sha256:old"
		}
	}`)

	req := newRequest(http.MethodPost, "/api/skills/updates", map[string]any{
		"ids": []string{skillID},
	})
	rec := httptest.NewRecorder()
	testHandler.CheckSkillUpdates(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("CheckSkillUpdates: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []skillUpdateCheckResult `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(resp.Items))
	}
	item := resp.Items[0]
	if item.Status != "ok" || !item.UpdateAvailable {
		t.Fatalf("item = %+v, want ok/update", item)
	}
	if item.CurrentVersion != "1.5.0" || item.LatestVersion != "1.6.0" {
		t.Fatalf("versions = %q -> %q", item.CurrentVersion, item.LatestVersion)
	}
}

func TestCheckSkillUpdatesSkipsNonSkillHubSkills(t *testing.T) {
	requireSkillHubTestDB(t)
	server := newSkillHubResolveServer(t)
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	skillID := insertHandlerTestSkill(t, "skillhub-unsupported", "body")
	req := newRequest(http.MethodPost, "/api/skills/updates", map[string]any{
		"ids": []string{skillID},
	})
	rec := httptest.NewRecorder()
	testHandler.CheckSkillUpdates(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("CheckSkillUpdates: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []skillUpdateCheckResult `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Status != "unsupported" {
		t.Fatalf("items = %+v, want unsupported", resp.Items)
	}
}

func TestExportSkillArchiveIncludesSkillMd(t *testing.T) {
	requireSkillHubTestDB(t)
	skillID := insertHandlerTestSkill(t, "skillhub-export", "# Export body")
	if _, err := testPool.Exec(context.Background(),
		`INSERT INTO skill_file (skill_id, path, content) VALUES ($1, 'references/a.md', 'ref body')`,
		skillID,
	); err != nil {
		t.Fatalf("insert skill file: %v", err)
	}

	req := newRequest(http.MethodGet, "/api/skills/"+skillID+"/archive", nil)
	req = withURLParam(req, "id", skillID)
	rec := httptest.NewRecorder()
	testHandler.ExportSkillArchive(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ExportSkillArchive: %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("content-type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, ".zip") {
		t.Fatalf("content-disposition = %q", got)
	}

	archive, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	names := map[string]bool{}
	for _, file := range archive.File {
		names[file.Name] = true
	}
	if !names["SKILL.md"] || !names["references/a.md"] {
		t.Fatalf("entries = %v, want SKILL.md and references/a.md", names)
	}
	for _, file := range archive.File {
		if file.Name != "SKILL.md" {
			continue
		}
		opened, err := file.Open()
		if err != nil {
			t.Fatalf("open SKILL.md: %v", err)
		}
		body, _ := io.ReadAll(opened)
		opened.Close()
		if string(body) != "# Export body" {
			t.Fatalf("SKILL.md = %q", body)
		}
	}
}

func TestSearchSkillHubProxiesRegistry(t *testing.T) {
	requireSkillHubTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/web/skills" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"items": []map[string]any{{
					"namespace": "v5-dev", "slug": "demo", "displayName": "Demo",
					"summary": "A demo", "visibility": "PUBLIC", "downloadCount": 7,
					"publishedVersion": map[string]any{"version": "1.6.0"},
				}},
				"total": 1,
			},
		})
	}))
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	req := newRequest(http.MethodGet, "/api/skills/skillhub/search?q=demo", nil)
	rec := httptest.NewRecorder()
	testHandler.SearchSkillHub(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("SearchSkillHub: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []skillHubSearchItem `json:"items"`
		Total int                  `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 || len(resp.Items) != 1 {
		t.Fatalf("total/items = %d/%d", resp.Total, len(resp.Items))
	}
	if resp.Items[0].Slug != "demo" || resp.Items[0].Version != "1.6.0" {
		t.Fatalf("item = %+v", resp.Items[0])
	}
}
