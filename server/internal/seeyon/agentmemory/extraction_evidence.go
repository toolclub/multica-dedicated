package agentmemory

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A request to run tests or fix code may frame a separate, self-contained
// business statement. A heading, condition or exception can instead change
// the meaning of the following (or preceding) statement.
var extractionProcedure = regexp.MustCompile(`(?i)^(?:(?:请|请先|帮我|麻烦)(?:先|再)?(?:修复|实现|完成|修改|运行|执行|验证|测试|交付|检查|核对|对比)|先(?:复现|运行|修复|验证)|(?:修正|修改|修复)后(?:请|是否|运行|执行|验证)|(?:please\s+)?(?:fix|implement|run|test|check|verify|reproduce|summarize)\b)`)
var extractionScopeCue = regexp.MustCompile(`(?i)(?:仅限|仅在|仅适用|只限|只在|只对|只适用|仅对|适用范围|以下规则|下列规则|例外|排除|除非|范围内|活动|项目专用|\b(?:only|except|unless|scope|campaign|applies to|the following)\b)`)

// Platform addressing and a concrete application question surround the rule in
// ordinary issue comments. Keep their bytes visible to the verifier as context.
var ownerAgentAddress = regexp.MustCompile(`^(?:\[@[^\]\r\n]{1,160}\]\(mention://agent/[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}\)[[:space:]]*)+`)

// An observed instance followed by an open question about its outcome is an
// application of the preceding policy. A question challenging the policy or
// introducing another condition must still travel with it.
var caseQuestion = regexp.MustCompile(`^(?:今天|刚才|现在|手上|眼前|这(?:一)?[单袋包笔件批份次个条场组]).+(?:[,，]|应该|应当|该|需要).*(?:谁|哪|几|多少|多久|何时|怎么|如何|怎样)[^，,。！？?]*[？?]$`)
var questionCondition = regexp.MustCompile(`如果|若|假如|除外|例外|除非|反过来|是否|是不是|难道|否则|只要|只有|仍然|也适用|不应该|不该|不用|不再|不适用|但|改为|改成|更正|撤回|门槛|阈值|规则|口径`)
var replyOnly = regexp.MustCompile(`^(?:请)?(?:只|仅)(?:在(?:本|当前|这[个张]?)(?:工单|对话)(?:中|里)?)?(?:回复|回答|给出|说明)(?:核对|验证|处理|检查)?(?:结论|结果|答案)(?:[，,][[:space:]]*(?:不|不要|无需)(?:改|更改|修改)(?:智能体)?配置)?[。.!！]?$`)

func trailingOwnerRequest(line string) bool {
	return replyOnly.MatchString(line) || (caseQuestion.MatchString(line) && !questionCondition.MatchString(line) && !extractionScopeCue.MatchString(line))
}

type ownerSegment struct{ from, to int }

func ownerEvidenceSegments(input string) []ownerSegment {
	var segs []ownerSegment
	begin := 0
	add := func(end int) {
		if strings.TrimSpace(input[begin:end]) != "" {
			segs = append(segs, ownerSegment{begin, end})
		}
		begin = end
	}
	for pos, r := range input {
		end := pos + utf8.RuneLen(r)
		switch r {
		case '\n', '。', '！', '？', '!', '?':
			add(end)
		case '.':
			// English sentence boundaries; keep decimals, file and qualified names intact.
			next, _ := utf8.DecodeRuneInString(input[end:])
			if end == len(input) || unicode.IsSpace(next) {
				add(end)
			}
		}
	}
	add(len(input))
	return segs
}

// OwnerEvidenceBlock returns the one admissible verbatim quote when multiple
// substantive owner passages share context. Keep the intervening text too:
// section headings, list headers and trailing exceptions can bind several sentences.
// Surrounding plain task actions remain separate. A model cannot lift an inner
// sentence from this block, even if an earlier daemon returned one directly.
func OwnerEvidenceBlock(input string) (string, bool) {
	original := input
	input = strings.TrimSpace(input)
	input = input[len(ownerAgentAddress.FindString(input)):]
	segments := ownerEvidenceSegments(input)
	for len(segments) > 1 {
		last := segments[len(segments)-1]
		if !trailingOwnerRequest(strings.TrimSpace(input[last.from:last.to])) {
			break
		}
		input = input[:last.from]
		segments = segments[:len(segments)-1]
	}
	first, last, count := 0, 0, 0
	for _, seg := range segments {
		line := strings.TrimSpace(input[seg.from:seg.to])
		if extractionProcedure.MatchString(line) && !extractionScopeCue.MatchString(line) && !strings.HasSuffix(line, ":") && !strings.HasSuffix(line, "：") {
			continue
		}
		if count == 0 {
			first = seg.from
		}
		last = seg.to
		count++
	}
	if count == 0 || (count == 1 && strings.TrimSpace(original) == strings.TrimSpace(input)) {
		return "", false
	}
	return strings.TrimSpace(input[first:last]), true
}

// ExtractionSentences keeps question marks, decimal points and linked clauses.
// The server and daemon must compare exactly the same observations.
func ExtractionSentences(text string) []string {
	var passages []string
	for _, line := range strings.Split(text, "\n") {
		begin := 0
		for offset, r := range line {
			if r == '。' || r == '！' || r == '？' {
				end := offset + utf8.RuneLen(r)
				passages = append(passages, strings.TrimSpace(line[begin:end]))
				begin = end
			}
		}
		if last := strings.TrimSpace(line[begin:]); last != "" {
			passages = append(passages, last)
		}
	}
	return passages
}
