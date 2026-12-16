// Package webhooks implements Seeyon webhook ingress and execution policy.
package webhooks

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/webhooksign"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// IsAutopilotIngress leaves method enforcement to the POST-only router.
func IsAutopilotIngress(path string) bool {
	token, ok := strings.CutPrefix(path, "/api/webhooks/autopilots/")
	return ok && token != "" && !strings.Contains(token, "/")
}

// SignatureStatus accepts either sender's HMAC header. If both are supplied,
// both must verify; a bad header must never fall back to another credential.
func SignatureStatus(secret string, headers http.Header, body []byte) string {
	if secret == "" {
		return "not_required"
	}
	found := false
	for _, name := range []string{"X-Hub-Signature-256", "X-Multica-Signature-256"} {
		if signature := headers.Get(name); signature != "" {
			found = true
			if !webhooksign.Verify(secret, signature, body) {
				return "invalid"
			}
		}
	}
	if !found {
		return "missing"
	}
	return "valid"
}

func TrustedSignature(status string) bool { return status == "valid" || status == "not_required" }

// InitialDeliveryStatus prevents rejected requests entering the worker queue,
// including when the process stops before writing the HTTP outcome.
func InitialDeliveryStatus(signature string) string {
	if !TrustedSignature(signature) {
		return "rejected"
	}
	return "queued"
}

// Authorize checks the same employee and generation used by task execution,
// before automation creates an issue or task. A nil gate is the native mode.
func Authorize(ctx context.Context, gate func(context.Context, db.AgentTaskQueue) error, principal pgtype.UUID, createdAt pgtype.Timestamptz) error {
	if gate == nil {
		return nil
	}
	if !principal.Valid {
		return ldapauth.ErrRevoked
	}
	if !createdAt.Valid {
		createdAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	}
	return gate(ctx, db.AgentTaskQueue{OriginatorUserID: principal, CreatedAt: createdAt})
}
