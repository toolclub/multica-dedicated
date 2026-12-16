package agentapps

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestStartReclaimsOldestTerminalOperationAtCapacity(t *testing.T) {
	for _, status := range []string{"connected", "failed", "cancelled", "expired"} {
		t.Run(status, func(t *testing.T) {
			s, h, repo := setupService()
			connected := connectService(t, s, h)
			old := s.operations[connected.ID]
			old.op.Status = status
			s.finish(old)
			old.op.ExpiresAt = time.Now().Add(time.Minute)
			newer := Operation{ID: "newer-terminal", Status: "failed", ExpiresAt: time.Now().Add(3 * time.Minute)}
			s.operations[newer.ID] = &operationState{op: newer, public: publicOperation(newer)}
			for i := 0; i < 254; i++ {
				id := fmt.Sprintf("other-%d", i)
				op := Operation{ID: id, AgentID: id, AppID: "figma", Status: "awaiting_authorization", ExpiresAt: time.Now().Add(4 * time.Minute)}
				s.operations[id] = &operationState{op: op, public: publicOperation(op), pending: true}
			}
			started, err := s.Start(context.Background(), h.a, "figma", "")
			if err != nil || started.ID == "" {
				t.Fatalf("terminal record blocked new authorization: %v", err)
			}
			if len(s.operations) != 256 || s.operations[connected.ID] != nil {
				t.Fatal("capacity must be bounded and the old terminal record evicted")
			}
			if s.operations[newer.ID] == nil {
				t.Fatal("evicted the newer terminal result before the oldest")
			}
			for i := 0; i < 254; i++ {
				if s.operations[fmt.Sprintf("other-%d", i)] == nil {
					t.Fatal("evicted a pending authorization")
				}
			}
			if len(repo.rows) != 1 || repo.rows[0].Accounts[0].GrantID != connected.ID || h.disconnected.Load() != 0 {
				t.Fatal("evicting operation history must not revoke a durable account")
			}
		})
	}
}

func TestStartPreservesPendingOperationsAtCapacity(t *testing.T) {
	s, h, _ := setupService()
	first, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 255; i++ {
		id := fmt.Sprintf("other-%d", i)
		op := Operation{ID: id, AgentID: id, AppID: "figma", ExpiresAt: time.Now().Add(time.Minute)}
		s.operations[id] = &operationState{op: op, pending: true}
	}
	recovered, err := s.Start(context.Background(), h.a, "figma", "")
	if err != nil || recovered.ID != first.ID {
		t.Fatalf("capacity prevented recovery of an existing authorization: %v", err)
	}
	a := h.a
	a.AgentID = "new-agent"
	if _, err := s.Start(context.Background(), a, "figma", ""); err == nil || err.Error() != "too_many_operations" {
		t.Fatalf("pending capacity limit not enforced: %v", err)
	}
	if len(s.operations) != 256 {
		t.Fatal("pending authorizations were lost")
	}
}
