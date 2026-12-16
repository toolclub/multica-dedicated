package agentapps

import (
	"context"
	"net/http"
	"time"
)

// PollSnapshot returns promptly; native startup and fallback never occupy the HTTP request.
func (s *Service) PollSnapshot(ctx context.Context, r *http.Request, id string) (Operation, error) {
	s.mu.Lock()
	state := s.operations[id]
	s.mu.Unlock()
	if state == nil {
		return Operation{}, problem(404, "operation_not_found")
	}
	a, err := s.Host.Agent(ctx, r, state.op.AgentID, true)
	if err != nil {
		return Operation{}, err
	}
	if a.UserID != state.op.ActorID {
		return Operation{}, problem(404, "operation_not_found")
	}
	s.mu.Lock()
	snapshot := state.public
	s.mu.Unlock()
	if terminal(snapshot.Status) {
		return snapshot, nil
	}
	if time.Now().After(snapshot.ExpiresAt) {
		snapshot.Status = "expired"
		snapshot.ErrorCode = "authorization_expired"
		snapshot.AuthorizationURL = ""
	}
	background, cancel := context.WithDeadline(context.WithoutCancel(ctx), state.op.ExpiresAt)
	request := r.Clone(background)
	go func() { defer cancel(); _, _ = s.Poll(background, request, id, "") }()
	return snapshot, nil
}
