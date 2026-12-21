package agents

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"gopkg.in/yaml.v3"
)

func validatePlatformCapabilities(p *Package) error {
	if len(p.Agent.Skills) > MaxFiles || len(p.Agent.MCP) > 64 {
		return problem(400, "invalid_platform_capabilities")
	}
	seen := map[string]bool{}
	for _, skill := range p.Agent.Skills {
		if !skillName.MatchString(skill.Directory) || skill.Directory == "workspace-compose" || strings.TrimSpace(skill.Name) == "" || utf8.RuneCountInString(skill.Name) > 255 || ScanText(skill.Name) != "" || seen[skill.Directory] {
			return problem(400, "invalid_platform_capabilities")
		}
		seen[skill.Directory] = true
		files := platformSkillFiles(*p, skill.Directory)
		if len(files) == 0 || files[0].Path != "SKILL.md" {
			return problem(400, "invalid_platform_capabilities")
		}
		for _, f := range files {
			if f.Encoding != "" {
				return problem(400, "invalid_platform_capabilities")
			}
		}
	}
	for name, config := range p.Agent.MCP {
		if err := validateMCPEntry(name, config); err != nil {
			return err
		}
	}
	return nil
}

func platformSkillFiles(p Package, directory string) []File {
	var files []File
	prefix := "skills/" + directory + "/"
	for _, file := range p.Files {
		if strings.HasPrefix(file.Path, prefix) {
			file.Path = strings.TrimPrefix(file.Path, prefix)
			files = append(files, file)
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].Path == "SKILL.md" {
			return files[j].Path != "SKILL.md"
		}
		if files[j].Path == "SKILL.md" {
			return false
		}
		return files[i].Path < files[j].Path
	})
	return files
}

func skillFilesFingerprint(files []File) string {
	entries := make([]string, 0, len(files))
	for _, file := range files {
		content := file.Content
		if file.Path == "SKILL.md" {
			match := frontmatter.FindStringSubmatch(strings.ReplaceAll(content, "\r\n", "\n"))
			var header map[string]any
			if len(match) == 2 && yaml.Unmarshal([]byte(match[1]), &header) == nil {
				delete(header, "name")
				raw, _ := yaml.Marshal(header)
				content = string(raw) + strings.ReplaceAll(content, "\r\n", "\n")[len(match[0]):]
			}
		}
		entries = append(entries, file.Path+":"+Digest([]byte(content)))
	}
	sort.Strings(entries)
	return Digest([]byte(strings.Join(entries, "\n")))
}

func platformSkillMatches(ctx context.Context, q *db.Queries, existing db.Skill, files []File) (bool, error) {
	rows, err := q.ListSkillFiles(ctx, existing.ID)
	if err != nil {
		return false, err
	}
	source := service.AgentSkillData{ID: util.UUIDToString(existing.ID), Name: existing.Name, Description: existing.Description, Content: existing.Content}
	for _, row := range rows {
		source.Files = append(source.Files, service.AgentSkillFileData{Path: row.Path, Content: row.Content})
	}
	portable, _, err := PortablePlatformSkills([]service.AgentSkillData{source})
	if err != nil {
		return false, nil
	}
	p := Package{Files: portable}
	return skillFilesFingerprint(platformSkillFiles(p, platformSkillDirectory(source.ID, source.Name))) == skillFilesFingerprint(files), nil
}

// Reuse matching library entries. A name collision creates a separately named
// entry instead of modifying another agent's skill.
func ensurePlatformSkill(ctx context.Context, q *db.Queries, op Operation, spec PlatformSkill, files []File) (db.Skill, error) {
	w, u := memoryUUID(op.WorkspaceID), memoryUUID(op.OwnerID)
	fingerprint := skillFilesFingerprint(files)
	names := []string{spec.Name, string([]rune(spec.Name)[:min(len([]rune(spec.Name)), 200)]) + " · " + fingerprint[:16]}
	for _, name := range names {
		existing, err := q.GetSkillByWorkspaceAndName(ctx, db.GetSkillByWorkspaceAndNameParams{WorkspaceID: w, Name: name})
		if err == nil {
			// A name match must not silently bind a member-only library skill.
			if existing.Visibility != "workspace" {
				continue
			}
			match, e := platformSkillMatches(ctx, q, existing, files)
			if e != nil {
				return db.Skill{}, e
			}
			if match {
				return existing, nil
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.Skill{}, err
		}
		var header struct {
			Description string `yaml:"description"`
		}
		match := frontmatter.FindStringSubmatch(strings.ReplaceAll(files[0].Content, "\r\n", "\n"))
		if len(match) != 2 || yaml.Unmarshal([]byte(match[1]), &header) != nil {
			return db.Skill{}, problem(400, "invalid_platform_capabilities")
		}
		created, err := q.CreateSkill(ctx, db.CreateSkillParams{Visibility: "workspace", VisibleTo: []pgtype.UUID{}, WorkspaceID: w, Name: name, Description: header.Description, Content: files[0].Content, Config: []byte(`{}`), CreatedBy: u})
		if err != nil {
			return db.Skill{}, err
		}
		for _, file := range files[1:] {
			if _, err := q.UpsertSkillFile(ctx, db.UpsertSkillFileParams{SkillID: created.ID, Path: file.Path, Content: file.Content}); err != nil {
				return db.Skill{}, err
			}
		}
		return created, nil
	}
	return db.Skill{}, problem(409, "platform_skill_conflict")
}

func (p *PlatformHost) installPlatformCapabilities(ctx context.Context, q *db.Queries, op Operation, pack Package, agent db.Agent, root string) (db.Agent, map[string]string, error) {
	if err := validatePlatformCapabilities(&pack); err != nil {
		return agent, nil, err
	}
	var previous Operation
	var oldPack Package
	if op.Context.PreviousOperationID != "" {
		var err error
		previous, err = p.Store.Operation(ctx, op.Context.PreviousOperationID)
		if err != nil {
			return agent, nil, err
		}
		oldPack, err = p.previousPackage(ctx, op.WorkspaceID, op.Selection.ListingID, op.Context.PreviousReleaseID)
		if err != nil {
			return agent, nil, err
		}
	}
	if len(pack.Agent.Skills) > 0 || len(previous.Context.InstalledSkills) > 0 {
		if err := q.SeeyonPlazaPlatformLock(ctx, op.WorkspaceID); err != nil {
			return agent, nil, err
		}
	}
	bindings, err := q.ListAgentSkillSummaries(ctx, agent.ID)
	if err != nil {
		return agent, nil, err
	}
	bound := map[string]bool{}
	for _, binding := range bindings {
		bound[util.UUIDToString(binding.ID)] = binding.Enabled
	}
	installed := map[string]string{}
	for _, spec := range pack.Agent.Skills {
		files := platformSkillFiles(pack, spec.Directory)
		oldID := previous.Context.InstalledSkills[spec.Directory]
		enabled, present := bound[oldID]
		if oldID != "" {
			if !present {
				installed[spec.Directory] = oldID
				continue
			}
			old, e := q.GetSkillInWorkspace(ctx, db.GetSkillInWorkspaceParams{ID: memoryUUID(oldID), WorkspaceID: agent.WorkspaceID})
			if e != nil {
				return agent, nil, e
			}
			unchanged, e := platformSkillMatches(ctx, q, old, platformSkillFiles(oldPack, spec.Directory))
			if e != nil {
				return agent, nil, e
			}
			if !unchanged {
				return agent, nil, problem(409, "platform_skill_conflict")
			}
		} else {
			enabled = true
		}
		skill, e := ensurePlatformSkill(ctx, q, op, spec, files)
		if e != nil {
			return agent, nil, e
		}
		if _, alreadyBound := bound[util.UUIDToString(skill.ID)]; oldID == "" && alreadyBound {
			continue
		}
		if e = q.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: agent.ID, SkillID: skill.ID}); e != nil {
			return agent, nil, e
		}
		if oldID != "" {
			if _, e = q.SetAgentSkillEnabled(ctx, db.SetAgentSkillEnabledParams{AgentID: agent.ID, SkillID: skill.ID, Enabled: enabled}); e != nil {
				return agent, nil, e
			}
			if oldID != util.UUIDToString(skill.ID) {
				if e = q.RemoveAgentSkill(ctx, db.RemoveAgentSkillParams{AgentID: agent.ID, SkillID: memoryUUID(oldID)}); e != nil {
					return agent, nil, e
				}
			}
		}
		installed[spec.Directory] = util.UUIDToString(skill.ID)
	}
	for directory, id := range previous.Context.InstalledSkills {
		if _, kept := installed[directory]; kept {
			continue
		}
		old, e := q.GetSkillInWorkspace(ctx, db.GetSkillInWorkspaceParams{ID: memoryUUID(id), WorkspaceID: agent.WorkspaceID})
		if errors.Is(e, pgx.ErrNoRows) {
			continue
		}
		if e != nil {
			return agent, nil, e
		}
		unchanged, e := platformSkillMatches(ctx, q, old, platformSkillFiles(oldPack, directory))
		if e != nil {
			return agent, nil, e
		}
		if unchanged {
			if e = q.RemoveAgentSkill(ctx, db.RemoveAgentSkillParams{AgentID: agent.ID, SkillID: old.ID}); e != nil {
				return agent, nil, e
			}
		}
	}
	priorMCP, err := resolveMCPWorkspace(oldPack.Agent.MCP, root)
	if err != nil {
		return agent, nil, err
	}
	desiredMCP, err := resolveMCPWorkspace(pack.Agent.MCP, root)
	if err != nil {
		return agent, nil, err
	}
	current, err := p.AgentSecrets.AgentMCP(agent)
	if err != nil {
		return agent, nil, err
	}
	if len(desiredMCP) > 0 {
		bindings, e := q.ListEnabledAgentMcpServers(ctx, agent.ID)
		if e != nil {
			return agent, nil, e
		}
		_, own, e := mcpDocument(current)
		if e != nil {
			return agent, nil, e
		}
		for _, binding := range bindings {
			if desired, exists := desiredMCP[binding.Name]; exists && own[binding.Name] == nil {
				config, err := p.AgentSecrets.EnabledServer(binding)
				if err != nil {
					return agent, nil, err
				}
				if !jsonEqual(desired, config) {
					return agent, nil, problem(409, "platform_mcp_conflict")
				}
				delete(desiredMCP, binding.Name)
			}
		}
	}
	config, err := mergeInstalledMCP(current, priorMCP, desiredMCP)
	if err != nil {
		return agent, nil, err
	}
	if config != nil {
		params, err := p.AgentSecrets.InstalledMCP(agent, config)
		if err != nil {
			return agent, nil, err
		}
		agent, err = q.SeeyonPlazaPlatformMCP(ctx, params)
		if err != nil {
			return agent, nil, err
		}
	}
	return agent, installed, err
}

func mergeInstalledMCP(raw []byte, previous, desired map[string]json.RawMessage) ([]byte, error) {
	if len(previous) == 0 && len(desired) == 0 {
		return nil, nil
	}
	doc, current, err := mcpDocument(raw)
	if err != nil {
		return nil, err
	}
	for name, config := range desired {
		own, present := current[name]
		old, managed := previous[name]
		if !present && managed {
			continue
		}
		if present && !mcpConnectionEqual(own, config) && (!managed || !mcpConnectionEqual(own, old)) {
			return nil, problem(409, "platform_mcp_conflict")
		}
		if present {
			var local, next map[string]json.RawMessage
			_ = json.Unmarshal(own, &local)
			_ = json.Unmarshal(config, &next)
			for _, flag := range []string{"enabled", "disabled"} {
				if v, ok := local[flag]; ok {
					next[flag] = v
				}
			}
			config, _ = json.Marshal(next)
		}
		current[name] = config
	}
	for name, old := range previous {
		if _, keep := desired[name]; !keep && jsonEqual(current[name], old) {
			delete(current, name)
		}
	}
	delete(doc, "mcp")
	doc["mcpServers"], err = json.Marshal(current)
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func jsonEqual(left, right []byte) bool {
	var a, b any
	return json.Unmarshal(left, &a) == nil && json.Unmarshal(right, &b) == nil && reflect.DeepEqual(a, b)
}

func mcpConnectionEqual(left, right []byte) bool {
	var a, b map[string]json.RawMessage
	if json.Unmarshal(left, &a) != nil || json.Unmarshal(right, &b) != nil {
		return false
	}
	for _, flag := range []string{"enabled", "disabled"} {
		delete(a, flag)
		delete(b, flag)
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return jsonEqual(x, y)
}
