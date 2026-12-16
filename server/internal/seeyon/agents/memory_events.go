package agents

import (
	"context"
	"net/http"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type memoryEvent struct {
	ID               string    `json:"id"`
	MemoryID         string    `json:"memory_id"`
	Title            string    `json:"title"`
	Action           string    `json:"action"`
	ActorID          string    `json:"actor_id"`
	CreatedAt        time.Time `json:"created_at"`
	PreviousChecksum string    `json:"previous_checksum"`
	Checksum         string    `json:"checksum"`
}

func recordMemoryEvent(ctx context.Context, q *db.Queries, a Actor, scope memoryScope, m Memory, previous, action string) error {
	return q.SeeyonMemoryWriteEvent(ctx, db.SeeyonMemoryWriteEventParams{ID: NewID(), WorkspaceID: a.WorkspaceID, Scope: scope.Kind, ScopeID: scope.ID, MemoryID: m.ID, ActorID: a.UserID, Action: action, Title: m.Title, EntryStatus: m.Status, PreviousChecksum: previous, Checksum: m.Checksum})
}
func (s *Service) memoryEvents(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	q := db.New(store.Pool)
	scope, err := managedMemoryScope(r.Context(), q, a, r.URL.Query().Get("listing_id"), r.URL.Query().Get("agent_id"), false)
	if err != nil {
		failHTTP(w, err)
		return
	}
	hidden, err := hiddenActorProjects(r.Context(), q, a)
	if err != nil {
		failHTTP(w, err)
		return
	}
	rows, err := q.SeeyonMemoryListEvents(r.Context(), db.SeeyonMemoryListEventsParams{HiddenProjectIds: hidden.Param(), WorkspaceID: a.WorkspaceID, Scope: scope.Kind, ScopeID: scope.ID, ViewerID: scope.Owner, Owner: scope.editableBy(a)})
	if err != nil {
		failHTTP(w, err)
		return
	}
	events := make([]memoryEvent, 0, len(rows))
	for _, row := range rows {
		events = append(events, memoryEvent{ID: row.EID, MemoryID: row.EMemoryID, Title: row.Title, Action: row.Action, ActorID: row.EActorID, CreatedAt: row.CreatedAt.Time, PreviousChecksum: row.PreviousChecksum, Checksum: row.Checksum})
	}
	respond(w, 200, map[string]any{"items": events})
}
