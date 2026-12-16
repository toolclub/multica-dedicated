package agentapps

import (
	"context"
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// PlanTaskBindings isolates application availability from the task's execution authorization.
func (s *Service) PlanTaskBindings(ctx context.Context, workspace, agent, runtime, daemon, provider string, owner ...string) ([]TaskBinding, []protocol.AgentAppWarning, error) {
	rows, err := s.Store.List(ctx, workspace, agent)
	if err != nil {
		return nil, nil, err
	}
	out := []TaskBinding{}
	warnings := []protocol.AgentAppWarning{}
	for _, b := range rows {
		if !b.Enabled {
			continue
		}
		binding, err := s.resolveTaskBinding(b, agent, runtime, daemon, provider, owner...)
		if err != nil {
			_, code := errorStatus(err)
			warnings = append(warnings, protocol.AgentAppWarning{PluginID: b.AppID, Code: code})
			continue
		}
		out = append(out, binding)
	}
	return out, warnings, nil
}

func ApplicationWarningsText(warnings []protocol.AgentAppWarning) string {
	if len(warnings) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nApplication availability for this task:\n")
	for _, w := range warnings {
		fmt.Fprintf(&b, "- %s: unavailable (%s).\n", w.PluginID, w.Code)
	}
	b.WriteString("These applications have NOT been granted to this task. Continue unrelated work. If the requested work requires one of them, explain the limitation and ask the user to repair its connection in Agent > Apps. Never claim an unavailable tool ran or seek credentials elsewhere.\n")
	return b.String()
}

// TaskEnvironment is supplied by the authenticated host adapter. It contains no credentials.
type TaskEnvironment struct {
	TaskWorkspace, SourceWorkspace, AgentID, RuntimeID, DaemonID, Provider, OwnerID string
	Local, RuntimeMatches, CustomProfile                                            bool
	SupportsApplication                                                             func(string) bool
	HasConnectorCapability                                                          func(string) bool
	ExistingSkillNames                                                              []string
}
type TaskApplicationSkill struct {
	AppID string
	Skill Skill
}
type TaskApplications struct {
	Bindings        []protocol.AgentAppTaskBinding
	Skills          []TaskApplicationSkill
	Instructions    string
	AppInstructions map[string]string
	Warnings        []protocol.AgentAppWarning
}

func (s *Service) PrepareTaskApplications(ctx context.Context, env TaskEnvironment) (TaskApplications, error) {
	out := TaskApplications{AppInstructions: map[string]string{}}
	bindings, warnings, err := s.PlanTaskBindings(ctx, env.SourceWorkspace, env.AgentID, env.RuntimeID, env.DaemonID, env.Provider, env.OwnerID)
	if err != nil {
		return out, err
	}
	out.Warnings = warnings
	names := map[string]bool{}
	for _, name := range env.ExistingSkillNames {
		names[SkillSlug(name)] = true
	}
	for _, binding := range bindings {
		reason := ""
		authorizer := binding.AuthorizationProvider
		if authorizer == "" {
			authorizer = binding.Provider
		}
		definition, known := s.registry().Lookup(binding.AppID)
		switch {
		case env.TaskWorkspace != env.SourceWorkspace:
			reason = "shared_app_authorization_required"
		case !env.Local || !env.RuntimeMatches:
			reason = "app_runtime_changed"
		case authorizer == "codex" && env.CustomProfile:
			reason = "app_runtime_unsupported"
		case !known:
			reason = "app_runtime_unsupported"
		case !env.SupportsApplication(binding.AppID) || !env.HasConnectorCapability(authorizer):
			reason = "daemon_update_required"
		}
		var skills []Skill
		if reason == "" {
			skills, err = s.GetSkills(ctx, binding.AppID)
			if err != nil {
				reason = "skills_unavailable"
			}
		}
		for _, skill := range skills {
			if names[SkillSlug(skill.Name)] {
				reason = "app_skill_name_conflict"
			}
		}
		if reason != "" {
			out.Warnings = append(out.Warnings, protocol.AgentAppWarning{PluginID: binding.AppID, Code: reason})
			continue
		}
		out.AppInstructions[binding.AppID] = definition.TaskInstructions
		out.Bindings = append(out.Bindings, protocol.AgentAppTaskBinding{AuthorizationProvider: binding.AuthorizationProvider, AuthorizationRuntimeID: binding.AuthorizationRuntimeID, GrantID: binding.GrantID, PluginID: binding.AppID, AgentID: binding.AgentID, RuntimeID: binding.RuntimeID, Provider: binding.Provider, AccountID: binding.AccountID, EnabledTools: binding.EnabledTools, Revision: binding.Revision})
		for _, skill := range skills {
			names[SkillSlug(skill.Name)] = true
			out.Skills = append(out.Skills, TaskApplicationSkill{AppID: binding.AppID, Skill: skill})
		}
	}
	out.Instructions += ApplicationWarningsText(out.Warnings)
	return out, nil
}
