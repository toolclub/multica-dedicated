package middleware

import (
	"context"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// SuperAdminEmailsEnv is a comma-separated allow-list of account emails that are
// promoted to instance super admin the first time they authenticate. It exists
// so operators can bootstrap the flag without hand-editing the database; once
// set, the `user.is_super_admin` column is the source of truth and the env var
// can be removed.
const SuperAdminEmailsEnv = "SUPER_ADMIN_EMAILS"

// IsSuperAdmin reports whether userID is an instance super admin.
//
// It also performs the one-time env bootstrap: when the account's email appears
// in SUPER_ADMIN_EMAILS and the flag is not yet set, the flag is written before
// returning true. This is intentionally idempotent and safe to call from a
// membership-failure path — it only runs when the caller has no member row.
func IsSuperAdmin(ctx context.Context, queries *db.Queries, userID string) bool {
	if queries == nil || userID == "" {
		return false
	}
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		return false
	}
	user, err := queries.GetUser(ctx, userUUID)
	if err != nil {
		return false
	}
	if user.IsSuperAdmin {
		return true
	}
	if !emailInSuperAdminAllowList(user.Email) {
		return false
	}
	promoted, err := queries.SetUserSuperAdmin(ctx, db.SetUserSuperAdminParams{
		ID:           user.ID,
		IsSuperAdmin: true,
	})
	if err != nil {
		return false
	}
	return promoted.IsSuperAdmin
}

// emailInSuperAdminAllowList compares case-insensitively against
// SUPER_ADMIN_EMAILS, ignoring surrounding whitespace and empty entries.
func emailInSuperAdminAllowList(email string) bool {
	raw := strings.TrimSpace(os.Getenv(SuperAdminEmailsEnv))
	if raw == "" || email == "" {
		return false
	}
	target := strings.ToLower(strings.TrimSpace(email))
	for _, candidate := range strings.Split(raw, ",") {
		if strings.EqualFold(strings.TrimSpace(candidate), target) {
			return true
		}
	}
	return false
}
