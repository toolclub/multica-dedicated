package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func testSkillArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	writer := zip.NewWriter(buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := io.WriteString(entry, files[name]); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestParseSkillHubRef(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		namespace string
		slug      string
		version   string
		ok        bool
	}{
		{name: "coordinate", raw: "@v5-dev/demo", namespace: "v5-dev", slug: "demo", ok: true},
		{name: "coordinate with version", raw: "@v5-dev/demo@1.5.0", namespace: "v5-dev", slug: "demo", version: "1.5.0", ok: true},
		{name: "page url", raw: "https://skillhub.example.com/space/v5-dev/demo", namespace: "v5-dev", slug: "demo", ok: true},
		{name: "page url with version", raw: "https://skillhub.example.com/space/v5-dev/demo?version=1.2.3", namespace: "v5-dev", slug: "demo", version: "1.2.3", ok: true},
		{name: "bare pair is not skillhub", raw: "v5-dev/demo", ok: false},
		{name: "other url", raw: "https://github.com/a/b", ok: false},
		{name: "empty", raw: "  ", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			namespace, slug, version, ok := parseSkillHubRef(tc.raw)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				return
			}
			if namespace != tc.namespace || slug != tc.slug || version != tc.version {
				t.Fatalf("got %q/%q@%q, want %q/%q@%q", namespace, slug, version, tc.namespace, tc.slug, tc.version)
			}
		})
	}
}

func TestDetectImportSourcePrefersSkillHubWhenConfigured(t *testing.T) {
	t.Setenv(skillHubBaseURLEnv, "https://skillhub.example.com/")
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	source, normalized, err := detectImportSource("https://skillhub.example.com/space/v5-dev/demo")
	if err != nil || source != sourceSkillHub {
		t.Fatalf("url: source=%v err=%v", source, err)
	}
	if normalized != "https://skillhub.example.com/space/v5-dev/demo" {
		t.Fatalf("normalized = %q", normalized)
	}

	source, normalized, err = detectImportSource("@v5-dev/demo@1.0.0")
	if err != nil || source != sourceSkillHub || normalized != "@v5-dev/demo@1.0.0" {
		t.Fatalf("coordinate: source=%v normalized=%q err=%v", source, normalized, err)
	}

	// Existing sources keep their meaning.
	source, _, err = detectImportSource("https://github.com/o/r")
	if err != nil || source != sourceGitHub {
		t.Fatalf("github: source=%v err=%v", source, err)
	}
	source, _, err = detectImportSource("https://clawhub.ai/owner/skill")
	if err != nil || source != sourceClawHub {
		t.Fatalf("clawhub: source=%v err=%v", source, err)
	}
	source, _, err = detectImportSource("owner/skill")
	if err != nil || source != sourceClawHub {
		t.Fatalf("bare slug must stay clawhub: source=%v err=%v", source, err)
	}
}

func TestDetectImportSourceSkillHubNeedsOnlyBaseURL(t *testing.T) {
	// A credential is optional: anonymous access covers PUBLIC skills, so an
	// operator who only publishes public skills can skip the token entirely.
	t.Setenv(skillHubBaseURLEnv, "https://skillhub.example.com")
	t.Setenv(skillHubTokenEnv, "")

	source, _, err := detectImportSource("https://skillhub.example.com/space/v5-dev/demo")
	if err != nil || source != sourceSkillHub {
		t.Fatalf("base-url-only registry: source=%v err=%v", source, err)
	}

	t.Setenv(skillHubBaseURLEnv, "")
	source, _, err = detectImportSource("https://skillhub.example.com/space/v5-dev/demo")
	if err == nil {
		t.Fatalf("expected an unsupported-source error without a base URL, got %v", source)
	}
}

func TestFetchFromSkillHub(t *testing.T) {
	packageBytes := testSkillArchive(t, map[string]string{
		"SKILL.md":        "---\nname: demo-skill\ndescription: A demo\n---\n# Demo\n",
		"references/a.md": "reference body",
		"scripts/run.sh":  "echo hi",
	})

	var sawAuthorization string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/skills/v5-dev/demo/resolve", func(w http.ResponseWriter, r *http.Request) {
		sawAuthorization = r.Header.Get("Authorization")
		if version := r.URL.Query().Get("version"); version != "" {
			http.Error(w, "unexpected version", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"msg":  "ok",
			"data": map[string]any{
				"skillId":     1,
				"namespace":   "v5-dev",
				"slug":        "demo",
				"version":     "1.5.0",
				"versionId":   294,
				"fingerprint": "sha256:abc",
				"downloadUrl": "/api/v1/skills/v5-dev/demo/download",
			},
		})
	})
	mux.HandleFunc("/api/v1/skills/v5-dev/demo/download", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(packageBytes)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	imported, err := fetchFromSkillHub(context.Background(), server.Client(), "@v5-dev/demo", "")
	if err != nil {
		t.Fatalf("fetchFromSkillHub: %v", err)
	}
	if sawAuthorization != "Bearer ucpat_test" {
		t.Fatalf("authorization header = %q", sawAuthorization)
	}
	if imported.name != "demo-skill" || imported.description != "A demo" {
		t.Fatalf("name/description = %q/%q", imported.name, imported.description)
	}
	if len(imported.files) != 2 {
		t.Fatalf("files = %d, want 2", len(imported.files))
	}
	origin := imported.origin
	if origin["type"] != "skillhub" || origin["namespace"] != "v5-dev" || origin["slug"] != "demo" {
		t.Fatalf("origin identity = %#v", origin)
	}
	if origin["version"] != "1.5.0" || origin["version_id"] != "294" || origin["fingerprint"] != "sha256:abc" {
		t.Fatalf("origin version fields = %#v", origin)
	}
	if origin["registry"] != server.URL || origin["source_url"] != server.URL+"/space/v5-dev/demo" {
		t.Fatalf("origin registry/source = %#v", origin)
	}
}

func TestFetchFromSkillHubAnonymous(t *testing.T) {
	packageBytes := testSkillArchive(t, map[string]string{
		"SKILL.md": "---\nname: demo-skill\ndescription: A demo\n---\n# Demo\n",
	})
	var sawAuthorization string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/skills/v5-dev/demo/resolve", func(w http.ResponseWriter, r *http.Request) {
		sawAuthorization = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"namespace": "v5-dev", "slug": "demo", "version": "1.5.0", "versionId": 294,
				"fingerprint": "sha256:abc", "downloadUrl": "/api/v1/skills/v5-dev/demo/download",
			},
		})
	})
	mux.HandleFunc("/api/v1/skills/v5-dev/demo/download", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(packageBytes)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "")

	imported, err := fetchFromSkillHub(context.Background(), server.Client(), "@v5-dev/demo", "")
	if err != nil {
		t.Fatalf("anonymous fetch: %v", err)
	}
	if sawAuthorization != "" {
		t.Fatalf("anonymous request sent an Authorization header: %q", sawAuthorization)
	}
	if imported.name != "demo-skill" {
		t.Fatalf("name = %q", imported.name)
	}
}

func TestFetchFromSkillHubPackageTooLarge(t *testing.T) {
	files := map[string]string{
		"SKILL.md": "---\nname: big\ndescription: big\n---\n# Big\n",
	}
	for i := 0; i <= maxImportFileCount; i++ {
		files[fmt.Sprintf("references/%03d.md", i)] = "x"
	}
	packageBytes := testSkillArchive(t, files)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/skills/ns/big/resolve", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"namespace": "ns", "slug": "big", "version": "1.0.0", "versionId": 1,
				"fingerprint": "sha256:x", "downloadUrl": "/api/v1/skills/ns/big/download",
			},
		})
	})
	mux.HandleFunc("/api/v1/skills/ns/big/download", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(packageBytes)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	_, err := fetchFromSkillHub(context.Background(), server.Client(), "@ns/big", "")
	if !isCapError(err) {
		t.Fatalf("err = %v, want a cap error instead of an outage", err)
	}
	status, _ := importFetchErrorResponse(context.Background(), err)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", status)
	}
}

func TestFetchFromSkillHubInvalidArchive(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/skills/ns/broken/resolve", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"namespace": "ns", "slug": "broken", "version": "1.0.0", "versionId": 1,
				"fingerprint": "sha256:x", "downloadUrl": "/api/v1/skills/ns/broken/download",
			},
		})
	})
	mux.HandleFunc("/api/v1/skills/ns/broken/download", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("this is not a zip"))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	_, err := fetchFromSkillHub(context.Background(), server.Client(), "@ns/broken", "")
	if !errors.Is(err, errSkillHubPackageInvalid) {
		t.Fatalf("err = %v, want errSkillHubPackageInvalid", err)
	}
	status, _ := importFetchErrorResponse(context.Background(), err)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", status)
	}
}

func TestFetchFromSkillHubErrors(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantErr error
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, body: `{"code":401,"msg":"Authentication required"}`, wantErr: errSkillHubUnauthorized},
		{name: "not found as 400", status: http.StatusBadRequest, body: `{"code":400,"msg":"Skill not found: demo"}`, wantErr: errSkillHubNotFound},
		{name: "server error", status: http.StatusInternalServerError, body: `{"code":500,"msg":"boom"}`, wantErr: errSkillHubUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			t.Setenv(skillHubBaseURLEnv, server.URL)
			t.Setenv(skillHubTokenEnv, "ucpat_test")

			_, err := fetchFromSkillHub(context.Background(), server.Client(), "@ns/skill", "")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestFetchFromSkillHubDownloadCap(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/skills/ns/skill/resolve", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"namespace": "ns", "slug": "skill", "version": "1.0.0", "versionId": 1,
				"fingerprint": "sha256:x", "downloadUrl": "/download",
			},
		})
	})
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("a"), maxSkillHubDownloadSize+1))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	_, err := fetchFromSkillHub(context.Background(), server.Client(), "@ns/skill", "")
	if !isCapError(err) {
		t.Fatalf("err = %v, want a cap error", err)
	}
}

func TestSkillHubDownloadRejectsForeignHost(t *testing.T) {
	client, ok := newSkillHubClient(nil)
	if ok {
		t.Fatal("client must not be configured without env")
	}
	t.Setenv(skillHubBaseURLEnv, "https://skillhub.example.com")
	t.Setenv(skillHubTokenEnv, "ucpat_test")
	client, ok = newSkillHubClient(httptest.NewServer(http.NotFoundHandler()).Client())
	if !ok {
		t.Fatal("client should be configured")
	}
	if _, err := client.absoluteDownloadURL("https://evil.example.com/pkg.zip"); err == nil {
		t.Fatal("foreign host must be rejected")
	}
	if got, err := client.absoluteDownloadURL("/api/v1/download"); err != nil || got != "https://skillhub.example.com/api/v1/download" {
		t.Fatalf("relative url = %q err=%v", got, err)
	}
}

func TestSkillHubSearchMapping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/web/skills" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("size") != "20" || r.URL.Query().Get("page") != "0" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"items": []map[string]any{
					{
						"namespace": "v5-dev", "slug": "demo", "displayName": "Demo",
						"summary": "s", "visibility": "NAMESPACE_ONLY", "downloadCount": 7,
						"publishedVersion": map[string]any{"version": "1.5.0"},
					},
				},
				"total": 1,
			},
		})
	}))
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")

	client, ok := newSkillHubClient(server.Client())
	if !ok {
		t.Fatal("client should be configured")
	}
	items, total, err := client.search(context.Background(), "", "", 0, 20)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("items/total = %d/%d", len(items), total)
	}
	if items[0].Version != "1.5.0" || items[0].Visibility != "NAMESPACE_ONLY" || items[0].DownloadCount != 7 {
		t.Fatalf("item = %#v", items[0])
	}
}

func TestSkillHubResolveCache(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "ok",
			"data": map[string]any{
				"namespace": "ns", "slug": "skill", "version": "1.0.0", "versionId": 1,
				"fingerprint": "sha256:x", "downloadUrl": "/download",
			},
		})
	}))
	defer server.Close()
	t.Setenv(skillHubBaseURLEnv, server.URL)
	t.Setenv(skillHubTokenEnv, "ucpat_test")
	resetSkillHubResolveCache()
	t.Cleanup(resetSkillHubResolveCache)

	client, _ := newSkillHubClient(server.Client())
	for i := 0; i < 2; i++ {
		if _, err := cachedSkillHubResolve(context.Background(), client, "ns", "skill"); err != nil {
			t.Fatalf("resolve: %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("resolve calls = %d, want 1 (second must hit the cache)", calls)
	}
}

func TestSkillHubUpdateAvailable(t *testing.T) {
	latest := skillHubResolved{Version: "1.6.0", VersionID: 300, Fingerprint: "sha256:new"}
	cases := []struct {
		name              string
		originVersion     string
		originVersionID   string
		originFingerprint string
		want              bool
	}{
		{name: "same fingerprint", originFingerprint: "sha256:new", want: false},
		{name: "different fingerprint", originFingerprint: "sha256:old", want: true},
		{name: "same version id", originVersionID: "300", want: false},
		{name: "different version id", originVersionID: "294", want: true},
		{name: "same version string", originVersion: "1.6.0", want: false},
		{name: "older version string", originVersion: "1.5.0", want: true},
		{name: "no provenance", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := skillHubUpdateAvailable(tc.originVersion, tc.originVersionID, tc.originFingerprint, latest); got != tc.want {
				t.Fatalf("update_available = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuildSkillArchive(t *testing.T) {
	files := []db.SkillFile{
		{Path: "references/b.md", Content: "b"},
		{Path: "references/a.md", Content: "a"},
		{Path: "../escape.md", Content: "evil"},
		{Path: "SKILL.md", Content: "duplicate must be skipped"},
	}
	body, err := buildSkillArchive("demo", "1.5.0", "# Demo", files)
	if err != nil {
		t.Fatalf("buildSkillArchive: %v", err)
	}
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	names := make([]string, 0, len(reader.File))
	for _, file := range reader.File {
		names = append(names, file.Name)
	}
	want := []string{"SKILL.md", "references/a.md", "references/b.md"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("entries = %v, want %v", names, want)
	}
	for _, file := range reader.File {
		if file.Name != "SKILL.md" {
			continue
		}
		opened, err := file.Open()
		if err != nil {
			t.Fatalf("open SKILL.md: %v", err)
		}
		content, _ := io.ReadAll(opened)
		opened.Close()
		if string(content) != "# Demo" {
			t.Fatalf("SKILL.md = %q", content)
		}
	}
}

func TestArchiveFilename(t *testing.T) {
	cases := map[string]string{
		"demo/1.5.0": "demo-1.5.0.zip",
		"demo":       "demo.zip",
		`bad"name`:   "bad-name.zip",
		"":           "skill.zip",
	}
	inputs := map[string][2]string{
		"demo/1.5.0": {"demo", "1.5.0"},
		"demo":       {"demo", ""},
		`bad"name`:   {`bad"name`, ""},
		"":           {"", ""},
	}
	for key, want := range cases {
		in := inputs[key]
		if got := archiveFilename(in[0], in[1]); got != want {
			t.Fatalf("archiveFilename(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}
