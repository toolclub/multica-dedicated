package daemon

import (
	"bytes"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Platform skill refs replace ordinary inline copies. App resources have their
// own pinned manifest and travel inline alongside those refs, so preserve only
// app skills declared by this task's scoped bindings.
func mergeSeeyonAgentAppSkills(task *Task, resolved []SkillData) error {
	const prefix = "agentapp/"
	if len(task.AgentAppBindings) == 0 {
		for _, list := range [][]SkillData{task.Agent.Skills, resolved} {
			for _, skill := range list {
				if strings.HasPrefix(skill.Source, prefix) {
					return errors.New("application skill is unbound")
				}
			}
		}
		task.Agent.Skills = resolved
		return nil
	}
	allowed := map[string]map[string]bool{}
	registry := appcatalog.DefaultRegistry()
	for _, binding := range task.AgentAppBindings {
		definition, ok := registry.Lookup(binding.PluginID)
		if !ok || binding.AgentID != task.AgentID || binding.RuntimeID != task.RuntimeID || allowed[prefix+binding.PluginID] != nil {
			return errors.New("invalid application skill binding")
		}
		names := map[string]bool{}
		for _, name := range definition.Skills {
			names[name] = true
		}
		allowed[prefix+binding.PluginID] = names
	}
	merged := make([]SkillData, 0, len(resolved))
	usedSlugs := map[string]bool{}
	for _, skill := range resolved {
		if strings.HasPrefix(skill.Source, prefix) {
			if len(task.Agent.SkillRefs) != 0 {
				return errors.New("unexpected application skill reference")
			}
			continue
		}
		merged = append(merged, skill)
		usedSlugs[agentapps.SkillSlug(skill.Name)] = true
	}
	for _, skill := range task.Agent.Skills {
		if !strings.HasPrefix(skill.Source, prefix) {
			continue
		}
		names := allowed[skill.Source]
		if !names[skill.Name] {
			return errors.New("application skill is unbound, undeclared, or duplicated")
		}
		slug := agentapps.SkillSlug(skill.Name)
		if usedSlugs[slug] {
			return errors.New("application skill name conflicts with a task skill")
		}
		delete(names, skill.Name)
		usedSlugs[slug] = true
		merged = append(merged, skill)
	}
	for _, names := range allowed {
		if len(names) != 0 {
			return errors.New("required application skills are missing from the task")
		}
	}
	task.Agent.Skills = merged
	return nil
}

var guideFrontmatter = regexp.MustCompile(`(?ms)\A---\r?\n.*?^---\r?(?:\n|$)`)

// Keep the published Markdown byte-for-byte except for destinations naming
// an entry point moved into this router. Goldmark's parser exposes the raw
// destination slices into the source, so this same-width rename needs no
// Markdown serialization and cannot change a label, title, or code sample.
func routedGuideMarkdown(content, originalDir string, skillNames []string) string {
	const oldName = "SKILL.md"
	if !strings.Contains(content, oldName) {
		return content
	}
	source := append([]byte(content), '\n')
	body := source[len(guideFrontmatter.Find(source)):]
	doc := goldmark.DefaultParser().Parse(text.NewReader(body))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var target []byte
		switch node := n.(type) {
		case *ast.Link:
			target = node.Destination
		case *ast.Image:
			target = node.Destination
		case *ast.LinkReferenceDefinition:
			target = node.Destination
		default:
			return ast.WalkContinue, nil
		}
		rawPath := target
		if idx := bytes.IndexAny(target, "?#"); idx >= 0 {
			rawPath = target[:idx]
		}
		if !bytes.HasSuffix(rawPath, []byte(oldName)) {
			return ast.WalkContinue, nil
		}
		relative, err := url.Parse(string(rawPath))
		if err != nil || relative.IsAbs() || relative.Host != "" || path.IsAbs(relative.Path) || path.Base(relative.Path) != oldName {
			return ast.WalkContinue, nil
		}
		if slices.Contains(skillNames, path.Dir(path.Join(originalDir, relative.Path))) {
			copy(rawPath[len(rawPath)-len(oldName):], "guide.md")
		}
		return ast.WalkContinue, nil
	})
	return string(source[:len(content)])
}
