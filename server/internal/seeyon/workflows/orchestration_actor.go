package workflows

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

type operationActorKey struct{}

type operationActor struct {
	kind string
	id   pgtype.UUID
	task pgtype.UUID
}

// WithOperationActor is set only after the HTTP caller's task access is checked.
// The execution originator still supplies authorization, not audit attribution.
func WithOperationActor(ctx context.Context, kind string, id, task pgtype.UUID) context.Context {
	return context.WithValue(ctx, operationActorKey{}, operationActor{kind, id, task})
}

func stampOperationActor(ctx context.Context, op WorkflowOperation) WorkflowOperation {
	op.ActorType, op.ActorID = "member", op.OriginatorID
	if actor, ok := ctx.Value(operationActorKey{}).(operationActor); ok && actor.id.Valid {
		op.ActorType, op.ActorID, op.SourceTaskID = actor.kind, actor.id, actor.task
	}
	return op
}

func operationAudit(ctx context.Context, user pgtype.UUID, fields map[string]any) map[string]any {
	actor := stampOperationActor(ctx, WorkflowOperation{OriginatorID: user})
	fields["actor_type"], fields["actor_id"] = actor.ActorType, str(actor.ActorID)
	fields["originator_id"] = str(user)
	if actor.SourceTaskID.Valid {
		fields["source_task_id"] = str(actor.SourceTaskID)
	}
	return fields
}
