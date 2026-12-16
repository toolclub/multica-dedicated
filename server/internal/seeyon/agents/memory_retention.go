package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/scheduler"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	memoryRetentionBatchSize = 100
	memoryRetentionRounds    = 10
	memoryRetentionBudget    = 45 * time.Second
)

var errMemoryRetentionBacklog = errors.New("memory retention batch budget exhausted")

// MemoryRetentionJob runs outside task claiming. Each statement changes at
// most 100 records; task bodies survive until 15 minutes after termination,
// while lightweight delivery evidence remains for 30 days. Archived Agents'
// durable private knowledge survives unarchive; deleted owners are cleaned.
func MemoryRetentionJob(pool *pgxpool.Pool) scheduler.JobSpec {
	return scheduler.JobSpec{
		Name:              "seeyon_agent_memory_retention",
		Cadence:           5 * time.Minute,
		CatchUpMode:       scheduler.CatchUpLatestOnly,
		CatchUpWindow:     time.Hour,
		RunTimeout:        time.Minute,
		StaleTimeout:      2 * time.Minute,
		HeartbeatInterval: 15 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       3,
		// Continue a full drain within the same five-minute plan.
		RetryBackoff: []time.Duration{time.Minute},
		Scopes:       scheduler.StaticScopes(scheduler.ScopeGlobal),
		Handler: func(ctx context.Context, in scheduler.HandlerInput) (scheduler.HandlerResult, error) {
			changed, err := (&Store{Pool: pool}).PruneMemory(ctx, in.PlanTime)
			return scheduler.HandlerResult{RowsAffected: changed, Result: map[string]any{"body_retention": "15m after termination", "metadata_retention": "30d"}}, err
		},
	}
}

func (s *Store) PruneMemory(ctx context.Context, now time.Time) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, memoryRetentionBudget)
	defer cancel()
	q := db.New(s.Pool)
	// seeyon: file request and result bodies are retained for bounded recovery.
	if err := q.SeeyonWorkspaceFileCleanup(ctx); err != nil {
		return 0, err
	}
	bodyCutoff := pgtype.Timestamptz{Time: now.Add(-15 * time.Minute), Valid: true}
	metadataCutoff := pgtype.Timestamptz{Time: now.Add(-30 * 24 * time.Hour), Valid: true}
	stages := []struct {
		name string
		run  func() (int64, error)
	}{
		{"compact memory deliveries", func() (int64, error) { return q.SeeyonMemoryCompactDeliveries(ctx, bodyCutoff) }},
		{"prune memory delivery metadata", func() (int64, error) { return q.SeeyonMemoryPruneDeliveryMetadata(ctx, metadataCutoff) }},
		{"prune extraction jobs", func() (int64, error) { return q.SeeyonPruneExtractions(ctx) }},
		{"recover expired upload leases", func() (int64, error) { return q.SeeyonRecoverUploadLeases(ctx) }},
		{"fail uploads with a changed runtime", func() (int64, error) { return q.SeeyonFailUnroutableUploads(ctx) }},
		{"prune upload history", func() (int64, error) { return q.SeeyonPruneUploads(ctx) }},
		{"prune upload source manifests", func() (int64, error) { return q.SeeyonPruneUploadSources(ctx) }},
		{"prune upload request aliases", func() (int64, error) { return q.SeeyonPruneUploadAliases(ctx) }},
		{"prune orphan workspace links", func() (int64, error) { return q.SeeyonPruneOrphanWorkspaceLinks(ctx) }},
		{"prune unused automatic experiences", func() (int64, error) {
			return q.SeeyonPruneColdExperiences(ctx, pgtype.Timestamptz{Time: now.Add(-90 * 24 * time.Hour), Valid: true})
		}},
		{"prune orphan memory", func() (int64, error) { return q.SeeyonMemoryPruneOrphanEntries(ctx) }},
		{"prune memory events", func() (int64, error) { return q.SeeyonMemoryPruneEvents(ctx, metadataCutoff) }},
	}
	// Give every stage one batch per round. Each statement commits independently,
	// so a backlog in one stage cannot delay the first batch of the others.
	var total int64
	for round := 0; round < memoryRetentionRounds && len(stages) > 0; round++ {
		next := stages[:0]
		for _, stage := range stages {
			n, err := stage.run()
			total += n
			if err != nil {
				return total, fmt.Errorf("%s: %w", stage.name, err)
			}
			if n == memoryRetentionBatchSize {
				next = append(next, stage)
			}
		}
		stages = next
	}
	if len(stages) > 0 {
		return total, errMemoryRetentionBacklog
	}
	return total, nil
}
