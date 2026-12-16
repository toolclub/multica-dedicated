package agentapps

import (
	"context"
	"errors"
	"strings"
	"testing"

	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
)

func TestTaskApplicationsIsolateUnavailableBinding(t *testing.T) {
	for _, reason := range []string{"owner", "runtime", "authorization", "skills", "unsupported", "shared", "skill_conflict"} {
		t.Run(reason, func(t *testing.T) {
			s, h, repo := setupService()
			connectService(t, s, h)
			good := repo.rows[0]
			good.AppID = "plain-tools"
			good.Accounts = append([]Account(nil), good.Accounts...)
			s.Registry = appcatalog.NewRegistry(appcatalog.Figma(), appcatalog.Definition{ID: good.AppID})
			repo.rows = append(repo.rows, good)
			env := TaskEnvironment{TaskWorkspace: "ws", SourceWorkspace: "ws", AgentID: h.a.AgentID, RuntimeID: h.a.RuntimeID, DaemonID: h.a.DaemonID, Provider: h.a.Provider, OwnerID: h.a.OwnerID, Local: true, RuntimeMatches: true, SupportsApplication: func(string) bool { return true }, HasConnectorCapability: func(string) bool { return true }}
			switch reason {
			case "owner":
				repo.rows[0].Accounts[0].OwnerID = "former-owner"
			case "runtime":
				repo.rows[0].Accounts[0].DaemonID = "old-machine"
			case "authorization":
				repo.rows[0].Accounts[0].Status = "needs_authorization"
			case "skills":
				s.SkillsLoader = func(_ context.Context, id string) ([]Skill, error) {
					if id == "figma" {
						return nil, errors.New("unavailable")
					}
					return nil, nil
				}
			case "unsupported":
				env.SupportsApplication = func(id string) bool { return id != "figma" }
			case "shared":
				env.TaskWorkspace = "receiver"
			case "skill_conflict":
				env.ExistingSkillNames = []string{"figma-use"}
				s.Skills = map[string][]Skill{"figma": {{Name: "figma-use"}}}
			}
			plan, err := s.PrepareTaskApplications(context.Background(), env)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if reason == "shared" {
				want = 0
			}
			if len(plan.Bindings) != want || len(plan.Warnings) == 0 || !strings.Contains(plan.Instructions, "have NOT been granted") {
				t.Fatalf("bad degraded plan: %+v", plan)
			}
			if len(plan.Bindings) > 0 && plan.Bindings[0].PluginID != "plain-tools" {
				t.Fatal("unavailable app retained")
			}
			if len(plan.Skills) != 0 {
				t.Fatal("unavailable application's skills leaked into task")
			}
		})
	}
}

func TestTaskValidationAllowsOmissionButRejectsExpandedGrant(t *testing.T) {
	s, h, _ := setupService()
	connectService(t, s, h)
	bindings, err := s.ResolveTaskBindings(context.Background(), "ws", h.a.AgentID, h.a.RuntimeID, h.a.DaemonID, h.a.Provider, h.a.OwnerID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ValidateTaskBindings(context.Background(), "ws", h.a.AgentID, h.a.RuntimeID, h.a.DaemonID, h.a.Provider, nil, h.a.OwnerID); err != nil {
		t.Fatal("omission must grant nothing", err)
	}
	bindings[0].EnabledTools = append(bindings[0].EnabledTools, "unapproved-write")
	if err = s.ValidateTaskBindings(context.Background(), "ws", h.a.AgentID, h.a.RuntimeID, h.a.DaemonID, h.a.Provider, bindings, h.a.OwnerID); err == nil {
		t.Fatal("expanded tool grant accepted")
	}
}
