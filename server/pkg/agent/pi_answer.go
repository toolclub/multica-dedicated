package agent

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Some Pi gateways serialize reasoning or a tool-call envelope as answer text.
// Recognize only a provider prologue. Ordinary prose, fenced examples and the
// user's literal markup after the answer starts pass through unchanged.
type piAnswerFilter struct {
	public   bool
	discard  bool
	stripped bool
	pending  string
	closing  string
}

func (f *piAnswerFilter) write(delta string) string {
	if f.discard {
		return ""
	}
	if f.public {
		return delta
	}
	s := f.pending + delta
	f.pending = ""
	var out strings.Builder
	for s != "" {
		if f.closing != "" {
			i := strings.Index(s, f.closing)
			if i < 0 {
				// Never accumulate a reasoning block. Keep only a potential
				// split closing marker and discard all its other bytes.
				for n := min(len(f.closing)-1, len(s)); n > 0; n-- {
					if strings.HasSuffix(s, f.closing[:n]) {
						f.pending = s[len(s)-n:]
						break
					}
				}
				break
			}
			s = s[i+len(f.closing):]
			f.closing = ""
			continue
		}
		// Prefix bytes can also be split before a UTF-8 whitespace rune.
		// A leading byte-order mark is framing, never visible answer text.
		if !utf8.FullRuneInString(s) {
			f.pending = s
			break
		}
		r, n := utf8.DecodeRuneInString(s)
		if r == '\uFEFF' || unicode.IsSpace(r) {
			if r != '\uFEFF' {
				out.WriteString(s[:n])
			}
			s = s[n:]
			continue
		}
		size, closing, partial := piProviderPrologue(s)
		if size > 0 {
			f.stripped = true
			if closing == "\x00" {
				f.discard = true
				break
			}
			f.closing = closing
			s = s[size:]
			continue
		}
		if partial {
			f.pending = s
			break
		}
		f.public = true
		out.WriteString(s)
		break
	}
	return out.String()
}

func (f *piAnswerFilter) finish() string {
	s := f.pending
	f.pending = ""
	if f.closing != "" || f.discard {
		return ""
	}
	if s == "<think" || strings.Contains(s, "DSML") {
		f.stripped = true
		return ""
	}
	return s
}

func piProviderPrologue(s string) (size int, closing string, partial bool) {
	const think = "<think>"
	if strings.HasPrefix(s, think) {
		return len(think), "</think>", false
	}
	if strings.HasPrefix(think, s) {
		return 0, "", true
	}
	// Pi providers use both forms of the DSML delimiter. Closing-only tags
	// can follow a discarded block; they never represent actual tool events.
	for _, bar := range []string{"｜｜", "｜", "||", "|"} {
		prefix := bar + "DSML" + bar
		for _, lead := range []string{"<", "</"} {
			marker := lead + prefix
			if strings.HasPrefix(marker, s) {
				return 0, "", true
			}
			if !strings.HasPrefix(s, marker) {
				continue
			}
			for _, tag := range []string{"function_calls", "tool_calls", "tool_call", "invoke", "parameter"} {
				opener := marker + tag
				if strings.HasPrefix(opener, s) {
					return 0, "", true
				}
				if !strings.HasPrefix(s, opener) || !strings.ContainsRune("> \t\n\r", rune(s[len(opener)])) {
					continue
				}
				close := ""
				if lead == "<" {
					close = "</" + prefix + tag + ">"
				}
				if end := strings.IndexByte(s[len(opener):], '>'); end >= 0 {
					return len(opener) + end + 1, close, false
				}
				if len(s) > 512 {
					return len(s), "\x00", false
				}
				return 0, "", true
			}
		}
	}
	return 0, "", false
}

// Some Pi versions emit the terminal assistant message without text deltas.
// Inspect only text parts for this failure signal. Never reconstruct an answer
// from an old transcript or native thinking/tool payloads.
func piOnlyEnvelope(content json.RawMessage) bool {
	var parts []struct{ Type, Text string }
	if json.Unmarshal(content, &parts) != nil {
		return false
	}
	var guard piAnswerFilter
	for _, part := range parts {
		if part.Type == "text" && strings.TrimSpace(guard.write(part.Text)) != "" {
			return false
		}
	}
	return strings.TrimSpace(guard.finish()) == "" && guard.stripped
}

// PiPublicAnswer applies the Pi adapter's streaming boundary to an older
// client's final-only result. The caller controls task and Issue lifecycle.
func PiPublicAnswer(raw string) (visible string, stripped bool) {
	var filter piAnswerFilter
	visible = filter.write(raw) + filter.finish()
	return visible, filter.stripped
}
