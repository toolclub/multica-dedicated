// Workspace credential-sharing confirmation policy endpoints: default off,
// owner/admin gate, validation and persistence. Covers AC2 of
// `changes/active/2026-10-18-agent-sharing-usability/spec.md`.
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCredentialSharingPolicyEndpoints(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "credential-sharing-policy")
	owner := loadMemberRow(t, wsID, ownerID)
	plain := loadMemberRow(t, wsID, testUserID) // seedWorkspace adds testUserID as a plain member

	// Seed an unrelated key so the merge contract (preserve other settings)
	// is observable rather than inferred from an empty object.
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace SET settings = '{"foreign_agent_policy":"deny"}'::jsonb WHERE id = $1`, wsID); err != nil {
		t.Fatalf("seed workspace settings: %v", err)
	}

	api := &sharing.API{Q: testHandler.Queries}
	call := func(method, body string, m db.Member) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/credential-sharing-policy", strings.NewReader(body))
		req = req.WithContext(middleware.SetMemberContext(req.Context(), wsID, m))
		rec := httptest.NewRecorder()
		if method == http.MethodGet {
			api.GetCredentialSharingPolicy(rec, req)
		} else {
			api.PutCredentialSharingPolicy(rec, req)
		}
		return rec
	}
	modeOf := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode policy body %q: %v", rec.Body.String(), err)
		}
		mode, _ := out["mode"].(string)
		return mode
	}
	settings := func() map[string]any {
		t.Helper()
		var raw []byte
		if err := testPool.QueryRow(context.Background(),
			`SELECT settings FROM workspace WHERE id = $1`, wsID).Scan(&raw); err != nil {
			t.Fatalf("load workspace settings: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("decode workspace settings %q: %v", raw, err)
		}
		return m
	}

	// 1) A workspace that never wrote the key reads as off.
	rec := call(http.MethodGet, "", owner)
	if rec.Code != http.StatusOK || modeOf(rec) != sharing.ConfirmationPolicyOff {
		t.Fatalf("缺省凭据确认策略应为 off，got %d %s", rec.Code, rec.Body.String())
	}
	if _, written := settings()[sharing.ConfirmationPolicyKey]; written {
		t.Fatalf("GET 不应写入 settings: %v", settings())
	}

	// 2) Both verbs are owner/admin-only, same gate as the foreign agent policy.
	if rec := call(http.MethodGet, "", plain); rec.Code != http.StatusForbidden {
		t.Fatalf("普通成员 GET 应 403，got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPut, `{"mode":"required"}`, plain); rec.Code != http.StatusForbidden {
		t.Fatalf("普通成员 PUT 应 403，got %d %s", rec.Code, rec.Body.String())
	}
	if _, written := settings()[sharing.ConfirmationPolicyKey]; written {
		t.Fatalf("被拒的 PUT 不应写入 settings: %v", settings())
	}

	// 3) Invalid values are rejected without touching settings.
	for _, body := range []string{`{"mode":"yes"}`, `{}`, `{"mode":""}`, `{`} {
		if rec := call(http.MethodPut, body, owner); rec.Code != http.StatusBadRequest {
			t.Fatalf("非法请求 %q 应 400，got %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if _, written := settings()[sharing.ConfirmationPolicyKey]; written {
		t.Fatalf("非法 PUT 不应写入 settings: %v", settings())
	}

	// 4) Switching to required persists the key and leaves other settings alone.
	rec = call(http.MethodPut, `{"mode":"required"}`, owner)
	if rec.Code != http.StatusOK || modeOf(rec) != sharing.ConfirmationPolicyRequired {
		t.Fatalf("PUT required 应返回 required，got %d %s", rec.Code, rec.Body.String())
	}
	persisted := settings()
	if got, _ := persisted[sharing.ConfirmationPolicyKey].(string); got != sharing.ConfirmationPolicyRequired {
		t.Fatalf("settings.%s = %v, want required", sharing.ConfirmationPolicyKey, persisted[sharing.ConfirmationPolicyKey])
	}
	if got, _ := persisted["foreign_agent_policy"].(string); got != "deny" {
		t.Fatalf("合并不应覆盖其它 settings 键，got %v", persisted)
	}
	if rec := call(http.MethodGet, "", owner); modeOf(rec) != sharing.ConfirmationPolicyRequired {
		t.Fatalf("写入后 GET 应为 required，got %s", rec.Body.String())
	}

	// 5) Switching back to off is symmetric.
	rec = call(http.MethodPut, `{"mode":"off"}`, owner)
	if rec.Code != http.StatusOK || modeOf(rec) != sharing.ConfirmationPolicyOff {
		t.Fatalf("PUT off 应返回 off，got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "", owner); modeOf(rec) != sharing.ConfirmationPolicyOff {
		t.Fatalf("切回后 GET 应为 off，got %s", rec.Body.String())
	}
}
