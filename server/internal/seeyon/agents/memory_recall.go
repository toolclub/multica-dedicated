package agents

import (
	"encoding/json"
	"math/bits"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
)

func projectTaskExperiences(b *agentmemory.Bundle, rows []Memory, directoryRules []agentmemory.Entry, private bool, project, taskType, prompt string, issueContext ...string) string {
	fullText := strings.Join(append([]string{prompt}, issueContext...), "\n")
	scopedProject := ""
	requiredProject := ""
	searchable := make(map[string]string)
	legacyOnDemand := make(map[string]string)
	type uploadedNote struct{ title, summary, content, project, taskType string }
	sources := make(map[uploadedNote]string)
	uploads := make(map[string]recallUpload)
	for i, m := range rows {
		if (m.Scope == "agent" && !private) || unlocatedAutoExperience(m) || (m.ProjectID != "" && m.ProjectID != project) || (m.TaskType != "" && m.TaskType != taskType) {
			continue
		}
		switch m.Status {
		case "active":
			if !b.IndexedExperiences && m.Scope == "agent" && m.Kind == "experience" && m.LoadMode == "on_demand" {
				legacyOnDemand[m.ID] = m.ProjectID
			} else if m.ProjectID != "" {
				requiredProject = m.ProjectID
			}
			if m.ProjectID != "" {
				scopedProject = m.ProjectID
			}
		case "searchable":
			if !private || m.Scope != "agent" || m.AgentID != b.AgentID || (m.SourceType != "upload" && m.SourceType != "auto_extracted") || m.Kind != "experience" || m.LoadMode != "on_demand" {
				continue
			}
			if !b.IndexedExperiences {
				searchable[m.ID] = m.ProjectID
			} else if m.ProjectID != "" {
				scopedProject = m.ProjectID
			}
		default:
			continue
		}
		if !b.IndexedExperiences && m.Scope == "agent" && m.SourceType == "upload" && m.Kind == "experience" && m.LoadMode == "on_demand" {
			key := uploadedNote{m.Title, m.Summary, m.Content, m.ProjectID, m.TaskType}
			if sources[key] == "" {
				sources[key] = m.ID
			}
			uploads[m.ID] = recallUpload{group: sources[key], source: &rows[i]}
		}
		e := taskMemoryEntry(m)
		e.Selected = m.LoadMode == "always" || (m.LoadMode == "matched" && (!b.IndexedExperiences || m.Kind == "rule") && matchesMemory(m, fullText))
		b.Entries = append(b.Entries, e)
	}
	b.Entries = append(b.Entries, directoryRules...)
	selectMemoryExperiences(b.Entries)
	selectMemoryRules(b.Entries)
	if b.IndexedExperiences {
		return scopedProject
	}
	// The current comment can explicitly change activities. An inherited issue
	// is a useful search query only when the request itself supplies no topic.
	query := prompt
	if len(issueContext) > 0 && !hasRecallTopic(prompt) {
		query = fullText
	}
	recallTaskExperiences(b.Entries, query, uploads)
	// Older CLIs cannot receive the whole index. Reserve space for rules and
	// selected matches before filling spare space with optional experiences.
	if len(b.Entries)-len(searchable) > agentmemory.MaxEntries {
		for id, projectID := range legacyOnDemand {
			searchable[id] = projectID
		}
		scopedProject = requiredProject
	} else {
		legacyOnDemand = nil
	}
	if len(searchable) > 0 {
		scopedProject = trimSearchableEntries(b, searchable, legacyOnDemand, scopedProject)
	}
	return scopedProject
}

// Searchable entries never displace active entries or exceed the v2 wire
// limit. Only the actual projected set contributes to the frozen project pin.
func trimSearchableEntries(b *agentmemory.Bundle, searchable, fallback map[string]string, scopedProject string) string {
	original := b.Entries
	b.Entries = make([]agentmemory.Entry, 0, min(len(original), agentmemory.MaxEntries))
	for _, e := range original {
		if _, optional := searchable[e.ID]; !optional {
			b.Entries = append(b.Entries, e)
		}
	}
	// The two SHA-256 digests, JSON field names and persisted project UUID
	// are added when sealing. The rest of the envelope is measured exactly.
	raw, _ := json.Marshal(b)
	room := agentmemory.MaxBundleBytes - len(raw) - 256
	retained := make(map[string]bool)
	// Reserve constrained wire space for primary sources before adding file pointers.
	for pass := 0; pass < 3; pass++ {
		if pass == 2 && len(fallback) == 0 {
			break
		}
		for _, e := range original {
			project, optional := searchable[e.ID]
			if !optional || retained[e.ID] || len(b.Entries)+len(retained) >= agentmemory.MaxEntries {
				continue
			}
			_, fill := fallback[e.ID]
			if (pass == 0 && !e.Selected) || (pass == 1 && !agentmemory.RelatedUpload(e)) || (pass == 2 && !fill) {
				continue
			}
			raw, _ := json.Marshal(e)
			cost := len(raw) + 1
			if cost > room {
				continue
			}
			room -= cost
			retained[e.ID] = true
			if project != "" {
				scopedProject = project
			}
		}
	}
	if len(retained) > 0 {
		// Retain relevance order across active and searchable sources.
		b.Entries = b.Entries[:0]
		for _, e := range original {
			if _, optional := searchable[e.ID]; !optional || retained[e.ID] {
				b.Entries = append(b.Entries, e)
			}
		}
	}
	return scopedProject
}

var countQuestion = regexp.MustCompile(`(?i)多少|总数|数量|[有共]几[个项条份人名种类次笔张台套页组家]|how many|number of`)
var measuredContent = regexp.MustCompile(`(?i)(?:[0-9]+|[零一二三四五六七八九十百千]+)[[:space:]]*(?:个|项|条|份|人|名|种|类|次|笔|张|台|套|页|组|家)|[0-9]+[[:space:]]+(?:items|records|units|users|entries|applications|cases|steps|groups)\b`)
var catalogTitle = regexp.MustCompile(`(?i)目录|索引|文档清单|资料清单|directory|index|catalog`)
var catalogPurpose = regexp.MustCompile(`(?i)(?:查找|定位|检索|查阅|收录|汇总|存放).{0,24}(?:资料|文档|知识|参考|索引)|(?:资料|文档|索引).{0,20}(?:收录|存放|查阅)|(?:find|locate|list).{0,24}(?:references|documents|guides)`)
var seekingReferences = regexp.MustCompile(`(?i)(?:查找|哪里|哪儿|哪份|哪本|查阅|在哪).{0,10}(?:文档|资料|原文|手册|索引)|(?:文档|资料|原文|手册|索引).{0,10}(?:在哪|哪里|哪儿|路径|位置)|(?:where|find|locate).{0,20}(?:docs|documents|references|manual|index)|readme`)

// Rank only entries already authorized for this exact task. An overlap is a
// reason to consult a source, never evidence that its business rules apply.
func recallTaskExperiences(entries []agentmemory.Entry, prompt string, uploads map[string]recallUpload) {
	const maxSuggestions = 4
	query := make(map[string]bool)
	queryVariants := make(map[string]bool)
	recallTerms(prompt, func(term string) {
		if len(query) < 3*128 && !recallFillers[term] {
			query[term] = true
			if family := numberedVariant(term); family != "" {
				queryVariants[family] = true
			}
		}
	})
	if len(query) < 2 {
		return
	}

	type match struct {
		index int
		terms map[string]int
		score int
		base  int
		cost  int
	}
	quantity := countQuestion.MatchString(prompt)
	catalog := seekingReferences.MatchString(prompt)
	var matches []match
	frequency := make(map[string]int)
	count, size, documents := 0, 0, 0
	for i, e := range entries {
		if e.Kind != "experience" {
			continue
		}
		if e.Selected {
			count++
			size += len(e.Title) + len(e.Summary) + 128
		}
		if e.LoadMode != "on_demand" || e.Summary == agentmemory.OwnerProjectPolicySummary || e.Summary == agentmemory.OwnerAgentPolicySummary || e.Summary == agentmemory.ObservedTestOutcomeSummary {
			continue
		}
		documents++
		terms := make(map[string]int)
		conflictingVariant := false
		matchingVariants := make(map[string]bool)
		otherVariants := make(map[string]bool)
		matchText := func(text string, weight int) {
			recallTerms(text, func(term string) {
				if weight > 1 && len(queryVariants) > 0 {
					if family := numberedVariant(term); queryVariants[family] {
						if query[term] {
							matchingVariants[family] = true
						} else {
							otherVariants[family] = true
						}
					}
				}
				if query[term] {
					terms[term] |= weight
				}
			})
		}
		matchText(e.Title, 4)
		matchText(strings.TrimPrefix(strings.TrimPrefix(e.Summary, agentmemory.UploadedExperiencePrefix), agentmemory.WorkspaceExperiencePrefix), 2)
		for family := range otherVariants {
			if !matchingVariants[family] {
				conflictingVariant = true
				break
			}
		}
		if conflictingVariant {
			continue
		}
		matchText(e.Content, 1)
		for term := range terms {
			frequency[term]++
		}
		if len(terms) >= 2 {
			matches = append(matches, match{index: i, terms: terms})
		}
	}

	strongestBase := 0
	for i := range matches {
		m := &matches[i]
		baseTerms := 0
		hasTopic := false
		e := entries[m.index]
		catalogOnly := !catalog && catalogTitle.MatchString(e.Title) && (catalogPurpose.MatchString(e.Summary) || catalogPurpose.MatchString(e.Content))
		measured := quantity && measuredContent.MatchString(e.Title+" "+e.Content)
		for term, fields := range m.terms {
			rarity := bits.Len(uint((documents + 1) / (frequency[term] + 1)))
			first, _ := utf8.DecodeRuneInString(term)
			if !unicode.Is(unicode.Han, first) || utf8.RuneCountInString(term) <= 2 {
				baseTerms++
				hasTopic = hasTopic || fields > 1
				switch {
				case fields&4 != 0:
					m.base += 4 * rarity
				case fields&2 != 0:
					m.base += 3 * rarity
				default:
					m.base += rarity
				}
			}
			// A word in the actual evidence also counts when it occurs in a
			// shared section heading. Repeating it within one field does not.
			weight := fields
			if fields&1 != 0 {
				weight++
			}
			contribution := weight * rarity
			if measured {
				contribution *= 2
			}
			if catalogOnly && !measured {
				contribution = (contribution + 2) / 3
			}
			m.terms[term] = contribution
			m.score += contribution
		}
		// Longer matching phrases refine the order; they do not lower the
		// minimum evidence needed to qualify the same text as a candidate.
		if baseTerms < 2 || !hasTopic && baseTerms < 4 {
			m.score = 0
			continue
		}
		strongestBase = max(strongestBase, m.base)
		m.cost = len(e.Title) + len(e.Summary) + len(agentmemory.RecalledExperienceBody(e)) + 128
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return entries[matches[i].index].ID < entries[matches[j].index].ID
	})
	seenUploads := make(map[string]bool)
	var selected []agentmemory.Entry
	var positions []int
	covered := make(map[string]bool)
	if len(matches) == 0 {
		return
	}
	for len(selected) < maxSuggestions && count < agentmemory.DefaultInlineExperienceCount {
		best, bestScore := -1, 0
		for i, m := range matches {
			if m.score == 0 {
				break
			}
			if m.base*4 < strongestBase {
				continue
			}
			e := entries[m.index]
			group := uploads[e.ID].group
			if e.Selected || group != "" && seenUploads[group] {
				continue
			}
			if size+m.cost > agentmemory.DefaultInlineExperienceBytes {
				continue
			}
			score := m.score
			// Within the qualified shortlist, prefer evidence that also answers
			// a part of the current question not covered by earlier sources.
			for term, contribution := range m.terms {
				if !covered[term] {
					score += contribution
				}
			}
			if score > bestScore {
				best, bestScore = i, score
			}
		}
		if best < 0 {
			break
		}
		m := &matches[best]
		e := &entries[m.index]
		// Escape only a shortlisted candidate. Most of a large library is
		// never mentioned in the prompt, even for a compound question.
		m.cost = len(strconv.Quote(e.Title)) + len(strconv.Quote(e.Summary)) + len(strconv.Quote(agentmemory.RecalledExperienceBody(*e))) + 128
		if size+m.cost > agentmemory.DefaultInlineExperienceBytes {
			continue
		}
		for term := range m.terms {
			covered[term] = true
		}
		if group := uploads[e.ID].group; group != "" {
			seenUploads[group] = true
		}
		e.Selected = true
		selected = append(selected, *e)
		positions = append(positions, m.index)
		count++
		size += m.cost
	}
	// Reserve two file-only slots for strong runner-ups and the definitions
	// required to interpret their source fields. Related sources stay out of
	// the inline bodies. Definitions do not recursively expand other sources.
	if len(selected) == maxSuggestions {
		var seeds []string
		for _, e := range selected {
			seeds = append(seeds, e.ID)
		}
		for hints := 0; hints < 2 && count < agentmemory.DefaultInlineExperienceCount; hints++ {
			definitions := relatedFieldDefinitions(seeds, uploads)
			next := -1
			for index, m := range matches {
				if m.score == 0 {
					break
				}
				e := entries[m.index]
				group := uploads[e.ID].group
				if m.base*4 < strongestBase || e.Selected || group == "" || seenUploads[group] || !strings.HasPrefix(e.Summary, agentmemory.UploadedExperiencePrefix) {
					continue
				}
				cost := len(strconv.Quote(e.Title)) + len(strconv.Quote(e.Summary)) + 128
				if size+cost > agentmemory.DefaultInlineExperienceBytes {
					continue
				}
				if definitions[e.ID] {
					next = index
					break
				}
				if next < 0 && m.score*3 >= matches[0].score*2 {
					next = index
				}
			}
			if next < 0 {
				break
			}
			e := &entries[matches[next].index]
			size += len(strconv.Quote(e.Title)) + len(strconv.Quote(e.Summary)) + 128
			e.Summary = agentmemory.RelatedUploadPrefix + strings.TrimPrefix(e.Summary, agentmemory.UploadedExperiencePrefix)
			seenUploads[uploads[e.ID].group] = true
			if !definitions[e.ID] {
				seeds = append(seeds, e.ID)
			}
			count++
		}
	}
	// Put the closest source first without changing the relative order of rules
	// or where explicit always/matched entries appear in the task bundle.
	slices.Sort(positions)
	for i, index := range positions {
		entries[index] = selected[i]
	}
}

// A release or environment named in a source topic (e.g. lab42) cannot answer
// a question about its explicitly named sibling (lab43) by word overlap alone.
func numberedVariant(term string) string {
	for i, r := range term {
		if r < '0' || r > '9' {
			if r < 'a' || r > 'z' {
				return ""
			}
			continue
		}
		if i == 0 || strings.Trim(term[i:], "0123456789") != "" {
			return ""
		}
		return term[:i]
	}
	return ""
}

var genericRequest = strings.NewReplacer("帮我", " ", "帮忙", " ", "麻烦", " ", "修一下", " ", "看一下", " ", "看看", " ", "处理一下", " ", "请问", " ", "please", " ", "fix it", " ", "help me", " ")

func hasRecallTopic(question string) bool {
	remaining := genericRequest.Replace(strings.ToLower(question))
	var first string
	specific := false
	recallTerms(remaining, func(term string) {
		if recallFillers[term] {
			return
		}
		if first != "" && term != first || numberedVariant(term) != "" {
			specific = true
		}
		first = term
	})
	return specific
}

var recallFillers = map[string]bool{
	"帮我": true, "一下": true, "请问": true, "这个": true, "那个": true, "怎么": true, "什么": true, "的是": true,
	"能不": true, "不能": true, "可以": true, "帮忙": true, "请帮": true, "一个": true,
	"the": true, "and": true, "this": true, "that": true, "with": true, "for": true, "are": true,
	"can": true, "could": true, "please": true, "help": true, "how": true, "what": true, "why": true, "me": true, "to": true,
}

// Overlapping two- to four-character Han phrases capture unsegmented Chinese product terms. Identifiers
// and other alphabetic words match whole tokens. Work and allocations are
// bounded even if an issue description contains an entire log.
func recallTerms(text string, visit func(string)) {
	if len(text) > 32*1024 {
		text = text[:32*1024]
	}
	starts := [3]int{-1, -1, -1}
	start := -1
	flush := func(end int) {
		if start >= 0 && end-start >= 2 && end-start <= 100 {
			visit(strings.ToLower(text[start:end]))
		}
		start = -1
	}
	for i, r := range text {
		if unicode.Is(unicode.Han, r) {
			flush(i)
			end := i + utf8.RuneLen(r)
			for _, from := range starts {
				if from < 0 {
					break
				}
				visit(text[from:end])
			}
			starts = [3]int{i, starts[0], starts[1]}
			continue
		}
		starts = [3]int{-1, -1, -1}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			if start < 0 {
				start = i
			}
		} else {
			flush(i)
		}
	}
	flush(len(text))
}
