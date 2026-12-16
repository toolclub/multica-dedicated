package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	appsruntime "github.com/multica-ai/multica/server/internal/seeyon/agentapps/runtime"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (d *Daemon) seeyonAgentApps() (*appsruntime.Manager, error) {
	d.agentAppsOnce.Do(func() {
		d.agentApps, d.agentAppsError = appsruntime.New(appsruntime.Config{Root: filepath.Join(d.cfg.WorkspacesRoot, ".agentapps", "v1")})
	})
	return d.agentApps, d.agentAppsError
}

func (d *Daemon) closeSeeyonAgentApps() {
	d.agentAppsOnce.Do(func() { d.agentAppsError = context.Canceled })
	if d.agentApps != nil {
		d.agentApps.Close()
	}
}

func (d *Daemon) handleSeeyonAgentAppCommand(ctx context.Context, envelope protocol.AgentAppCommandEnvelope) {
	result := protocol.AgentAppResult{Status: "failed", ErrorCode: "runtime_unavailable"}
	rt := d.findRuntime(envelope.Command.RuntimeID)
	if rt != nil && rt.Provider == envelope.Command.Provider {
		manager, err := d.seeyonAgentApps()
		if err == nil {
			// Pending callbacks/polls already own their native process; local
			// cleanup must also work after an authorizer executable is removed.
			switch envelope.Command.Action {
			case "select_authorizer":
				result = d.selectSeeyonAuthorizer(ctx, rt, envelope.Command.AuthorizationCandidates)
			case "connect_poll", "connect_callback", "disconnect":
				result = manager.Handle(ctx, envelope.Command, "")
			default:
				authorizer := seeyonAuthorizationProvider(envelope.Command.Provider, envelope.Command.AuthorizationProvider)
				path, resolveErr := d.resolveSeeyonAuthorizer(ctx, rt, authorizer, envelope.Command.Action == "connect_start" && authorizer == "codex")
				if resolveErr != nil {
					result = protocol.AgentAppResult{Status: "failed", ErrorCode: resolveErr.Error()}
				} else {
					result = manager.Handle(ctx, envelope.Command, path)
				}
			}
		}
	}
	// OAuth callbacks and authorization URLs never enter a log or a task record.
	reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := d.client.postJSON(reportCtx, "/api/daemon/agentapps/commands/"+envelope.ID+"/report", protocol.AgentAppCommandReport{Result: result}, nil); err != nil {
		d.logger.Warn("agent app report unavailable", "request_id", envelope.ID)
	}
}

func (d *Daemon) selectSeeyonAuthorizer(ctx context.Context, rt *Runtime, candidates []string) protocol.AgentAppResult {
	refreshed := false
	for _, provider := range candidates {
		if _, err := d.resolveSeeyonAuthorizer(ctx, rt, provider, false); err == nil {
			return protocol.AgentAppResult{Status: "available", AuthorizationProvider: provider}
		}
		if !refreshed {
			refreshed = true
			d.refreshAgentAvailability()
			if _, err := d.resolveSeeyonAuthorizer(ctx, rt, provider, false); err == nil {
				return protocol.AgentAppResult{Status: "available", AuthorizationProvider: provider}
			}
		}
	}
	d.kickAgentDiscovery()
	return protocol.AgentAppResult{Status: "failed", ErrorCode: "authorizer_install_required"}
}

func (d *Daemon) acquireSeeyonAgentApps(ctx, lifetime context.Context, task *Task, provider, taskHome, executable string) (json.RawMessage, map[string]string, func() error, error) {
	if len(task.AgentAppBindings) == 0 {
		return nil, nil, func() error { return nil }, nil
	}
	execution := d.findRuntime(task.RuntimeID)
	if execution == nil || execution.Provider != provider {
		return nil, nil, func() error { return nil }, errors.New("agent application runtime binding changed")
	}
	bindings := slices.Clone(task.AgentAppBindings)
	seen := map[string]bool{}
	for _, binding := range bindings {
		if binding.AgentID != task.AgentID || binding.RuntimeID != task.RuntimeID || binding.Provider != provider {
			return nil, nil, func() error { return nil }, errors.New("agent application runtime binding changed")
		}
		if seen[binding.PluginID] {
			return nil, nil, func() error { return nil }, errors.New("duplicate application binding")
		}
		seen[binding.PluginID] = true
	}
	manager, err := d.seeyonAgentApps()
	if err != nil {
		omitAllAgentApplications(task, "app_storage_unavailable")
		return nil, nil, func() error { return nil }, nil
	}
	var leases []*appsruntime.Lease
	release := func() error {
		var cleanupError error
		for i := len(leases) - 1; i >= 0; i-- {
			if err := leases[i].Close(); err != nil {
				cleanupError = errors.Join(cleanupError, err)
				d.logger.Error("agent application credentials require recovery", "task_id", task.ID)
			}
		}
		return cleanupError
	}
	var merged json.RawMessage
	bridges := map[string]string{}
	slices.SortFunc(bindings, func(a, b protocol.AgentAppTaskBinding) int {
		if n := cmp.Compare(a.PluginID, b.PluginID); n != 0 {
			return n
		}
		return cmp.Compare(a.AccountID, b.AccountID)
	})
	var retained []protocol.AgentAppTaskBinding
	for _, binding := range bindings {
		authorizer := seeyonAuthorizationProvider(binding.Provider, binding.AuthorizationProvider)
		path := executable
		// The model executable may be a custom wrapper or an entirely different
		// engine. Managed connectors always resolve their own native CLI entry.
		if authorizer != "codex" {
			path, err = d.resolveSeeyonAuthorizer(ctx, execution, authorizer, false)
		} else {
			_, err = d.resolveSeeyonAuthorizer(ctx, execution, authorizer, true)
		}
		if err != nil {
			omitAgentApplication(task, binding.PluginID, "authorizer_unavailable")
			continue
		}
		lease, err := manager.AcquireTask(ctx, binding, appsruntime.TaskOptions{Home: taskHome, Executable: path, Lifetime: lifetime})
		if err != nil {
			code, fatal := appsruntime.TaskAcquisitionFailure(err)
			if fatal {
				_ = release()
				return nil, nil, func() error { return nil }, err
			}

			omitAgentApplication(task, binding.PluginID, code)
			continue
		}
		retained = append(retained, binding)
		leases = append(leases, lease)
		merged, err = mergeTaskRemoteMCPConfig(merged, lease.MCPConfig)
		if err != nil {
			release()
			return nil, nil, func() error { return nil }, err
		}
		if lease.BridgeURL != "" {
			bridges[binding.PluginID] = lease.BridgeURL
		}
	}
	task.AgentAppBindings = retained
	return merged, bridges, release, nil
}

func seeyonAuthorizationProvider(execution, authorization string) string {
	if authorization != "" {
		return authorization
	}
	return execution
}

func (d *Daemon) resolveSeeyonAuthorizer(ctx context.Context, execution *Runtime, provider string, direct bool) (string, error) {
	connector, ok := appcatalog.FindConnector(provider)
	if !ok {
		return "", errors.New("unsupported_authorization_provider")
	}
	provider = connector.Executable
	if execution == nil {
		return "", errors.New("runtime_unavailable")
	}
	if direct && (execution.Provider != "codex" || execution.ProfileID != "") {
		return "", errors.New("unsupported_runtime_profile")
	}
	entry, ok := d.agents()[provider]
	if !ok || entry.Path == "" {
		return "", errors.New("authorizer_unavailable")
	}
	resolved, _, err := d.resolveAgentEntryForLaunch(ctx, provider, entry)
	if err != nil || !filepath.IsAbs(resolved.Path) || !agentExecutablePresent(resolved.Path) {
		return "", errors.New("authorizer_unavailable")
	}
	return resolved.Path, nil
}

func (d *Daemon) mergeSeeyonRuntimeMcp(provider, version string, managed json.RawMessage, customEnv map[string]string) json.RawMessage {
	merged, err := mergeRuntimeAndAgentMcpConfig(provider, version, managed, customEnv)
	if err != nil {
		d.logger.Warn("agent app: runtime MCP inventory unavailable; using managed configuration", "provider", provider)
		return managed
	}
	return merged
}

func omitAgentApplication(task *Task, app, code string) {
	found := false
	for _, warning := range task.AgentAppWarnings {
		if warning.PluginID == app {
			found = true
			break
		}
	}
	if !found {
		task.AgentAppWarnings = append(task.AgentAppWarnings, protocol.AgentAppWarning{PluginID: app, Code: code})
	}
	keptBindings := make([]protocol.AgentAppTaskBinding, 0, len(task.AgentAppBindings))
	for _, binding := range task.AgentAppBindings {
		if binding.PluginID != app {
			keptBindings = append(keptBindings, binding)
		}
	}
	task.AgentAppBindings = keptBindings
	delete(task.AgentAppInstructions, app)
	if task.Agent != nil {
		kept := make([]SkillData, 0, len(task.Agent.Skills))
		for _, skill := range task.Agent.Skills {
			if skill.Source != "agentapp/"+app {
				kept = append(kept, skill)
			}
		}
		task.Agent.Skills = kept
	}
}
func omitAllAgentApplications(task *Task, code string) {
	for _, binding := range task.AgentAppBindings {
		omitAgentApplication(task, binding.PluginID, code)
	}
	task.AgentAppBindings = nil
}
func appWarningsPrompt(task Task) string {
	return agentapps.ApplicationWarningsText(task.AgentAppWarnings)
}

func ordinaryTaskSkills(skills []SkillData) []SkillData {
	out := make([]SkillData, 0, len(skills))
	for _, skill := range skills {
		if !strings.HasPrefix(skill.Source, "agentapp/") {
			out = append(out, skill)
		}
	}
	return out
}
func applicationTaskSkills(task Task) []SkillData {
	allowed := map[string]bool{}
	for _, binding := range task.AgentAppBindings {
		allowed["agentapp/"+binding.PluginID] = true
	}
	var out []SkillData
	if task.Agent != nil {
		for _, skill := range task.Agent.Skills {
			if allowed[skill.Source] {
				out = append(out, skill)
			}
		}
	}
	return out
}
func applicationTaskInstructions(task Task) string {
	if task.Agent == nil {
		return ""
	}
	text := task.Agent.Instructions
	for _, binding := range task.AgentAppBindings {
		if content := task.AgentAppInstructions[binding.PluginID]; content != "" {
			text += "\n\n" + content
		}
	}
	return text
}

func appToolCount(task Task) int {
	n := 0
	for _, b := range task.AgentAppBindings {
		n += len(b.EnabledTools)
	}
	return n
}

// Route large admitted bundles through one discoverable entry. Keep sibling
// and nested reference paths relative to the original skill directory.
func routeApplicationSkills(task Task) []SkillData {
	if task.Agent == nil {
		return nil
	}
	out := ordinaryTaskSkills(task.Agent.Skills)
	groups := map[string][]SkillData{}
	used := map[string]bool{}
	for _, s := range task.Agent.Skills {
		used[agentapps.SkillSlug(s.Name)] = true
	}
	for _, s := range applicationTaskSkills(task) {
		groups[s.Source] = append(groups[s.Source], s)
	}
	for _, binding := range task.AgentAppBindings {
		src := "agentapp/" + binding.PluginID
		parts := groups[src]
		if len(parts) <= 3 {
			out = append(out, parts...)
			continue
		}
		name := binding.PluginID + "-workflows"
		for used[name] {
			name += "-app"
		}
		used[name] = true
		names := make([]string, 0, len(parts))
		safe := true
		for _, part := range parts {
			names = append(names, part.Name)
			if agentapps.SkillSlug(part.Name) != part.Name || part.Name == "" {
				safe = false
				break
			}
			for _, f := range part.Files {
				if strings.EqualFold(f.Path, "guide.md") {
					safe = false
					break
				}
			}
		}
		if !safe {
			out = append(out, parts...)
			continue
		}
		router := SkillData{ID: src + "/router", Name: name, Source: src, Description: "Guides for " + strings.Join(names, ", ") + "."}
		var body strings.Builder
		body.WriteString("Read the applicable guide and its prerequisites before using the tools.\n")
		for _, part := range parts {
			dir := "references/" + part.Name + "/"
			fmt.Fprintf(&body, "\n- [%s](%sguide.md) — %s\n", part.Name, dir, part.Description)
			router.Files = append(router.Files, SkillFileData{Path: dir + "guide.md", Content: routedGuideMarkdown(part.Content, part.Name, names)})
			for _, f := range part.Files {
				content := f.Content
				if strings.EqualFold(path.Ext(f.Path), ".md") {
					content = routedGuideMarkdown(content, path.Join(part.Name, path.Dir(f.Path)), names)
				}
				router.Files = append(router.Files, SkillFileData{Path: dir + f.Path, Content: content})
			}
		}
		router.Content = body.String()
		out = append(out, router)
	}
	return out
}
