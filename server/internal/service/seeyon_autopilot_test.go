package service

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonAutopilotRevocationBeforeBusinessEffects(t *testing.T) {
	for _, mode := range []string{"create_issue", "run_only"} {
		t.Run(mode, func(t *testing.T) {
			fx, owner := newPrincipalFixture(t)
			agent := fx.privateAgentOwnedBy(t, owner, "ldap")
			apID, triggerID := fx.autopilotWithTrigger(t, agent, owner, owner)
			fx.Exec(t, "UPDATE autopilot SET execution_mode=$1 WHERE id=$2", mode, apID)
			ap, err := fx.q.GetAutopilot(context.Background(), util.MustParseUUID(apID))
			if err != nil {
				t.Fatal(err)
			}
			runID := fx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": apID, "trigger_id": triggerID, "source": "webhook", "status": "running"})
			run, err := fx.q.GetAutopilotRun(context.Background(), util.MustParseUUID(runID))
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			fx.svc.TaskSvc.AuthorizeExecution = func(_ context.Context, task db.AgentTaskQueue) error {
				calls++
				if task.OriginatorUserID != util.MustParseUUID(owner) || task.CreatedAt != run.CreatedAt {
					t.Fatal("wrong employee/generation")
				}
				return errors.New("employee revoked")
			}
			got, _, err := fx.svc.dispatchAutopilotRun(context.Background(), ap, util.MustParseUUID(triggerID), "webhook", &run, pgtype.UUID{})
			if err != nil || got == nil || got.Status != "skipped" || calls != 1 {
				t.Fatalf("run=%+v err=%v calls=%d", got, err, calls)
			}
			var issues, tasks int
			if err := fx.Pool.QueryRow(context.Background(), "SELECT count(*) FROM issue WHERE workspace_id=$1", fx.WorkspaceID).Scan(&issues); err != nil {
				t.Fatal(err)
			}
			if err := fx.Pool.QueryRow(context.Background(), "SELECT count(*) FROM agent_task_queue WHERE agent_id=$1", agent).Scan(&tasks); err != nil {
				t.Fatal(err)
			}
			if issues != 0 || tasks != 0 {
				t.Fatalf("revoked employee created %d issues, %d tasks", issues, tasks)
			}
		})
	}
}
