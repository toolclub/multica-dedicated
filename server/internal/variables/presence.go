// 变量"是否存在"的只读判据。 by AI.Coding
package variables

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MissingNames reports which of the referenced names the user has NOT
// configured: absent, revoked, or already expired.
//
// It is the read-only presence mirror of BuildTaskOverlay's gate and must stay
// in step with it ("absent, revoked or expired counts as missing"). It differs
// in what it deliberately does NOT do: no decryption, no TouchUserVariable, no
// audit rows. A list projection runs it per viewer, so it must not read
// plaintext or write anything.
//
// refs is the reference set the caller wants judged. Pass the agent's own
// references, or the *effective* set (agent + bound workspace MCP servers) when
// the answer must match what dispatch will actually resolve — the sharing
// projection does the latter, mirroring BuildTaskOverlay's merge.
func MissingNames(ctx context.Context, q *db.Queries, userID pgtype.UUID, refs []string) ([]string, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	rows, err := q.ListActiveUserVariablesByNames(ctx, db.ListActiveUserVariablesByNamesParams{
		UserID: userID,
		Names:  refs,
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	have := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.ExpiresAt.Valid && row.ExpiresAt.Time.Before(now) {
			continue
		}
		have[row.Name] = struct{}{}
	}
	var missing []string
	for _, name := range refs {
		if _, ok := have[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing, nil
}
