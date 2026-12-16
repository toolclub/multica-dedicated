package webhooks

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/webhooksign"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestAutopilotIngressScope(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/webhooks/autopilots/awt_test":       true,
		"/api/webhooks/autopilots/":               false,
		"/api/webhooks/autopilots/awt_test/extra": false,
		"/api/webhooks/github":                    false,
		"/api/webhooks/vcs/test":                  false,
	} {
		if got := IsAutopilotIngress(path); got != want {
			t.Errorf("%s: got %v", path, got)
		}
	}
}

func TestSenderSignatureAndRejection(t *testing.T) {
	body := []byte(`{"event":"issue.status_changed"}`)
	valid := webhooksign.Sign("secret", body)
	for _, tc := range []struct{ name, hub, multica, want string }{
		{"missing", "", "", "missing"},
		{"github", valid, "", "valid"},
		{"multica", "", valid, "valid"},
		{"bad", "", "sha256=bad", "invalid"},
		{"conflicting", "sha256=bad", valid, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("X-Hub-Signature-256", tc.hub)
			h.Set("X-Multica-Signature-256", tc.multica)
			got := SignatureStatus("secret", h, body)
			if got != tc.want {
				t.Fatalf("signature: %s", got)
			}
			if InitialDeliveryStatus(got) == "queued" && got != "valid" {
				t.Fatal("unverified request entered queue")
			}
		})
	}
	if SignatureStatus("", http.Header{}, body) != "not_required" {
		t.Fatal("token-only authentication changed")
	}
	if TrustedSignature("unknown") {
		t.Fatal("unknown signature trusted")
	}
}

func TestAuthorizePreservesPrincipalAndRunGeneration(t *testing.T) {
	principal := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	created := pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true}
	denied := errors.New("revoked")
	calls := 0
	gate := func(_ context.Context, task db.AgentTaskQueue) error {
		calls++
		if task.OriginatorUserID != principal || task.CreatedAt != created {
			t.Fatal("authorization identity/generation changed")
		}
		return denied
	}
	if !errors.Is(Authorize(context.Background(), gate, principal, created), denied) {
		t.Fatal("revocation lost")
	}
	if Authorize(context.Background(), gate, pgtype.UUID{}, created) == nil || calls != 1 {
		t.Fatal("missing principal admitted")
	}
	if Authorize(context.Background(), nil, pgtype.UUID{}, created) != nil {
		t.Fatal("native execution changed")
	}
}
