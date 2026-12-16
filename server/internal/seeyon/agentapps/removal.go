package agentapps

import "context"

// Forget removes the server grant without asserting that remote credentials were revoked.
// It requires the same owner/admin editing permission as ordinary uninstall.
func (s *Service) Forget(ctx context.Context, a AgentContext, app, accountID string) error {
	if err := s.writable(a); err != nil {
		return err
	}
	unlock := s.lockBinding(a, app)
	defer unlock()
	b, err := s.binding(ctx, a, app)
	if err != nil {
		return err
	}
	if b.Revision == 0 {
		return problem(404, "app_not_connected")
	}
	remaining := []Account{}
	found := false
	for _, account := range b.Accounts {
		if accountID == "" || account.ID == accountID {
			found = true
			continue
		}
		remaining = append(remaining, account)
	}
	if !found {
		return problem(404, "account_not_found")
	}
	s.mu.Lock()
	for _, state := range s.operations {
		if state.op.AgentID == a.AgentID && state.op.AppID == app && (accountID == "" || state.op.AccountID == accountID) {
			state.cancelled = true
			state.pending = false
			cancelOperation(&state.public)
		}
	}
	s.mu.Unlock()
	if len(remaining) == 0 {
		return s.Store.Delete(ctx, b)
	}
	b.Accounts = remaining
	if b.SelectedAccountID == accountID {
		b.SelectedAccountID = ""
		b.Enabled = false
	}
	return s.Store.Save(ctx, b, b.Revision)
}
