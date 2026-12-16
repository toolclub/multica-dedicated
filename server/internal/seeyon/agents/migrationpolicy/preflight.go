package migrationpolicy

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type Querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Report struct {
	Status         string   `json:"status"`
	LegacyVersions []string `json:"legacy_versions"`
}

// Inspect is read-only. ledger must be a safely quoted SQL identifier supplied
// by the migration runner or the command's pgx.Identifier.Sanitize call.
func Inspect(ctx context.Context, q Querier, ledger string) (Report, error) {
	result := Report{Status: "ready", LegacyVersions: []string{}}
	var relation pgtype.Text
	if err := q.QueryRow(ctx, `SELECT to_regclass($1)::text`, ledger).Scan(&relation); err != nil {
		return result, err
	}
	if !relation.Valid {
		result.Status = "new_database"
		return result, nil
	}
	legacy := make([]string, 0, len(Catalog))
	for _, m := range Catalog {
		legacy = append(legacy, m.LegacyVersion)
	}
	rows, err := q.Query(ctx, `SELECT version FROM `+ledger+` WHERE version=ANY($1::text[]) ORDER BY version`, legacy)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var version string
		if err = rows.Scan(&version); err != nil {
			return result, err
		}
		result.LegacyVersions = append(result.LegacyVersions, version)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	if len(result.LegacyVersions) > 0 {
		result.Status = "legacy_plaza_upgrade_required"
	}
	return result, nil
}

// Check refuses old private preview ledgers before any upstream or namespaced
// migration executes. It never edits, aliases, or fabricates applied entries.
func Check(ctx context.Context, q Querier, ledger string) error {
	r, err := Inspect(ctx, q, ledger)
	if err != nil {
		return fmt.Errorf("Agent Plaza migration preflight: %w", err)
	}
	if len(r.LegacyVersions) > 0 {
		return fmt.Errorf("legacy_plaza_upgrade_required: found %s; no migrations applied. Keep this database with its original preview release, or restore a verified pre-Plaza backup to a separate database. See server/internal/seeyon/agents/docs/migrations.md", strings.Join(r.LegacyVersions, ", "))
	}
	return nil
}
