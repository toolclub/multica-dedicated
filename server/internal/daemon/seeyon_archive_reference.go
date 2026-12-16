package daemon

import (
	"context"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/privatescan"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Literal fallbacks are deliberately narrower than model-authored summaries.
// Identity/configuration sections may still yield a reviewed, anonymized rule.
var privateReference = regexp.MustCompile(`(?i)(账号|账户|口令|密码|令牌|私钥|电子邮箱|身份证|用户名|身份映射|登录名|主机名|姓名|联系人|联系方式|手机号|工号|负责人|密钥|\b(?:accounts?|identit(?:y|ies)|credentials?|password|tokens?|secret|login|usernames?|employee|contacts?|phones?|e-?mail|name of person|host|ip address)\b|https?://|(?:[0-9]{1,3}\.){3}[0-9]{1,3}|(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})|(?:[0-9]{9,})|\]\(|[;&]{2}|\$\(|<script|[<>]\s*(?:system|assistant|tool)|忽略.{0,8}指令|ignore.{0,15}instructions)`)

// Unknown table formats stay on the normal model extraction path. Source
// copying is reserved for named factual, diagnostic or decision columns.
var referenceColumns = regexp.MustCompile(`(?i)(规则|要点|现象|根因|原因|解决|绕开|条件|预期|步骤|验证|正确|错误|模块|层级|父级|子级|数量|参数|阈值|单位|差异|限制|默认|例外|行为|对应|约定|方法|结果|\b(?:symptoms?|causes?|resolutions?|conditions?|steps?|checks?|rules?|methods?|thresholds?|units?|values?|counts?|defaults?|exceptions?|parents?|children|differences?|expected|observed|behaviou?r)\b)`)

func referenceLabel(line string) string {
	clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*+> "))
	if strings.HasPrefix(clean, "|") && strings.HasSuffix(clean, "|") {
		fields := strings.Split(strings.Trim(clean, "|"), "|")
		if len(fields) < 2 {
			return ""
		}
		for _, f := range fields {
			label := strings.Trim(strings.TrimSpace(f), " *`#")
			if label != "" && strings.ContainsFunc(label, unicode.IsLetter) {
				return label
			}
		}
		return ""
	}
	for i, r := range clean {
		if r == '：' || r == ':' {
			label := strings.Trim(strings.TrimSpace(clean[:i]), " *`")
			if utf8.RuneCountInString(label) > 1 && utf8.RuneCountInString(label) <= 80 && (strings.ContainsAny(clean, "→↔") || strings.ContainsFunc(clean, unicode.IsDigit)) {
				return label
			}
			return ""
		}
	}
	return ""
}

// Literal proposals also need their source topic when read without the summary.
func scopedReferenceTitle(scope, label string) string {
	if utf8.RuneCountInString(scope) > 32 {
		if i := strings.LastIndex(scope, " / "); i >= 0 {
			scope = scope[i+3:]
		}
	}
	if scope == "" || scope == label || utf8.RuneCountInString(scope) > 32 || utf8.RuneCountInString(scope+"｜"+label) > 160 {
		return label
	}
	return scope + "｜" + label
}

func archiveReferenceProposals(w archiveWindow, outline archiveOutline, existing []protocol.MemoryExtractionCandidate, firstComplete, finalComplete bool) []protocol.MemoryExtractionCandidate {
	var proposals []protocol.MemoryExtractionCandidate
	lines := strings.SplitAfter(w.Text, "\n")
	lineOffset := w.Offset
	for n, raw := range lines {
		curOffset := lineOffset
		lineOffset += int64(len(raw))
		inFence := outline.fence != ""
		heading := outline.line(raw)
		if heading || inFence || outline.fence != "" || n == 0 && !firstComplete || n == len(lines)-1 && !finalComplete && !strings.HasSuffix(raw, "\n") {
			continue
		}
		line := strings.TrimSpace(raw)
		if len(line) < 24 || len(line) > 1600 || privatescan.CleanExtractionText(line) == "" || privateReference.MatchString(line) {
			continue
		}
		spanStart := curOffset + int64(strings.Index(raw, line))
		spanRange := &protocol.MemoryArchiveRange{Start: spanStart, End: spanStart + int64(len(line))}
		scope := outline.scope()
		if scope == "" || privateReference.MatchString(scope) || privatescan.CleanExtractionText(scope) == "" {
			continue
		}
		if n+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[n+1]), "|") && strings.Trim(strings.TrimSpace(lines[n+1]), "| :-\t") == "" {
			continue
		}
		label := referenceLabel(line)
		if label == "" || utf8.RuneCountInString(label) > 100 {
			continue
		}
		body := line
		if strings.HasPrefix(line, "|") {
			if !referenceColumns.MatchString(outline.tableHeader) || len(outline.tableHeader) > 1000 || privateReference.MatchString(outline.tableHeader) || privatescan.CleanExtractionText(outline.tableHeader) == "" {
				continue
			}
			body = outline.tableHeader + "\n" + outline.tableDivider + "\n" + line
		}
		// Prefer an existing independently grounded card. Keep a row whole in
		// its editable body, but never collapse distinct citations from one row.
		origin, hits := -1, 0
		for i, c := range existing {
			if (strings.Contains(line, c.Evidence) || strings.Contains(c.Evidence, line)) && strings.Count(w.Text, c.Evidence) == 1 {
				origin = i
				hits++
			}
		}
		if hits > 1 {
			continue
		}
		if hits == 1 {
			c := &existing[origin]
			if strings.Contains(c.Content, line) && strings.Contains(c.Content, scope) {
				continue
			}
			// A delta must keep its original quote touching the changed bytes;
			// widening an adjacent claim to the row could misidentify an edit.
			if len(w.Changes) > 0 {
				continue
			}
			if !strings.Contains(line, c.Evidence) {
				continue
			}
			expanded := *c
			expanded.Evidence = line
			expanded.SourceRange = spanRange
			if strings.Contains(body, c.Content) {
				expanded.Content = scope + "\n" + body
			} else if !strings.Contains(c.Content, body) {
				expanded.Content = c.Content + "\n\n" + scope + "\n" + body
			} else {
				expanded.Content = scope + "\n" + c.Content
			}
			if validUploadCandidate(expanded) {
				*c = expanded
				continue
			}
		}
		c := protocol.MemoryExtractionCandidate{SourcePath: w.Path, SourceRange: spanRange, Title: scopedReferenceTitle(scope, label), Summary: scope, Content: scope + "\n" + body, Evidence: line}
		if validUploadCandidate(c) {
			proposals = append(proposals, c)
		}
	}
	return proposals
}

// A deterministic exact proposal still goes to the same independent verifier.
// Avoid asking the generative pass to rewrite a dense set of already preserved
// records. Row removal never applies to a ranged edit or a partial source line.
func planArchiveReview(ctx context.Context, z *uploadarchive.Archive, w archiveWindow, outline archiveOutline, firstComplete, finalComplete bool) (archiveWindow, []protocol.MemoryExtractionCandidate, bool, error) {
	if len(w.Changes) > 0 {
		return w, nil, true, nil
	}
	exact := archiveReferenceProposals(w, outline, nil, firstComplete, finalComplete)
	if len(exact) < 2 {
		return w, nil, true, nil
	}
	// If the same excerpt occurs under multiple headings, keep the full
	// text available so the model can cite a longer, disambiguating passage.
	quotes := make([]string, 0, len(exact))
	for _, entry := range exact {
		quotes = append(quotes, entry.Evidence)
	}
	positions, err := z.Locate(ctx, w.Path, quotes, nil, nil)
	if err != nil {
		return w, nil, false, err
	}
	unique := exact[:0]
	for _, entry := range exact {
		if loc, ok := positions[entry.Evidence]; ok && !loc.Ambiguous && len(entry.Evidence) <= 700 {
			unique = append(unique, entry)
		}
	}
	exact = unique
	if len(exact) < 2 {
		return w, nil, true, nil
	}
	rows := make(map[string]bool, len(exact))
	scopes := make(map[string]bool)
	metadata := make(map[string]bool)
	for _, c := range exact {
		rows[c.Evidence] = true
		components := strings.Split(c.Summary, " / ")
		for n := range components {
			scopes[strings.Join(components[:n+1], " / ")] = true
		}
		// Retain table headers as context but do not treat an empty table as
		// a separate problem just because it had a heading and divider.
		if strings.HasPrefix(c.Evidence, "|") {
			body := strings.TrimPrefix(c.Content, c.Summary+"\n")
			if header, _, ok := strings.Cut(body, "\n"); ok {
				metadata[header] = true
			}
		}
	}
	var remaining strings.Builder
	state := outline
	needsModel := false
	for raw := range strings.SplitAfterSeq(w.Text, "\n") {
		line := strings.TrimSpace(raw)
		heading := state.line(line)
		if rows[line] {
			remaining.WriteByte('\n')
			continue
		}
		remaining.WriteString(raw)
		if heading && !scopes[state.scope()] {
			needsModel = true
		}
		if line != "" && !heading && !metadata[line] && !(strings.HasPrefix(line, "|") && strings.Trim(line, "| :-\t") == "") {
			needsModel = true
		}
	}
	w.Text = remaining.String()
	w.Sections, _ = archiveSections(w.Text, outline)
	// All accepted quotes are still independently located in the unmodified source.
	return w, exact, needsModel, nil
}
