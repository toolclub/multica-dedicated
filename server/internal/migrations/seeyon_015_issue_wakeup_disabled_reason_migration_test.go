// seeyon_015 only adds the nullable disabled_reason marker. The migration must
// be repeatable, must not touch any other column or index, and its down must
// remove exactly that column (WK-1, AC5). by AI.Coding
package migrations

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const seeyonWakeupDisabledReasonMigration = "seeyon_015_issue_wakeup_disabled_reason"

func TestSeeyonIssueWakeupDisabledReasonMigration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	schema := "seeyon_issue_wakeup_disabled_reason_migration_test"

	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		t.Fatalf("parse DATABASE_URL: %v", err)
	}
	// Unqualified table names in the migration resolve inside the sandbox.
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	cleanup := func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	}
	cleanup()
	t.Cleanup(func() {
		cleanup()
		pool.Close()
	})
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated migration schema: %v", err)
	}
	// The smallest table the migration touches. The row proves the ALTER does
	// not rewrite or lose data.
	if _, err := pool.Exec(ctx, `
		CREATE TABLE issue_wakeup (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id uuid NOT NULL,
			enabled boolean NOT NULL DEFAULT true,
			disabled_at timestamptz,
			last_error text,
			updated_at timestamptz NOT NULL DEFAULT now()
		);
		INSERT INTO issue_wakeup (workspace_id) VALUES (gen_random_uuid());
	`); err != nil {
		t.Fatalf("create sandbox issue_wakeup: %v", err)
	}
	columnsBefore := wakeupColumns(t, ctx, pool, schema)
	indexesBefore := wakeupIndexCount(t, ctx, pool, schema)

	// Repeating up must be a no-op, not an error, and must keep the column.
	applyMigrationFile(t, ctx, pool, seeyonWakeupDisabledReasonMigration+".up.sql")
	applyMigrationFile(t, ctx, pool, seeyonWakeupDisabledReasonMigration+".up.sql")

	column, ok := wakeupColumn(t, ctx, pool, schema, "disabled_reason")
	if !ok {
		t.Fatal("up did not add issue_wakeup.disabled_reason")
	}
	if column.dataType != "text" || column.nullable != "YES" || column.defaultValue.Valid {
		t.Fatalf("disabled_reason = %+v, want nullable text without a default", column)
	}
	if got := wakeupColumns(t, ctx, pool, schema); !equalColumns(got, append(columnsBefore, "disabled_reason")) {
		t.Fatalf("columns after up = %v, want %v plus disabled_reason", got, columnsBefore)
	}
	if got := wakeupIndexCount(t, ctx, pool, schema); got != indexesBefore {
		t.Fatalf("index count after up = %d, want unchanged %d", got, indexesBefore)
	}
	var rows int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM issue_wakeup").Scan(&rows); err != nil {
		t.Fatalf("count rows after up: %v", err)
	}
	if rows != 1 {
		t.Fatalf("rows after up = %d, want the pre-existing row preserved", rows)
	}

	// Repeating down must also be a no-op; the column and only the column goes.
	applyMigrationFile(t, ctx, pool, seeyonWakeupDisabledReasonMigration+".down.sql")
	applyMigrationFile(t, ctx, pool, seeyonWakeupDisabledReasonMigration+".down.sql")
	if _, ok := wakeupColumn(t, ctx, pool, schema, "disabled_reason"); ok {
		t.Fatal("down left issue_wakeup.disabled_reason behind")
	}
	if got := wakeupColumns(t, ctx, pool, schema); !equalColumns(got, columnsBefore) {
		t.Fatalf("columns after down = %v, want %v", got, columnsBefore)
	}
	if got := wakeupIndexCount(t, ctx, pool, schema); got != indexesBefore {
		t.Fatalf("index count after down = %d, want %d", got, indexesBefore)
	}

	// Down then up again keeps a rollback/redeploy cycle working.
	applyMigrationFile(t, ctx, pool, seeyonWakeupDisabledReasonMigration+".up.sql")
	if _, ok := wakeupColumn(t, ctx, pool, schema, "disabled_reason"); !ok {
		t.Fatal("re-applying up after down did not restore the column")
	}
}

type wakeupColumnInfo struct {
	dataType     string
	nullable     string
	defaultValue pgtype.Text
}

func wakeupColumn(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema, name string) (wakeupColumnInfo, bool) {
	t.Helper()
	var info wakeupColumnInfo
	err := pool.QueryRow(ctx, `
		SELECT data_type, is_nullable, column_default
		FROM information_schema.columns
		WHERE table_schema=$1 AND table_name='issue_wakeup' AND column_name=$2
	`, schema, name).Scan(&info.dataType, &info.nullable, &info.defaultValue)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return wakeupColumnInfo{}, false
		}
		t.Fatalf("read issue_wakeup.%s column: %v", name, err)
	}
	return info, true
}

func wakeupColumns(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema string) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT column_name FROM information_schema.columns
		WHERE table_schema=$1 AND table_name='issue_wakeup'
		ORDER BY ordinal_position
	`, schema)
	if err != nil {
		t.Fatalf("list issue_wakeup columns: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan column name: %v", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list issue_wakeup columns: %v", err)
	}
	return out
}

func wakeupIndexCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_indexes WHERE schemaname=$1 AND tablename='issue_wakeup'
	`, schema).Scan(&count); err != nil {
		t.Fatalf("count issue_wakeup indexes: %v", err)
	}
	return count
}

func equalColumns(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
