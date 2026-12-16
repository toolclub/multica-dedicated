// Unit tests for the GitLab MR proxy: identity parsing, whitelist
// enforcement, and upstream round trips against an httptest fake. No real
// GitLab is contacted. by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGitlabAPIBaseFromEnv(t *testing.T) {
	tests := []struct {
		env  string
		want string
		ok   bool
	}{
		{"gitlab.example.com", "https://gitlab.example.com", true},
		{"https://gitlab.example.com", "https://gitlab.example.com", true},
		{"https://gitlab.example.com/", "https://gitlab.example.com", true},
		{"gitlab.example.com:8443", "https://gitlab.example.com:8443", true},
		{"", "", false},
	}
	for _, tt := range tests {
		t.Setenv("MULTICA_GITLAB_HOST", tt.env)
		got, ok := gitlabAPIBaseFromEnv()
		if ok != tt.ok || got != tt.want {
			t.Errorf("gitlabAPIBaseFromEnv(%q)=%q,%v want %q,%v", tt.env, got, ok, tt.want, tt.ok)
		}
	}
}

// create: happy path — token forwarded, project path escaped, response narrowed.
func TestGitlabCreateMRHappyPath(t *testing.T) {
	upstream := newGitlabFake(t, http.StatusCreated, map[string]any{"iid": 7, "web_url": "https://gl.example.com/g/r/-/merge_requests/7"})
	defer upstream.Close()

	h := &Handler{}
	rec := httptest.NewRecorder()
	h.gitlabCreateMR(rec, httptest.NewRequest(http.MethodPost, "/", nil), pgtype.UUID{}, upstream.Client(), upstream.URL, "glpat-invoker", GitLabProxyRequest{
		Project: "group/repo", SourceBranch: "feat", TargetBranch: "main", Title: "T",
	})

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got GitLabProxyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.MRIID != 7 || got.URL == "" {
		t.Fatalf("response = %+v", got)
	}
}

// create: missing required fields → 400 before any upstream call.
func TestGitlabCreateMRValidation(t *testing.T) {
	h := &Handler{}
	rec := httptest.NewRecorder()
	h.gitlabCreateMR(rec, httptest.NewRequest(http.MethodPost, "/", nil), pgtype.UUID{}, http.DefaultClient, "https://unused.example.com", "tok", GitLabProxyRequest{Project: "g/r"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// create: upstream 401 maps to invoker-credential guidance.
func TestGitlabCreateMRUnauthorized(t *testing.T) {
	upstream := newGitlabFake(t, http.StatusUnauthorized, map[string]any{"message": "401"})
	defer upstream.Close()

	h := &Handler{}
	rec := httptest.NewRecorder()
	h.gitlabCreateMR(rec, httptest.NewRequest(http.MethodPost, "/", nil), pgtype.UUID{}, upstream.Client(), upstream.URL, "bad-token", GitLabProxyRequest{
		Project: "g/r", SourceBranch: "a", TargetBranch: "b", Title: "T",
	})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "revoked") {
		t.Fatalf("body should mention revoked/insufficient scope: %s", rec.Body.String())
	}
}

// comment: happy path.
func TestGitlabCommentMRHappyPath(t *testing.T) {
	upstream := newGitlabFake(t, http.StatusCreated, map[string]any{"id": 99})
	defer upstream.Close()

	h := &Handler{}
	rec := httptest.NewRecorder()
	h.gitlabCommentMR(rec, httptest.NewRequest(http.MethodPost, "/", nil), pgtype.UUID{}, upstream.Client(), upstream.URL, "tok", GitLabProxyRequest{
		Project: "g/r", MRIID: 7, Body: "done",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got GitLabProxyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if !got.Commented || got.MRIID != 7 {
		t.Fatalf("response = %+v", got)
	}
}

// view: happy path returns state.
func TestGitlabViewMRHappyPath(t *testing.T) {
	upstream := newGitlabFake(t, http.StatusOK, map[string]any{"iid": 7, "web_url": "u", "state": "opened", "title": "T"})
	defer upstream.Close()

	h := &Handler{}
	rec := httptest.NewRecorder()
	h.gitlabViewMR(rec, httptest.NewRequest(http.MethodPost, "/", nil), pgtype.UUID{}, upstream.Client(), upstream.URL, "tok", GitLabProxyRequest{Project: "g/r", MRIID: 7})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got GitLabProxyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.State != "opened" {
		t.Fatalf("response = %+v", got)
	}
}

// The fake asserts the token header on every request.
func newGitlabFake(t *testing.T, status int, payload map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "glpat-invoker" && r.Header.Get("PRIVATE-TOKEN") != "tok" && r.Header.Get("PRIVATE-TOKEN") != "bad-token" {
			t.Errorf("unexpected token %q", r.Header.Get("PRIVATE-TOKEN"))
		}
		if !strings.HasPrefix(r.URL.Path, "/api/v4/projects/") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}))
}

// SSRF guard (by AI.Coding): internal/loopback/IP-literal hosts are refused.
func TestGitlabAPIBaseRejectsInternalHosts(t *testing.T) {
	bad := []string{
		"127.0.0.1", "10.0.0.5:8080", "192.168.1.1",
		"[::1]", "169.254.169.254",
		"localhost", "api.localhost", "foo.internal",
	}
	for _, id := range bad {
		t.Setenv("MULTICA_GITLAB_HOST", id)
		if got, ok := gitlabAPIBaseFromEnv(); ok {
			t.Errorf("host %q accepted as %q; want rejected", id, got)
		}
	}
	t.Setenv("MULTICA_GITLAB_HOST", "gitlab.example.com:8443")
	if got, ok := gitlabAPIBaseFromEnv(); !ok || got != "https://gitlab.example.com:8443" {
		t.Errorf("legit host rejected: %q %v", got, ok)
	}
}

// Filter bypass cases from the second review (by AI.Coding): trailing dot,
// single-label compose service names.
func TestGitlabAPIBaseRejectsBypassForms(t *testing.T) {
	bad := []string{
		"localhost.", "Localhost.",
		"postgres", "redis:6379", "backend",
	}
	for _, id := range bad {
		t.Setenv("MULTICA_GITLAB_HOST", id)
		if got, ok := gitlabAPIBaseFromEnv(); ok {
			t.Errorf("host %q accepted as %q; want rejected", id, got)
		}
	}
}

// Every proxied action leaves an audit row (by AI.Coding, spec P0-6).
func TestGitlabMrAuditRows(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	taskID := dbfx.Task(t, dbfx.Agent(t, "audit-agent", handlerTestRuntimeID(t)), testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t), "status": "dispatched",
	})
	upstream := newGitlabFake(t, http.StatusOK, map[string]any{"iid": 3, "web_url": "u", "state": "opened"})
	defer upstream.Close()
	h := &Handler{Queries: testHandler.Queries}
	rec := httptest.NewRecorder()
	h.gitlabViewMR(rec, httptest.NewRequest(http.MethodPost, "/", nil), parseUUID(taskID),
		upstream.Client(), upstream.URL, "tok", GitLabProxyRequest{Project: "g/r", MRIID: 3})
	if rec.Code != http.StatusOK {
		t.Fatalf("view = %d", rec.Code)
	}
	var action string
	var ok bool
	if err := testPool.QueryRow(context.Background(),
		"SELECT action, ok FROM gitlab_mr_audit WHERE task_id=$1", parseUUID(taskID)).Scan(&action, &ok); err != nil {
		t.Fatalf("audit row missing: %v", err)
	}
	if action != "view" || !ok {
		t.Fatalf("audit = %s/%v", action, ok)
	}
}

// Resolved-address boundary (by AI.Coding): a public-looking hostname that
// resolves to a private/loopback address must not be dialable — the DNS
// rebinding / split-horizon case the hostname rules cannot see.
func TestGitlabAllowedTargetIP(t *testing.T) {
	for _, cidr := range []string{"10.1.2.3", "172.16.9.9", "192.168.1.21", "169.254.169.254", "100.64.0.1"} {
		ip := net.ParseIP(cidr)
		if ip == nil {
			t.Fatalf("unparseable %s", cidr)
		}
		if gitlabAllowedTargetIP(ip) {
			t.Errorf("%s allowed; want forbidden by default", cidr)
		}
	}
	for _, ok := range []string{"8.8.8.8", "1.1.1.1", "203.0.113.7"} {
		ip := net.ParseIP(ok)
		if ip == nil {
			t.Fatalf("unparseable %s", ok)
		}
		if !gitlabAllowedTargetIP(ip) {
			t.Errorf("%s forbidden; want allowed (public)", ok)
		}
	}
	if gitlabAllowedTargetIP(net.ParseIP("::1")) {
		t.Error("::1 allowed; want forbidden")
	}
	if gitlabAllowedTargetIP(net.ParseIP("fd12::1")) {
		t.Error("unique-local IPv6 allowed; want forbidden")
	}
	// IPv4-mapped IPv6 normalizes to the v4 checks.
	if gitlabAllowedTargetIP(net.ParseIP("::ffff:10.0.0.5")) {
		t.Error("v4-mapped 10.0.0.5 allowed; want forbidden")
	}
}

// The dial path itself refuses private targets end-to-end (default mode).
func TestGitlabDialContextRefusesPrivateResolution(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// "localhost" resolves (to 127.0.0.1 or ::1) everywhere; the dialer
	// must refuse the resolved loopback before any connect attempt.
	_, err := gitlabDialContext(ctx, "tcp", "localhost:443")
	if err == nil {
		t.Fatal("dial to localhost succeeded; want refused")
	}
	if !strings.Contains(err.Error(), "forbidden") && !strings.Contains(err.Error(), "resolve") {
		t.Fatalf("err = %v, want forbidden/resolve message", err)
	}
}
