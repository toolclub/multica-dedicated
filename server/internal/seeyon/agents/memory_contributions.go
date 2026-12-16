package agents

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A member chat is private even when its agent is shared. Only self-contained
// team conventions are eligible, never a chat transcript or a personal preference.
var sharedConvention = regexp.MustCompile(`(?i)(团队约定|统一规定|业务规则|项目约定|操作规范|规定[：:]|规则[：:]|必须|一律|统一按|不得|禁止|\b(team policy|business rule|must|shall)\b)`)
var privateContribution = regexp.MustCompile(`(?i)(我|私下|私聊|私人|私密|个人|保密|隐私|秘密|不公开|不要分享|不要记录|不分享|不保存|姓名|病历|住院|家庭|账号|口令|密码|密钥|手机|电话|住址|身份证|薪资|工资|邮箱|联系方式|银行卡|护照|微信|(?:[0-9]{1,3}\.){3}[0-9]{1,3}|https?://|@|\p{Nd}(?:[\s\p{Zs}().（）+\-‐‑–—－]*\p{Nd}){6,}|\b(i|my|me|mine|personal|private|secret|password|confidential|token|salary)\b)`)

func shareableConvention(text string) bool {
	return len(text) <= 1600 && len(agentmemory.ExtractionSentences(text)) == 1 && sharedConvention.MatchString(text) && !privateContribution.MatchString(text) &&
		!uncertainOwnerStatement.MatchString(text) && !hypotheticalExtraction.MatchString(text) && !strings.ContainsAny(text, "\n\r")
}

var workFinding = regexp.MustCompile(`(?i)(根因|原因是|导致|修复|复用|解决|恢复|改用|校验|\b(root cause|caused|reuse|fixed|resolved|restored)\b)`)
var tentativeFinding = regexp.MustCompile(`(?i)(待验证|未验证|待核实|未复现|建议|计划|预计|推测|猜测|怀疑|下一步|\b(may|might|suggest|plan|unverified|likely)\b)`)
var codeSymbol = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{4,}`)

// These are observations, not proof of causality. Recheck the same bounded
// evidence at report time, without copying tool output into the model input.
func projectObservations(ctx context.Context, q *db.Queries, id string, e db.SeeyonExtractionEvidenceRow, answer string) ([]string, error) {
	var findings []string
	checked := 0
	for _, quote := range agentmemory.ExtractionSentences(answer) {
		if !workFinding.MatchString(quote) || tentativeFinding.MatchString(quote) ||
			privateContribution.MatchString(quote) || uncertainOwnerStatement.MatchString(quote) || hypotheticalExtraction.MatchString(quote) ||
			utf8.RuneCountInString(quote) < 12 || len(quote) > 1600 {
			continue
		}
		if e.AcceptedNode {
			findings = append(findings, quote)
			if len(findings) == 3 {
				break
			}
			continue
		}
		symbols := findingSymbols(quote)
		if len(symbols) < 2 {
			continue
		}
		checked++
		ok, err := q.SeeyonExtractionHasCodeEvidence(ctx, db.SeeyonExtractionHasCodeEvidenceParams{Task: id, Symbols: symbols})
		if err != nil {
			return nil, err
		}
		if ok {
			findings = append(findings, quote)
		}
		if checked >= 3 {
			return findings, nil
		}
	}
	return findings, nil
}

func findingSymbols(quote string) []string {
	var symbols []string
	for _, name := range codeSymbol.FindAllString(quote, -1) {
		if strings.ToLower(name) == name && !strings.Contains(name, "_") {
			continue
		}
		if !slices.Contains(symbols, name) {
			symbols = append(symbols, name)
		}
	}
	return symbols
}

// Team deliveries require both the requesting member and the agent owner
// to have access. Recheck this under the delivery lock before dispatch.
func CanReceiveTeamExperience(ctx context.Context, q *db.Queries, scope db.SeeyonTeamMemoryViewerParams, project string) (bool, error) {
	allowed, err := q.SeeyonTeamMemoryViewer(ctx, scope)
	if err != nil || !allowed || project == "" {
		return allowed, err
	}
	hidden, err := projectaccess.ForPrincipals(ctx, q, scope.Workspace, scope.Viewer, scope.Owner)
	if err != nil {
		return false, err
	}
	return validID(project) && hidden.CanSeeProject(memoryUUID(project)), nil
}
