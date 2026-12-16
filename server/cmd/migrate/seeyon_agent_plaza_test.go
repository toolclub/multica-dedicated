package main

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/agents/migrationpolicy"
)

func TestSeeyonPlazaLegacyLedgerStopsBeforeAnyMigration(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ledger := pgx.Identifier{f.schema, "schema_migrations"}.Sanitize()
	if _, err := f.pool.Exec(ctx, "CREATE TABLE "+ledger+" (version text PRIMARY KEY, applied_at timestamptz DEFAULT now())"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "INSERT INTO "+ledger+" (version) VALUES($1)", migrationpolicy.Catalog[0].LegacyVersion); err != nil {
		t.Fatal(err)
	}
	err := runMigrations(ctx, f.pool, runOptions{Direction: "up", Files: f.files, SchemaMigrationsTable: f.tableFQN, AdvisoryLockKey: f.lockKey})
	if err == nil || !strings.Contains(err.Error(), "legacy_plaza_upgrade_required") {
		t.Fatalf("private preview database accepted: %v", err)
	}
	for _, name := range f.tableNames {
		var table pgtype.Text
		if err = f.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, pgx.Identifier{f.schema, name}.Sanitize()).Scan(&table); err != nil || table.Valid {
			t.Fatalf("migration ran before lineage guard: %s %v", name, err)
		}
	}
	var versions []string
	if err = f.pool.QueryRow(ctx, "SELECT array_agg(version ORDER BY version) FROM "+ledger).Scan(&versions); err != nil || len(versions) != 1 || versions[0] != migrationpolicy.Catalog[0].LegacyVersion {
		t.Fatalf("historical ledger changed: %v %v", versions, err)
	}
}
