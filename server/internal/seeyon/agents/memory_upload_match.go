package agents

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Retain fingerprints separately from the owner's editable knowledge. In
// particular, a tombstone never contains the original quotation or source text.
type uploadAnchor struct {
	BodyIdentity string `json:"body_identity,omitempty"`
	Terms        string `json:"terms,omitempty"`
	AuthorID     bool   `json:"author_id,omitempty"`
	SingleUnit   bool   `json:"single_unit,omitempty"`
	InlineScope  bool   `json:"inline_scope,omitempty"`
	Source       string `json:"source"`
	Section      string `json:"section,omitempty"`
	Quote        string `json:"quote"`
	Unit         string `json:"unit,omitempty"`
	ValueUnit    string `json:"value_unit,omitempty"`

	Key         string `json:"key,omitempty"`
	Ambiguous   bool   `json:"ambiguous,omitempty"`
	SplitParent bool   `json:"split_parent,omitempty"`
}

type uploadOrigin struct {
	m             Memory
	deleted       bool
	anchor        uploadAnchor
	current       uploadarchive.Location
	protectedUnit uploadarchive.ByteRange
	sourcePresent bool
	unitPresent   bool
	revised       bool
}

type uploadDeltaCounts struct {
	ReviewRequired    int `json:"review_required,omitempty"`
	Searchable        int `json:"searchable,omitempty"`
	PendingActivation int `json:"pending_activation,omitempty"`
	Inserted          int `json:"inserted"`
	Updated           int `json:"updated"`
	Unchanged         int `json:"unchanged"`
	Protected         int `json:"protected"`
}

// Mask only literals presented as settings. Activity names, order IDs, event
// names and the rest of the source sentence remain part of the comparison.
// The original evidence is always stored verbatim.
var settingValue = regexp.MustCompile("(?i)[0-9]+(?:\\.[0-9]+)?[ \\t]*(?:%|％|℃|°C|克|千克|元|分(?:钟)?|天|小时|毫秒|秒|次|笔|米|grams?\\b|kg\\b|g\\b|hours?\\b|days?\\b|ms\\b|seconds?\\b|percent\\b)|`[^`\\r\\n]{1,160}`([ \\t]*(?:前缀|后缀|队列|prefix\\b|suffix\\b|queue\\b))|((?:前缀|后缀|队列|prefix\\b|suffix\\b|queue\\b)[ \\t]*(?:是|为|设为|=|:|：|is|to)?[ \\t]*)`[^`\\r\\n]{1,160}`")

// Inline campaign scopes override section-level identity. A complete rewrite
// mentioning a different campaign must not be treated as a revised procedure.
var inlineScope = regexp.MustCompile(`(?i)活动|促销|项目|春季|夏季|秋季|冬季|campaign|promotion|project`)
var authoredLabel = regexp.MustCompile(`^\s*(?:[-*+]\s+|[0-9]+[.)]\s+)?\*\*([^*\n]{2,160})\*\*\s*[:：]`)
var leadingNumber = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?`)

func markedValues(text string) string {
	if text == "" {
		return ""
	}
	masked := settingValue.ReplaceAllStringFunc(text, func(part string) string {
		if i := strings.IndexByte(part, '`'); i >= 0 {
			j := strings.LastIndexByte(part, '`')
			return part[:i] + "<setting>" + part[j+1:]
		}
		return leadingNumber.ReplaceAllString(part, "<value>")
	})
	if masked == text {
		return ""
	}
	return masked
}

func valueFingerprint(text string) string {
	if v := markedValues(text); v != "" {
		return Digest([]byte(v))
	}
	return ""
}

func legacyChangedUnit(o Memory, l uploadarchive.Location) bool {
	old := markedValues(strings.TrimSpace(o.SourceEvidence))
	// A previous receipt has no document context. A changed value in an
	// unrelated named section cannot inherit the old row from wording alone.
	if old == "" || l.Heading != "" || len([]rune(strings.ReplaceAll(strings.ReplaceAll(old, "<value>", ""), "<setting>", ""))) < 12 {
		return false
	}
	unit := markedValues(l.Unit)
	return unit == old
}

// A section/label alone does not prove that a replacement has the same
// business subject. Require an additional invariant from its source body:
// an unchanged condition, the same leading action and object, or the exact
// same terms rearranged in a different order.
var sourceCondition = regexp.MustCompile(`(?i)^(.{3,100}(?:时|后|前|情况下)|(?:when|if|after|before) [^,;]{4,100})[,，:：]`)
var sourceAction = regexp.MustCompile(`^(先(?:查|检查|核对|验证|读取)|检查|核对|验证|读取)([^，。；：,;:
]{0,32}?)(日志|流水|回执|记录|单据|配置|截图|报告)(?:[,，。；;]|$)`)

func ruleBodyIdentity(unit string) (string, string) {
	body := strings.TrimSpace(authoredLabel.ReplaceAllString(unit, ""))
	if body == "" || len(body) > 8192 {
		return "", ""
	}
	var subject string
	if m := sourceCondition.FindStringSubmatch(body); len(m) > 0 {
		subject = Digest([]byte("condition:" + m[1]))
	} else if m := sourceAction.FindStringSubmatch(body); len(m) > 0 {
		subject = Digest([]byte("action:" + m[1] + ":" + m[3]))
	}
	chars := []rune(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			return -1
		}
		return r
	}, body))
	if len(chars) < 12 {
		return subject, ""
	}
	sort.Slice(chars, func(i, j int) bool { return chars[i] < chars[j] })
	return subject, Digest([]byte(string(chars)))
}

func newUploadAnchor(source, quote string, l uploadarchive.Location) uploadAnchor {
	a := uploadAnchor{Source: source, Section: l.Heading, Quote: Digest([]byte(quote)), Ambiguous: l.Ambiguous, SingleUnit: l.SingleUnit, InlineScope: inlineScope.MatchString(l.Unit)}
	if l.Ambiguous {
		return a
	}
	if l.Unit != "" {
		a.Unit = Digest([]byte(l.Unit))
		a.ValueUnit = valueFingerprint(l.Unit)
	}

	a.BodyIdentity, a.Terms = ruleBodyIdentity(l.Unit)
	if l.ExplicitKey != "" {
		a.Key = Digest([]byte("id:" + l.ExplicitKey))
		a.AuthorID = true
	} else if l.Heading != "" {
		if label := authoredLabel.FindStringSubmatch(l.Unit); len(label) > 1 {
			a.Key = Digest([]byte("label:" + label[1]))
		}
	}
	return a
}

func originMatch(o uploadOrigin, m Memory, a uploadAnchor, l uploadarchive.Location) (score int, changed bool) {
	if o.m.SourcePath != m.SourcePath {
		return 0, false
	}
	old := o.anchor
	// An exact, still-present quotation can identify a legacy !77 memory.
	// Without a prior document we cannot establish its old section for a rewrite.
	if old.Quote == "" {
		if o.m.SourceEvidence != "" && o.sourcePresent && !o.current.Ambiguous && !l.Ambiguous && o.current.Heading == l.Heading &&
			o.current.Start < l.End && l.Start < o.current.End {
			return 3, false
		}
		if !o.sourcePresent && !l.Ambiguous && legacyChangedUnit(o.m, l) {
			return 2, true
		}
		return 0, false
	}
	if old.Section != a.Section {
		return 0, false
	}
	if old.Quote == a.Quote && (old.Unit == a.Unit || old.Unit == "" || a.Unit == "") {
		if o.m.Title == m.Title && o.m.Content == m.Content && o.m.Summary == m.Summary {
			return 9, false
		}
		if !old.Ambiguous && !a.Ambiguous {
			return 8, false
		}
		return 0, false
	}
	if old.Ambiguous || a.Ambiguous {
		return 0, false
	}
	if old.Unit != "" && old.Unit == a.Unit && o.sourcePresent && !o.current.Ambiguous && o.current.Start < l.End && l.Start < o.current.End {
		return 7, false
	}
	// A newly added rule may have exactly the same language as an existing
	// one up to its threshold. Only revise a source which was actually replaced.
	if o.unitPresent || (o.sourcePresent && (o.current.Ambiguous || o.current.End <= l.Start || o.current.Start >= l.End)) {
		return 0, false
	}

	if old.SplitParent && !o.sourcePresent {
		// A changed subquote is not an independently verified revision of
		// the entire overview, even when they used to occupy the same line.
		whole := valueFingerprint(o.m.SourceEvidence)
		if whole == "" || whole != valueFingerprint(m.SourceEvidence) {
			return 0, false
		}
	}
	if old.ValueUnit != "" && old.ValueUnit == a.ValueUnit {
		return 5, true
	}
	slot := (old.Key != "" && old.Key == a.Key) || (old.SingleUnit && a.SingleUnit && old.Section != "")
	subject := old.AuthorID && a.AuthorID || old.BodyIdentity != "" && old.BodyIdentity == a.BodyIdentity || old.Terms != "" && old.Terms == a.Terms
	if slot && subject && !old.InlineScope && !a.InlineScope {
		return 4, true
	}
	return 0, false
}

func rememberUploadAnchor(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload, id, checksum string, a uploadAnchor) error {
	data, e := json.Marshal(a)
	if e != nil {
		return e
	}
	n, e := q.SeeyonUploadRememberOrigin(ctx, db.SeeyonUploadRememberOriginParams{ID: id, WorkspaceID: j.WorkspaceID, AgentID: j.AgentID, OwnerID: j.OwnerID, Checksum: checksum, Anchor: data})
	if e == nil && n != 1 {
		return problem(409, "memory_conflict")
	}
	return e
}

func uploadOrigins(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload, p uploadDeltaPlan) ([]uploadOrigin, error) {
	rows, e := q.SeeyonUploadMemoryOrigins(ctx, db.SeeyonUploadMemoryOriginsParams{WorkspaceID: j.WorkspaceID, AgentID: j.AgentID, OwnerID: j.OwnerID, SourceKey: p.SourceKey, PriorIds: p.PriorIDs, Filename: j.Filename})
	if e != nil {
		return nil, e
	}
	result := make([]uploadOrigin, 0, len(rows))
	for _, row := range rows {
		var v struct {
			Memory
			Anchor uploadAnchor `json:"upload_anchor"`
		}
		if e = json.Unmarshal(row.Data, &v); e != nil {
			return nil, e
		}
		v.Memory.Checksum = row.Checksum
		result = append(result, uploadOrigin{m: v.Memory, anchor: v.Anchor, deleted: row.Deleted})
	}
	return result, nil
}

func backfillArchiveAnchors(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload, raw []byte, ids []string) error {
	if err := q.SeeyonMemoryScopeLock(ctx, j.WorkspaceID+":agent:"+j.AgentID); err != nil {
		return err
	}
	a, e := uploadarchive.Open(raw)
	if e != nil {
		return e
	}
	source := j.SourceKey
	if source == "" {
		source = j.Filename
	}
	os, e := uploadOrigins(ctx, q, j, uploadDeltaPlan{SourceKey: source, PriorIDs: ids})
	if e != nil {
		return e
	}
	byPath := map[string][]string{}
	for _, o := range os {
		if slices.Contains(ids, o.m.ID) && o.m.SourceEvidence != "" && o.anchor.Quote == "" {
			byPath[o.m.SourcePath] = append(byPath[o.m.SourcePath], o.m.SourceEvidence)
		}
	}
	verify, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for path, quotes := range byPath {
		loc, e := a.Locate(verify, path, quotes, nil, nil)
		if e != nil {
			return e
		}
		for _, o := range os {
			if !slices.Contains(ids, o.m.ID) || path != o.m.SourcePath || o.anchor.Quote != "" {
				continue
			}
			if l, ok := loc[o.m.SourceEvidence]; ok {
				if e := rememberUploadAnchor(ctx, q, j, o.m.ID, o.m.Checksum, newUploadAnchor(source, o.m.SourceEvidence, l)); e != nil {
					return e
				}
			}
		}
	}
	return nil
}
