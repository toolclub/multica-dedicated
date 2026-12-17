package agents

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/seeyon/privatescan"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const maxExtractionAttempts = 3

func quotaRetrySeconds(seconds int) int32 {
	if seconds <= 0 {
		return 300
	}
	return int32(min(seconds, 3600))
}

// PinMemoryExtraction enrolls only a generation that actually began on the
// registered route. Missing or unverifiable provenance leaves normal execution alone.
func (s *Store) PinMemoryExtraction(ctx context.Context, id, runtime, daemon, originator string, generation pgtype.Timestamptz, origin protocol.MemoryExtractionOrigin) error {
	if !generation.Valid || !validID(id) || !validID(runtime) || !validID(originator) || daemon == "" ||
		origin.Provider == "" || origin.ProjectID != "" && !validID(origin.ProjectID) ||
		len(origin.Route) != 64 || len(origin.OwnerInputDigest) != 64 || len(origin.Model) > 256 {
		return nil
	}
	if _, err := hex.DecodeString(origin.Route); err != nil {
		return nil
	}
	if _, err := hex.DecodeString(origin.OwnerInputDigest); err != nil {
		return nil
	}
	return db.New(s.Pool).SeeyonPinExtractionStart(ctx, db.SeeyonPinExtractionStartParams{
		Task: id, Runtime: runtime, Originator: originator, Daemon: daemon, Generation: generation, OwnerInputDigest: origin.OwnerInputDigest, Project: origin.ProjectID, Provider: origin.Provider, Model: origin.Model, Route: origin.Route,
	})
}

func (s *Store) MemoryExtractionPending(ctx context.Context, workspace, owner, runtime, daemon string) ([]string, error) {
	q := db.New(s.Pool)
	params := db.SeeyonExtractionPendingParams{Workspace: workspace, Owner: owner, Runtime: runtime, Daemon: daemon}
	due, err := q.SeeyonExtractionDue(ctx, db.SeeyonExtractionDueParams(params))
	if err != nil || !due {
		return nil, err
	}
	return q.SeeyonExtractionPending(ctx, params)
}

type extractionSource struct {
	OwnerInput       string            `json:"owner_input,omitempty"`
	OwnerSupplements []string          `json:"owner_supplements,omitempty"`
	AssistantResult  string            `json:"assistant_final_unverified,omitempty"`
	Findings         []string          `json:"project_observations,omitempty"`
	Tests            []extractionCheck `json:"verified_test_cases,omitempty"`
}

func cleanExtractionText(raw string) string { return privatescan.CleanExtractionText(raw) }

func extractionEvidence(ctx context.Context, q *db.Queries, id string) (db.SeeyonExtractionEvidenceRow, extractionSource, string, error) {
	row, err := q.SeeyonExtractionEvidence(ctx, id)
	if err != nil {
		return row, extractionSource{}, "", translateStoreError(err)
	}
	src := extractionSource{OwnerInput: cleanExtractionText(row.Input), AssistantResult: cleanExtractionText(row.Output)}
	if src.OwnerInput == "" {
		return row, src, "", nil
	}
	if row.MemberChat {
		if !shareableConvention(src.OwnerInput) {
			return row, src, "", nil
		}
		src.AssistantResult = ""
	}
	if src.AssistantResult != "" {
		calls, e := q.SeeyonExtractionTestCalls(ctx, id)
		if e != nil {
			return row, src, "", e
		}
		src.Tests = extractionChecks(calls, src.AssistantResult)
		if row.ProjectID != "" {
			src.Findings, err = projectObservations(ctx, q, id, row, src.AssistantResult)
			if err != nil {
				return row, src, "", err
			}
		}
	}
	// Node acceptance covers the selected result, not a separate message.
	if row.AcceptedNode || row.MemberChat {
		row.OwnerSupplements = nil
	}
	raw, _ := json.Marshal(src)
	for _, message := range row.OwnerSupplements {
		if clean := cleanExtractionText(message); clean != "" {
			src.OwnerSupplements = append(src.OwnerSupplements, clean)
			extended, _ := json.Marshal(src)
			if len(extended) > 64<<10 {
				src.OwnerSupplements = src.OwnerSupplements[:len(src.OwnerSupplements)-1]
				continue
			}
			raw = extended
		}
	}
	if len(raw) > 64<<10 {
		return row, src, "", nil
	}
	return row, src, string(raw), nil
}

func lockExtraction(ctx context.Context, q *db.Queries, ws, owner, runtime, daemon, id string) (db.SeeyonAgentMemoryExtraction, error) {
	row, err := q.SeeyonExtractionLock(ctx, db.SeeyonExtractionLockParams{Workspace: ws, Owner: owner, Runtime: runtime, Daemon: daemon, Task: id})
	if err != nil {
		return row, translateStoreError(err)
	}
	return row, nil
}

func (s *Store) ClaimMemoryExtraction(ctx context.Context, ws, owner, runtime, daemon, id string) (*protocol.MemoryExtractionCommand, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	job, err := lockExtraction(ctx, q, ws, owner, runtime, daemon, id)
	if err != nil {
		return nil, err
	}
	if (job.Status != "pending" && job.Status != "retry" && job.Status != "leased") || time.Now().Before(job.AvailableAt.Time) {
		return nil, problem(409, "memory_extraction_not_ready")
	}
	evidence, _, source, err := extractionEvidence(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if source == "" || job.Attempts >= maxExtractionAttempts {
		status := "skipped"
		if job.Attempts >= maxExtractionAttempts {
			status = "failed"
		}
		if err = q.SeeyonExtractionFinish(ctx, db.SeeyonExtractionFinishParams{Task: job.TaskID, Status: status}); err != nil {
			return nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return nil, problem(409, "memory_extraction_finished")
	}
	token := NewID()
	until, err := q.SeeyonExtractionLease(ctx, db.SeeyonExtractionLeaseParams{TaskID: job.TaskID, ClaimToken: token, ReportDigest: extractionSourceDigest(evidence, source)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, problem(409, "memory_extraction_not_ready")
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &protocol.MemoryExtractionCommand{QuotaBackoff: true, ID: id, TaskID: id, AgentID: util.UUIDToString(job.AgentID), ClaimToken: token, Source: source, Model: job.Model, Route: job.Route, ExpiresAt: until.Time.UnixMilli()}, nil
}

func extractionSourceDigest(e db.SeeyonExtractionEvidenceRow, source string) string {
	raw, _ := json.Marshal([]any{e.Authored, e.ProjectID, e.SModel, source})
	return Digest(raw)
}

func (s *Store) ReportMemoryExtraction(ctx context.Context, ws, owner, runtime, daemon, id string, r protocol.MemoryExtractionReport) error {
	if r.QuotaDeferred || r.ClaimToken == "" || r.RetryAfterSeconds < 0 || len(r.Candidates) > 3 || !(r.ErrorCode == "" || r.ErrorCode == "preempted" || r.ErrorCode == "quota_deferred" || r.ErrorCode == "model_failed" || r.ErrorCode == "route_changed") || r.ErrorCode != "" && len(r.Candidates) > 0 {
		return problem(400, "invalid_extraction_report")
	}
	raw, _ := json.Marshal(r)
	digest := Digest(raw)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	// Match the memory management lock order before validating authority and saving.
	if _, err = q.SeeyonPlazaStoreLockWorkspaceForPublish(ctx, ws); err != nil {
		return translateStoreError(err)
	}
	job, err := lockExtraction(ctx, q, ws, owner, runtime, daemon, id)
	if err != nil {
		return err
	}
	if job.ClaimToken != r.ClaimToken {
		return problem(409, "memory_extraction_claim_changed")
	}
	if job.Status != "leased" {
		if job.ReportDigest == digest {
			return nil
		}
		return problem(409, "memory_extraction_claim_changed")
	}
	if !time.Now().Before(job.AvailableAt.Time) {
		return problem(409, "memory_extraction_lease_expired")
	}
	status := "skipped"
	filters := map[string]int{}
	var preemption, retryAfter int32
	if r.ErrorCode != "" {
		status = "retry"
		if r.ErrorCode == "route_changed" {
			status = "skipped"
		} else if r.ErrorCode == "quota_deferred" {
			preemption = 1
			retryAfter = quotaRetrySeconds(r.RetryAfterSeconds)
		} else if r.ErrorCode == "preempted" {
			preemption = 1
		} else if job.Attempts >= maxExtractionAttempts {
			status = "failed"
		}
	} else if len(r.Candidates) > 0 {
		if _, err = q.SeeyonLockAgentForWorkspaceLink(ctx, db.SeeyonLockAgentForWorkspaceLinkParams{AgentID: util.UUIDToString(job.AgentID), WorkspaceID: ws, OwnerID: owner}); err != nil {
			return translateStoreError(err)
		}
		evidence, src, source, e := extractionEvidence(ctx, q, id)
		if e != nil {
			return e
		}
		if source != "" && job.ReportDigest == extractionSourceDigest(evidence, source) {
			created, e := saveExtractedMemories(ctx, q, job, evidence, src, r.Candidates, filters)
			if e != nil {
				return e
			}
			if created {
				status = "completed"
			}
		} else {
			filters["source_changed"] = len(r.Candidates)
		}
	}
	if err = q.SeeyonExtractionFinish(ctx, db.SeeyonExtractionFinishParams{Task: job.TaskID, Status: status, Digest: digest, Preemption: preemption, RetryAfterSeconds: retryAfter}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if len(filters) > 0 {
		slog.InfoContext(ctx, "background memory candidate counts", "counts", filters)
	}
	return nil
}

// Explicit standing rules can be carried verbatim without trusting a model paraphrase.
var durableOwnerStatement = regexp.MustCompile(`(?i)^(?:今后|以后|每次|一律|始终|长期约定|固定规则|统一规定|always\b|from now on\b|every time\b|our policy is\b|we always\b)`)
var hypotheticalExtraction = regexp.MustCompile(`(?i)(?:假设|假定|假如|例如|仅讨论|未批准|尚未批准|草案|尚未确认|举例|示例|反例|待确认|仅供参考|\bhypothetical\b|\bsuppose\b|\bfor example\b|\bunapproved\b|\bproposal draft\b)`)
var uncertainOwnerStatement = regexp.MustCompile(`(?i)(?:[?？]|请问|是不是|能不能|是否|可能|也许|临时|这次|\bperhaps\b|\bmaybe\b|\bshould we\b|\bthis time\b)`)

func confirmedOwnerRule(input, evidence string) bool {
	// A multi-part policy needs a reviewed, complete evidence block.
	if _, grouped := agentmemory.OwnerEvidenceBlock(input); grouped {
		return false
	}

	if !durableOwnerStatement.MatchString(evidence) || hypotheticalExtraction.MatchString(input) || uncertainOwnerStatement.MatchString(input) || strings.Contains(input, "```") {
		return false
	}
	for _, line := range strings.Split(input, "\n") {
		if strings.TrimSpace(line) == evidence {
			return true
		}
	}
	return false
}

var singleUseRequest = regexp.MustCompile(`(?i)^(?:请|帮我|麻烦|试一试|检查一下|假设|例如|示例|假如|如果你|能否|怎么|如何|please\b|can you\b|could you\b|check\b|test\b|try\b|suppose\b|for example\b|example\b|imagine\b|verify\b|run\b|show me\b)`)

// A fallback for an answer the agent cannot verify describes how to reply
// to this request. Missing domain data alone (for example a missing receipt)
// can still be the condition of a genuine business policy.
var missingAnswerEvidence = regexp.MustCompile(`(?i)(?:(?:没有|缺少|找不到|无法|不能|未能|不足以)(?:可供|可|足够的|可靠的|权威的)?(?:核实|验证|确认|查证|依据|证据|口径)|(?:无法|不能)确定(?:答案|内部口径)|\b(?:cannot|can't|unable to) (?:verify|confirm|substantiate)\b|\b(?:no|insufficient|without) (?:reliable |verifiable |supporting )?(?:evidence|guidance)\b)`)
var replyDirective = regexp.MustCompile(`(?i)(?:回复|回答|答复|不(?:要)?猜测|\b(?:reply|answer|respond|do not guess)\b)`)

// A reviewed paraphrase needs a complete statement in the owner's input.
// Quoting a few words out of a question, example or one-off request is insufficient.
func groundedOwnerFact(input, quote string) bool {
	if missingAnswerEvidence.MatchString(quote) && replyDirective.MatchString(quote) {
		return false
	}
	if utf8.RuneCountInString(quote) < 8 || hypotheticalExtraction.MatchString(input) || strings.Contains(input, "```") || uncertainOwnerStatement.MatchString(quote) || singleUseRequest.MatchString(quote) {
		return false
	}
	if block, grouped := agentmemory.OwnerEvidenceBlock(input); grouped {
		if quote != block {
			return false
		}
		for _, line := range strings.Split(block, "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, ">") || singleUseRequest.MatchString(line) {
				return false
			}
		}
		return true
	}
	matches := func(s string) bool {
		s = strings.TrimSpace(s)
		return s != "" && !singleUseRequest.MatchString(s) && !uncertainOwnerStatement.MatchString(s) && (s == quote || strings.TrimSuffix(s, "。") == quote)
	}
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, ">") {
			continue
		}
		if matches(line) {
			return true
		}
		// Keep sentence terminators: removing a question mark would turn a question
		// into apparent evidence. Semicolons can join a condition and its exception.
		start := 0
		for index, r := range line {
			if strings.ContainsRune("。！？!?", r) {
				end := index + utf8.RuneLen(r)
				if matches(line[start:end]) {
					return true
				}
				start = end
			}
		}
		if matches(line[start:]) {
			return true
		}
	}
	return false
}

func extractionID(ws, owner, agent, project, key string) string {
	raw, _ := json.Marshal([]string{"multica-extracted-memory-v1", ws, owner, agent, project, key})
	return uuid.NewSHA1(uuid.NameSpaceOID, raw).String()
}
func normalizeExtractionText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// Match a revision only when its author, conversation/issue, project and
// wording agree. Keep product codes and activity names literal.
var measuredThreshold = regexp.MustCompile(`(?i)(满|超过|小于|低于|高于|至少|最多|上限为|下限为|at least |at most |exceeds? |below )[[:space:]]*[0-9]+(?:[.][0-9]+)?[[:space:]]*(毫米|厘米|公斤|千克|克|元|天|小时|分钟|秒|%|mm\b|cm\b|kg\b|seconds?\b|days?\b)`)

var declaredRuleID = regexp.MustCompile(`(?i)^(?:规则编号|规则ID|rule[[:space:]]+id)[[:space:]]*[:：][[:space:]]*([a-z0-9][a-z0-9_-]{1,63})(?:[[:space:]：:，,。;；]|$)`)

// Only flag a conflict when the revision uses a basis explicitly excluded
// by the prior rule. A shared topic or sentence prefix alone is ambiguous.
var revisedBasis = regexp.MustCompile(`^([^，,；;。\n]+?)改(按|用)([^，,；;。\n]+)`)

func conflictsWithPriorBasis(revision, prior string) bool {
	parts := revisedBasis.FindStringSubmatch(revision)
	if parts == nil || !strings.HasPrefix(prior, parts[1]+parts[2]) {
		return false
	}
	for _, clause := range strings.FieldsFunc(prior, func(r rune) bool { return strings.ContainsRune("，,；;。\n", r) }) {
		excluded, _, ok := strings.Cut(strings.TrimSpace(clause), "不参与")
		if ok && excluded != "" && strings.HasPrefix(parts[3], excluded) {
			return true
		}
	}
	return false
}

func automaticLineage(e db.SeeyonExtractionEvidenceRow, quote string) string {
	if e.ThreadID == "" {
		return ""
	}
	var shape string
	if label, value, ok := strings.Cut(quote, "="); ok && declaredRuleID.MatchString(label) &&
		strings.TrimSpace(value) != "" && !strings.ContainsAny(value, "=;；，,\n") && !strings.ContainsRune(label, '\n') {
		// Preserve the entire key, including activity and field name. A
		// repeated rule number on its own does not identify the same fact.
		shape = "declared-field:" + strings.TrimSpace(label)
	} else if measuredThreshold.MatchString(quote) {
		shape = measuredThreshold.ReplaceAllString(quote, "${1}#${2}")
	} else {
		return ""
	}
	raw, _ := json.Marshal([]string{e.AuthorID, e.ThreadID, e.ProjectID, strings.Join(strings.Fields(shape), " ")})
	return Digest(raw)
}

func restoreAutomaticLineage(ctx context.Context, q *db.Queries, a Actor, agent string, evidence db.SeeyonExtractionEvidenceRow, rows []Memory) error {
	if !slices.ContainsFunc(rows, func(m Memory) bool {
		return m.SourceType == "auto_extracted" && m.SourceObserved == 0 && m.ProjectID == evidence.ProjectID
	}) {
		return nil
	}
	legacy, err := q.SeeyonLegacyAutomaticOrigins(ctx, db.SeeyonLegacyAutomaticOriginsParams{Workspace: a.WorkspaceID, Agent: agent, Author: evidence.AuthorID, Thread: evidence.ThreadID})
	if err != nil {
		return err
	}
	legacyTimes := make(map[string]int64, len(legacy))
	for _, old := range legacy {
		legacyTimes[old.MemoryID] = old.CreatedAt.Time.UnixMicro()
	}
	for i, old := range rows {
		if observed, ok := legacyTimes[old.ID]; ok && old.ProjectID == evidence.ProjectID {
			rows[i].SourceLineage = automaticLineage(evidence, old.SourceEvidence)
			rows[i].SourceObserved = observed
		}
	}
	return nil
}

func saveExtractedMemories(ctx context.Context, q *db.Queries, job db.SeeyonAgentMemoryExtraction, evidence db.SeeyonExtractionEvidenceRow, src extractionSource, candidates []protocol.MemoryExtractionCandidate, filters map[string]int) (bool, error) {
	a := Actor{UserID: util.UUIDToString(job.OwnerID), WorkspaceID: util.UUIDToString(job.WorkspaceID), Human: true}
	agent := util.UUIDToString(job.AgentID)
	scope, err := resolveMemoryScope(ctx, q, a, "", agent)
	if err != nil {
		return false, err
	}
	if err = q.SeeyonMemoryScopeLock(ctx, a.WorkspaceID+":agent:"+agent); err != nil {
		return false, err
	}
	rows, err := listMemoryScope(ctx, q, a, scope)
	if err != nil {
		return false, err
	}
	var inherited []Memory
	if scope.ListingID != "" {
		published, e := resolveMemoryScope(ctx, q, a, scope.ListingID, "")
		if e != nil {
			return false, e
		}
		inherited, e = listMemoryScope(ctx, q, a, published)
		if e != nil {
			return false, e
		}
	}
	if err = restoreAutomaticLineage(ctx, q, a, agent, evidence, rows); err != nil {
		return false, err
	}
	created := false
	for _, c := range candidates {
		quote := strings.TrimSpace(c.Evidence)
		if len(quote) < 8 || len(quote) > 1600 || len(c.Content) > 8192 || cleanExtractionText(quote) == "" || cleanExtractionText(c.Title) == "" || cleanExtractionText(c.Content) == "" || c.Summary != "" && cleanExtractionText(c.Summary) == "" {
			filters["invalid_or_sensitive"]++
			continue
		}
		ownerInput := ""
		if !evidence.AcceptedNode && evidence.Authored && strings.Contains(src.OwnerInput, quote) {
			ownerInput = src.OwnerInput
		}
		for _, message := range src.OwnerSupplements {
			if strings.Contains(message, quote) {
				ownerInput = message
			}
		}
		if ownerInput == "" && !strings.Contains(src.AssistantResult, quote) {
			filters["evidence_not_in_source"]++
			continue
		}
		topic := ""
		if c.Reviewed {
			topic = strings.TrimSpace(c.Title)
		}
		basis := ownerStatementBasis

		if evidence.MemberChat {
			if !c.Reviewed || quote != src.OwnerInput || !shareableConvention(quote) || !groundedOwnerFact(ownerInput, quote) {
				filters["private_chat"]++
				continue
			}
			basis = memberChatBasis
			c.Content = quote
			c.Summary = ""
			if privateContribution.MatchString(c.Title) || strings.Contains(c.Title, quote) {
				filters["private_title"]++
				continue
			}
		} else if ownerInput != "" && confirmedOwnerRule(ownerInput, quote) {
			// Preserve the owner's exact wording for explicit standing rules.
			c.Content = quote
			c.Summary = ""
			if topic == "" {
				title := []rune(quote)
				c.Title = string(title[:min(64, len(title))])
			}
		} else if !c.Reviewed {
			filters["unreviewed"]++
			continue
		} else if ownerInput != "" && groundedOwnerFact(ownerInput, quote) {
			// Project policy is the owner's actual statement, including its conditions.
			c.Content = quote
		} else {
			testMemory, ok := verifiedTestMemory(quote, src.Tests)
			if !strings.Contains(src.AssistantResult, quote) {
				filters["not_corroborated"]++
				continue
			}
			if ok {
				basis = namedTestBasis
				c.Title = testMemory
				c.Content = testMemory
			} else {
				if privateContribution.MatchString(c.Title) || !slices.Contains(src.Findings, quote) {
					filters["not_corroborated"]++
					continue
				}
				basis = codeFindingBasis
				if evidence.AcceptedNode {
					basis = acceptedFindingBasis
				} else if !evidence.FromChat {
					basis = issueFindingBasis
				}
				c.Content = quote
			}
			c.Summary = ""
		}
		if evidence.ProjectID == "" && (basis == ownerStatementBasis || basis == memberChatBasis) && requiresBoundProject(c.Content) {
			filters["unresolved_project"]++
			continue
		}
		m, e := validateMemory(memoryInput{Kind: "experience", Title: c.Title, Summary: c.Summary, Category: extractedCategory(topic), Content: c.Content, Status: "active", ProjectID: evidence.ProjectID, LoadMode: "on_demand"}, scope)
		if e != nil {
			filters["invalid_memory"]++
			continue
		}
		if basis == ownerStatementBasis || basis == memberChatBasis {
			m.SourceLineage = automaticLineage(evidence, quote)
		}
		m.SourceObserved = evidence.ObservedAt.Time.UnixMicro()
		canonicalContent := strings.Join(strings.Fields(m.Content), " ")
		previous := -1
		unresolvedRevision := false
		skip := false
		for i, old := range rows {
			if old.ProjectID != m.ProjectID {
				continue
			}
			if strings.Join(strings.Fields(old.Content), " ") == canonicalContent || (old.SourceType == "auto_extracted" && old.SourceEvidence == quote) {
				if err := q.SeeyonConfirmExtractedExperience(ctx, db.SeeyonConfirmExtractedExperienceParams{Workspace: a.WorkspaceID, ID: old.ID, Checksum: old.Checksum, ObservedAt: evidence.ObservedAt, SameLineage: m.SourceLineage != "" && old.SourceLineage == m.SourceLineage}); err != nil {
					return false, err
				}
				skip = true
				break
			}
			if m.SourceLineage != "" && old.SourceLineage == m.SourceLineage {
				if previous >= 0 || old.ManuallyEdited || old.EditedBy != "" || old.LoadMode != "on_demand" || (old.Status != "active" && old.Status != "searchable") || max(old.SourceObserved, old.lastConfirmed) >= m.SourceObserved {
					skip = true
					break
				}
				previous = i
			} else if basis == ownerStatementBasis && old.SourceType == "auto_extracted" && topic != "" && topic == old.SourceTopic &&
				(conflictsWithPriorBasis(quote, old.SourceEvidence) || conflictsWithPriorBasis(old.SourceEvidence, quote)) {
				unresolvedRevision = true
			}
		}
		for _, old := range inherited {
			if (old.ProjectID == "" || old.ProjectID == m.ProjectID) && strings.Join(strings.Fields(old.Content), " ") == canonicalContent {
				skip = true
				break
			}
		}
		if skip || (previous < 0 && unresolvedRevision) {
			filters["duplicate_or_conflict"]++
			continue
		}
		identity := "exact:" + strings.Join(strings.Fields(quote), " ")
		// Respect deletion decisions made before lineage keys existed.
		retired, err := q.SeeyonRetiredExtraction(ctx, db.SeeyonRetiredExtractionParams{Owner: a.UserID, Workspace: a.WorkspaceID, Agent: agent, Lineage: m.SourceLineage, OriginalID: extractionID(a.WorkspaceID, a.UserID, agent, m.ProjectID, normalizeExtractionText(quote))})
		if err != nil {
			return false, err
		}
		if retired {
			continue
		}
		if m.SourceLineage != "" {
			identity = "lineage:" + m.SourceLineage
		}
		m.ID = extractionID(a.WorkspaceID, a.UserID, agent, m.ProjectID, identity)
		if previous >= 0 {
			m.ID = rows[previous].ID
			m.Status = rows[previous].Status
		}
		if basis == ownerStatementBasis && evidence.AuthorID != a.UserID {
			basis = contributorStatementBasis
		}
		m.SourceBasis = basis
		m.SourceTopic = topic
		m.SourceType = "auto_extracted"
		m.SourceTaskID = util.UUIDToString(job.TaskID)
		m.SourceEvidence = quote
		m.UpdatedBy = a.UserID
		m.Checksum = memoryChecksum(m)
		budgetErr := checkMemorySaveBudget(rows, m)
		// A large verified body can still fit the indexed library when the active
		// projection reaches its byte budget. Keep the existing fallback.
		var budget *APIError
		if previous < 0 && errors.As(budgetErr, &budget) && budget.Code == "memory_storage_budget_exceeded" {
			m.Status = "searchable"
			m.Checksum = memoryChecksum(m)
			budgetErr = checkMemorySaveBudget(rows, m)
		}
		if budgetErr != nil {
			filters["budget"]++
			continue
		}
		raw, _ := json.Marshal(m)
		var n int64
		action, previousChecksum := "created", ""
		if previous >= 0 {
			previousChecksum = rows[previous].Checksum
			action = "updated"
			n, err = q.SeeyonMemoryUpdate(ctx, db.SeeyonMemoryUpdateParams{ID: m.ID, WorkspaceID: a.WorkspaceID, Data: raw, Checksum: m.Checksum, PreviousChecksum: previousChecksum})
		} else {
			n, err = q.SeeyonMemoryInsert(ctx, db.SeeyonMemoryInsertParams{ID: m.ID, WorkspaceID: a.WorkspaceID, Scope: "agent", ScopeID: agent, Data: raw, Checksum: m.Checksum})
		}
		if err != nil {
			return false, err
		}
		if n == 0 {
			filters["previously_recorded"]++
			continue
		}
		contributor := Actor{UserID: evidence.AuthorID, WorkspaceID: a.WorkspaceID, Human: true}
		if err = recordMemoryEvent(ctx, q, contributor, scope, m, previousChecksum, action); err != nil {
			return false, err
		}
		if previous >= 0 {
			rows[previous] = m
		} else {
			rows = append(rows, m)
		}
		filters["saved"]++
		created = true
	}
	return created, nil
}
