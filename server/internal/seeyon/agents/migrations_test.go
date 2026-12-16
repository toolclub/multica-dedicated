package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/seeyon/agents/migrationpolicy"
)

// Run the extension's actual migration files in a fresh isolated schema. The
// managed development database may already have applied earlier draft DDL, so
// testing only that database's public tables cannot prove fresh-install safety.
func TestFreshPlazaMigrationsBuildUniqueIndexesConcurrently(t *testing.T) {
	s, _ := plazaStoreFixture(t)
	ctx := context.Background()
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	schema := "plaza_migration_" + strings.ReplaceAll(NewID(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = conn.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, "RESET search_path")
		_, _ = conn.Exec(ctx, "DROP SCHEMA "+quoted+" CASCADE")
	}()
	if _, err = conn.Exec(ctx, "SET search_path TO "+quoted+",public,pg_catalog"); err != nil {
		t.Fatal(err)
	}
	_, source, _, _ := runtime.Caller(0)
	directory := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../migrations"))
	for _, migration := range migrationpolicy.Catalog {
		raw, err := os.ReadFile(filepath.Join(directory, migration.Version+".up.sql"))
		if err != nil {
			t.Fatal(err)
		}
		sql := string(raw)
		if strings.Contains(sql, "CREATE TABLE") {
			if strings.Contains(sql, "PRIMARY KEY") || strings.Contains(sql, "CREATE INDEX") || strings.Contains(sql, "CREATE UNIQUE INDEX") {
				t.Fatalf("table migration %s must not create inline or bundled indexes", migration.Version)
			}
		} else {
			if !strings.Contains(sql, "INDEX CONCURRENTLY") || strings.Count(sql, ";") != 1 {
				t.Fatalf("migration %s must contain one concurrent index operation", migration.Version)
			}
		}
		if _, err = conn.Exec(ctx, sql); err != nil {
			t.Fatalf("fresh migration %s: %v", migration.Version, err)
		}
	}
	for _, expected := range []struct {
		name, table string
		columns     []string
	}{
		{"seeyon_agent_listing_id_unique", "seeyon_agent_listing", []string{"id"}},
		{"seeyon_agent_release_id_unique", "seeyon_agent_release", []string{"id"}},
		{"seeyon_agent_operation_id_unique", "seeyon_agent_operation", []string{"id"}},
		{"seeyon_agent_installation_agent_id_unique", "seeyon_agent_installation", []string{"agent_id"}},
		{"seeyon_bootstrap_id_unique", "seeyon_agent_bootstrap_version", []string{"id"}},
		{"seeyon_bootstrap_workspace_version_unique", "seeyon_agent_bootstrap_version", []string{"workspace_id", "version"}},
		{"seeyon_bootstrap_default_workspace_unique", "seeyon_agent_bootstrap_default", []string{"workspace_id"}},
		{"seeyon_bootstrap_event_id_unique", "seeyon_agent_bootstrap_event", []string{"id"}},
		{"seeyon_bootstrap_legacy_operation_unique", "seeyon_agent_bootstrap_legacy_pin", []string{"operation_id"}},
	} {
		var unique, valid bool
		var table string
		var columns []string
		err = conn.QueryRow(ctx, `SELECT i.indisunique,i.indisvalid,t.relname,
ARRAY(SELECT a.attname::text FROM unnest(i.indkey) WITH ORDINALITY k(attnum,ord) JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.attnum ORDER BY k.ord)
FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname=$2`, schema, expected.name).Scan(&unique, &valid, &table, &columns)
		if err != nil || !unique || !valid || table != expected.table || !slices.Equal(columns, expected.columns) {
			t.Fatalf("unique index %s invalid: unique=%t valid=%t table=%s columns=%v error=%v", expected.name, unique, valid, table, columns, err)
		}
	}
	workspace := NewID()
	for i := 0; i < 3; i++ {
		ws := workspace
		if i == 1 {
			ws = NewID()
		}
		_, err = conn.Exec(ctx, `INSERT INTO seeyon_agent_listing(id,owner_id,source_workspace_id,source_agent_id,author,name,name_key,description,product_line) VALUES($1,$2,$3,$4,'fixture','Same Agent','same agent','fixture','v8')`, NewID(), NewID(), ws, NewID())
		if i < 2 && err != nil {
			t.Fatalf("same name across workspaces refused: %v", err)
		}
		if i == 2 {
			var conflict *pgconn.PgError
			if !errors.As(err, &conflict) || conflict.ConstraintName != "seeyon_agent_listing_workspace_name_unique" {
				t.Fatalf("same workspace name uniqueness missing %v", err)
			}
		}
	}
	id := NewID()
	// Distinct request keys ensure the conflict can only be the operation ID.
	for i := 0; i < 2; i++ {
		_, err = conn.Exec(ctx, `INSERT INTO seeyon_agent_operation(id,owner_id,workspace_id,request_key,kind,state,data) VALUES($1,$2,$3,$4,'install','pending','{}')`, id, NewID(), NewID(), NewID())
		if i == 0 && err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			var conflict *pgconn.PgError
			if !errors.As(err, &conflict) || conflict.Code != "23505" || conflict.ConstraintName != "seeyon_agent_operation_id_unique" {
				t.Fatalf("duplicate identity accepted or wrong uniqueness %v", err)
			}
		}
	}
}

func TestPlazaMigrationPreflightRejectsLegacyLedgerWithoutChangingIt(t *testing.T) {
	s, _ := plazaStoreFixture(t)
	ctx := context.Background()
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	ledger := pgx.Identifier{"plaza_ledger_" + strings.ReplaceAll(NewID(), "-", "")}.Sanitize()
	if err = migrationpolicy.Check(ctx, conn, ledger); err != nil {
		t.Fatalf("new ledger refused: %v", err)
	}
	if _, err = conn.Exec(ctx, "CREATE TEMP TABLE "+ledger+"(version text)"); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(ctx, "DROP TABLE "+ledger)
	if _, err = conn.Exec(ctx, "INSERT INTO "+ledger+" VALUES($1)", "512_upstream_community_migration"); err != nil {
		t.Fatal(err)
	}
	if err = migrationpolicy.Check(ctx, conn, ledger); err != nil {
		t.Fatalf("upstream numeric ledger was mistaken for Plaza: %v", err)
	}
	if _, err = conn.Exec(ctx, "INSERT INTO "+ledger+" VALUES($1)", migrationpolicy.Catalog[0].LegacyVersion); err != nil {
		t.Fatal(err)
	}
	if err = migrationpolicy.Check(ctx, conn, ledger); err == nil || !strings.Contains(err.Error(), "legacy_plaza_upgrade_required") {
		t.Fatalf("legacy ledger was silently accepted: %v", err)
	}
	var count int
	if err = conn.QueryRow(ctx, "SELECT count(*) FROM "+ledger).Scan(&count); err != nil || count != 2 {
		t.Fatalf("preflight changed historical ledger: count=%d error=%v", count, err)
	}
}

func TestPlazaHistoricalMigrationArchiveRemainsByteIdentical(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	module := filepath.Dir(source)
	directory := filepath.Clean(filepath.Join(module, "../../../migrations"))
	for _, migration := range migrationpolicy.Catalog {
		for _, direction := range []string{"up", "down"} {
			suffix := "." + direction + ".sql"
			legacy, err := os.ReadFile(filepath.Join(module, "migrationpolicy/legacy", migration.LegacyVersion+suffix))
			if err != nil {
				t.Fatal(err)
			}
			current, err := os.ReadFile(filepath.Join(directory, migration.Version+suffix))
			if err != nil || string(current) != string(legacy) {
				t.Fatalf("namespaced migration changed historical SQL: %s %v", migration.Version, err)
			}
			if _, err = os.Stat(filepath.Join(directory, migration.LegacyVersion+suffix)); !os.IsNotExist(err) {
				t.Fatalf("legacy migration remains in automatic discovery: %s", migration.LegacyVersion)
			}
		}
	}
}
