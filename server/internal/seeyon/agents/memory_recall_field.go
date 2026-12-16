package agents

import (
	"regexp"
	"strings"
)

// Only the ZIP reader supplies this source identity and section fingerprint.
// They remain server-side and are not part of the notebook or v2 task schema.
type recallAnchor struct {
	Source      string `json:"source"`
	Section     string `json:"section"`
	Ambiguous   bool   `json:"ambiguous"`
	InlineScope bool   `json:"inline_scope"`
	AuthorID    bool   `json:"author_id"`
	Key         string `json:"key"`
}

type recallUpload struct {
	group  string
	source *Memory
}

type recallSourceSection struct {
	agent, project, taskType, archive, path, section, authorKey string
}

func provenSection(m *Memory) (recallSourceSection, bool) {
	if m == nil || m.SourceType != "upload" || m.Scope != "agent" || (m.Status != "active" && m.Status != "searchable") || m.ManuallyEdited || m.SourceEvidence == "" || m.SourcePath == "" || m.AgentID == "" || m.sourceAnchor.Ambiguous || m.sourceAnchor.InlineScope || m.sourceAnchor.Source == "" || len(m.sourceAnchor.Section) != 64 {
		return recallSourceSection{}, false
	}
	authorKey := ""
	if m.sourceAnchor.AuthorID {
		authorKey = m.sourceAnchor.Key
		if authorKey == "" {
			return recallSourceSection{}, false
		}
	}
	return recallSourceSection{m.AgentID, m.ProjectID, m.TaskType, m.sourceAnchor.Source, m.SourcePath, m.sourceAnchor.Section, authorKey}, true
}

var quotedField = regexp.MustCompile("<[A-Za-z][A-Za-z0-9_]{1,63}>|`[A-Za-z][A-Za-z0-9_.-]{1,63}`")
var definitionText = regexp.MustCompile(`(?i)取自|来自|读取|获取|取值|对应|表示|赋值|定义为|替换为|设为|指定为|\b(?:read|lookup|obtain|substitute|assign|defined|denotes|means|maps to|comes from|set to)\b`)

// Match symbolic placeholders and explicitly quoted code keys. Ordinary words
// and lowercase HTML tags are too unspecific to connect two observations.
func fieldKeys(text string) []string {
	var keys []string
	for _, field := range quotedField.FindAllString(text, -1) {
		word := field[1 : len(field)-1]
		if strings.ContainsAny(word, "_.-") || strings.ToLower(word) != word {
			keys = append(keys, field)
		}
	}
	return keys
}

// A multi-field quotation may describe the lookup of a different field.
// Shared membership in a template is insufficient to call it a definition.
func definesField(m *Memory, key string) bool {
	if !strings.Contains(m.Title, key) || !strings.Contains(m.SourceEvidence, key) || !definitionText.MatchString(m.SourceEvidence) {
		return false
	}
	for _, field := range fieldKeys(m.SourceEvidence) {
		if field != key {
			return false
		}
	}
	return true
}

// A defining entry must name the exact field in its title, define it in its
// own verified quotation and share the complete source scope with the user's
// current task evidence. Conflicting definitions never resolve by score alone.
func relatedFieldDefinitions(seeds []string, uploads map[string]recallUpload) map[string]bool {
	type definition struct {
		quote    string
		ids      []string
		conflict bool
	}
	wanted := map[recallSourceSection]map[string]*definition{}
	for _, id := range seeds {
		m := uploads[id].source
		section, ok := provenSection(m)
		if !ok {
			continue
		}
		for _, key := range fieldKeys(m.SourceEvidence) {
			if wanted[section] == nil {
				wanted[section] = map[string]*definition{}
			}
			wanted[section][key] = &definition{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	for id, source := range uploads {
		m := source.source
		section, ok := provenSection(m)
		if !ok {
			continue
		}
		for key, binding := range wanted[section] {
			if !definesField(m, key) {
				continue
			}
			if binding.quote != "" && binding.quote != m.SourceEvidence {
				binding.conflict = true
			}
			binding.quote = m.SourceEvidence
			binding.ids = append(binding.ids, id)
		}
	}
	out := map[string]bool{}
	for _, fields := range wanted {
		for _, b := range fields {
			if !b.conflict {
				for _, id := range b.ids {
					out[id] = true
				}
			}
		}
	}
	return out
}
