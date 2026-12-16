package migrations

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Origin extensions must never remove a value introduced earlier in the fork.
// This also runs without Postgres, so a future upstream merge cannot silently
// replace the Octo/upstream union with either branch's incomplete list.
func TestIssueOriginMigrationsPreservePriorValues(t *testing.T) {
	seen := map[string]bool{}
	check := regexp.MustCompile(`CHECK \(origin_type IN \(([^)]+)\)\)`)
	value := regexp.MustCompile(`'([^']+)'`)
	for _, path := range migrationFilesForLint(t, "*.up.sql") {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range check.FindAllStringSubmatch(string(body), -1) {
			current := map[string]bool{}
			for _, v := range value.FindAllStringSubmatch(match[1], -1) {
				current[v[1]] = true
			}
			for v := range seen {
				if !current[v] {
					t.Errorf("%s removes previously supported origin %q", path, v)
				}
			}
			for v := range current {
				seen[v] = true
			}
		}
	}
	if len(seen) < 9 {
		t.Fatalf("checked only %d origin values, want at least 9", len(seen))
	}
}

func TestIssueOriginUnionRepair(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// A connection-local temp table ensures the migration cannot touch real issues.
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE issue (
		origin_type TEXT CONSTRAINT issue_origin_type_check CHECK
		(origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'octo_chat'))
	)`); err != nil {
		t.Fatal(err)
	}
	assertInsertCheckViolation(t, ctx, conn, `INSERT INTO issue VALUES ('agent_create')`)
	t.Log("reproduced SQLSTATE 23514 for agent_create under the deployed migration 446 constraint")
	if _, err := conn.Exec(ctx, `INSERT INTO issue VALUES ('octo_chat'), (NULL)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		applyMigrationFile(t, ctx, conn, "458_issue_origin_union_repair.up.sql")
		applyMigrationFile(t, ctx, conn, "459_issue_origin_union_validate.up.sql")
	}
	for _, origin := range []string{"autopilot", "quick_create", "lark_chat", "slack_chat", "agent_create", "dingtalk_chat", "wecom_chat", "telegram_chat", "octo_chat"} {
		if _, err := conn.Exec(ctx, `INSERT INTO issue VALUES ($1)`, origin); err != nil {
			t.Fatalf("insert %s after repair: %v", origin, err)
		}
	}
	assertInsertCheckViolation(t, ctx, conn, `INSERT INTO issue VALUES ('unknown_origin')`)
	var validated bool
	if err := conn.QueryRow(ctx, `SELECT convalidated FROM pg_constraint
		WHERE conrelid = 'pg_temp.issue'::regclass AND conname = 'issue_origin_type_check'`).Scan(&validated); err != nil || !validated {
		t.Fatalf("constraint validated = %v, error = %v", validated, err)
	}
	// Replay historical extensions with existing Octo and agent-created rows.
	for _, name := range []string{
		"153_issue_origin_type_union.up.sql",
		"259_issue_origin_dingtalk_chat.up.sql",
		"263_issue_origin_wecom_chat.up.sql",
		"366_issue_origin_telegram_chat.up.sql",
		"446_octo_integration.up.sql",
	} {
		if _, err := conn.Exec(ctx, `DELETE FROM issue WHERE origin_type NOT IN ('octo_chat', 'agent_create')`); err != nil {
			t.Fatal(err)
		}
		sql := readMigrationFile(t, name)
		// These migrations also create unrelated connector tables; exercise their
		// actual issue constraint statements without fabricating those dependencies.
		start := strings.Index(sql, "ALTER TABLE issue DROP CONSTRAINT")
		if start < 0 {
			t.Fatalf("missing issue constraint in %s", name)
		}
		if _, err := conn.Exec(ctx, sql[start:]); err != nil {
			t.Fatalf("upgrade existing issue rows with %s: %v", name, err)
		}
	}
	applyMigrationFile(t, ctx, conn, "458_issue_origin_union_repair.up.sql")
	applyMigrationFile(t, ctx, conn, "459_issue_origin_union_validate.up.sql")
	applyMigrationFile(t, ctx, conn, "459_issue_origin_union_validate.down.sql")
	applyMigrationFile(t, ctx, conn, "458_issue_origin_union_repair.down.sql")
	if _, err := conn.Exec(ctx, `INSERT INTO issue VALUES ('agent_create'), ('octo_chat')`); err != nil {
		t.Fatalf("rollback lost supported origins: %v", err)
	}
}
