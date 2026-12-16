package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

const (
	testSkillHubBase = "https://skillhub.example.com"
	testSkillHubPAT  = "ucpat_round_trip_secret"
)

func resetSkillHubInstanceConfig(t *testing.T) {
	t.Helper()
	if testPool == nil {
		return
	}
	if _, err := testPool.Exec(context.Background(),
		`DELETE FROM instance_config WHERE key IN ('skillhub_base_url','skillhub_token')`,
	); err != nil {
		t.Fatalf("reset instance_config: %v", err)
	}
}

func withTestSecretKeyring(t *testing.T) {
	t.Helper()
	ring, err := secretbox.NewKeyring("current", map[string][]byte{
		"current": bytes.Repeat([]byte{7}, secretbox.KeySize),
	})
	if err != nil {
		t.Fatalf("keyring: %v", err)
	}
	previous := testHandler.Secrets
	testHandler.Secrets = ring
	t.Cleanup(func() {
		testHandler.Secrets = previous
		resetSkillHubInstanceConfig(t)
	})
}

func skillHubAdminID(t *testing.T) string {
	t.Helper()
	return dbfx.Insert(t, "user", testutil.Cols{
		"name":           "SkillHub Config Admin",
		"email":          "skillhub-config-admin@example.com",
		"is_super_admin": true,
	})
}

func putAdminConfig(t *testing.T, adminID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	req := newRequest(http.MethodPut, "/api/admin/config", body)
	req.Header.Set("X-User-ID", adminID)
	rec := httptest.NewRecorder()
	testHandler.UpdateAdminInstanceConfig(rec, req)
	return rec
}

func TestAdminSkillHubConfigRoundTrip(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("no database available")
	}
	withTestSecretKeyring(t)
	resetSkillHubInstanceConfig(t)
	adminID := skillHubAdminID(t)

	rec := putAdminConfig(t, adminID, map[string]any{
		"skillhub_base_url": testSkillHubBase,
		"skillhub_token":    testSkillHubPAT,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT config: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), testSkillHubPAT) {
		t.Fatal("PUT response leaked the token")
	}

	// The row must be ciphertext, never the plaintext credential.
	var stored string
	if err := testPool.QueryRow(context.Background(),
		`SELECT value #>> '{}' FROM instance_config WHERE key = 'skillhub_token'`,
	).Scan(&stored); err != nil {
		t.Fatalf("read stored token: %v", err)
	}
	if strings.Contains(stored, testSkillHubPAT) {
		t.Fatal("token stored in plaintext")
	}

	cfg := testHandler.resolveSkillHubConfig(context.Background())
	if cfg.BaseURL != testSkillHubBase || cfg.Token != testSkillHubPAT {
		t.Fatalf("resolved config = %q/%q", cfg.BaseURL, cfg.Token)
	}

	// GET returns only the mask.
	req := newRequest(http.MethodGet, "/api/admin/config", nil)
	req.Header.Set("X-User-ID", adminID)
	getRec := httptest.NewRecorder()
	testHandler.GetAdminInstanceConfig(getRec, req)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET config: %d %s", getRec.Code, getRec.Body.String())
	}
	if strings.Contains(getRec.Body.String(), testSkillHubPAT) {
		t.Fatal("GET response leaked the token")
	}
	var resp adminInstanceConfigResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if !resp.Values.SkillHubTokenSet || resp.Values.SkillHubTokenHint != "****cret" {
		t.Fatalf("token projection = set:%v hint:%q", resp.Values.SkillHubTokenSet, resp.Values.SkillHubTokenHint)
	}

	// Saving only the base URL must keep the token.
	rec = putAdminConfig(t, adminID, map[string]any{"skillhub_base_url": testSkillHubBase})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT base only: %d %s", rec.Code, rec.Body.String())
	}
	if cfg := testHandler.resolveSkillHubConfig(context.Background()); cfg.Token != testSkillHubPAT {
		t.Fatalf("token lost after base-only save: %q", cfg.Token)
	}

	// Explicit clear removes the override.
	rec = putAdminConfig(t, adminID, map[string]any{"clear_skillhub_token": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT clear: %d %s", rec.Code, rec.Body.String())
	}
	if cfg := testHandler.resolveSkillHubConfig(context.Background()); cfg.Token != "" {
		t.Fatalf("token still resolved after clear: %q", cfg.Token)
	}
}

func TestAdminSkillHubConfigValidatesBaseURL(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("no database available")
	}
	withTestSecretKeyring(t)
	resetSkillHubInstanceConfig(t)
	adminID := skillHubAdminID(t)

	rec := putAdminConfig(t, adminID, map[string]any{"skillhub_base_url": "ftp://registry"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid base URL: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminSkillHubTokenRequiresKeyring(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("no database available")
	}
	resetSkillHubInstanceConfig(t)
	t.Cleanup(func() { resetSkillHubInstanceConfig(t) })
	previous := testHandler.Secrets
	testHandler.Secrets = nil
	t.Cleanup(func() { testHandler.Secrets = previous })
	adminID := skillHubAdminID(t)

	rec := putAdminConfig(t, adminID, map[string]any{
		"skillhub_base_url": testSkillHubBase,
		"skillhub_token":    "ucpat_no_keyring",
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("token without keyring: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminSkillHubTestEndpoint(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("no database available")
	}
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/me":
			// Native shape: the principal sits directly under data.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "ok",
				"data": map[string]any{"userId": "usr_1", "displayName": "skillhub-bot"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer registry.Close()

	withTestSecretKeyring(t)
	resetSkillHubInstanceConfig(t)
	adminID := skillHubAdminID(t)
	if rec := putAdminConfig(t, adminID, map[string]any{
		"skillhub_base_url": registry.URL,
		"skillhub_token":    "ucpat_probe",
	}); rec.Code != http.StatusOK {
		t.Fatalf("seed config: %d %s", rec.Code, rec.Body.String())
	}

	req := newRequest(http.MethodPost, "/api/admin/skillhub/test", map[string]any{})
	req.Header.Set("X-User-ID", adminID)
	rec := httptest.NewRecorder()
	testHandler.TestAdminSkillHub(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("probe: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK       bool   `json:"ok"`
		Identity string `json:"identity"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	if !out.OK || out.Identity != "skillhub-bot" {
		t.Fatalf("probe result = %+v", out)
	}
}
