// Command migration-preflight checks only the database explicitly named by
// DATABASE_URL. It never applies migrations or changes ledger rows.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/agents/migrationpolicy"
)

func main() {
	ledger := flag.String("ledger", "schema_migrations", "migration ledger table, optionally schema-qualified")
	flag.Parse()
	parts := strings.Split(*ledger, ".")
	if len(parts) > 2 || strings.TrimSpace(*ledger) == "" || os.Getenv("DATABASE_URL") == "" {
		fmt.Fprintln(os.Stderr, "Set DATABASE_URL for the one intended database and pass a valid --ledger table.")
		os.Exit(2)
	}
	for _, part := range parts {
		if part == "" || strings.ContainsRune(part, 0) {
			fmt.Fprintln(os.Stderr, "Invalid ledger identifier.")
			os.Exit(2)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Could not connect to the explicitly configured database.")
		os.Exit(2)
	}
	defer conn.Close(ctx)
	report, err := migrationpolicy.Inspect(ctx, conn, pgx.Identifier(parts).Sanitize())
	if err != nil {
		fmt.Fprintln(os.Stderr, "Migration preflight query failed; no changes made.")
		os.Exit(2)
	}
	_ = json.NewEncoder(os.Stdout).Encode(report)
	if report.Status == "legacy_plaza_upgrade_required" {
		os.Exit(1)
	}
}
