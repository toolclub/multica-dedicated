package redact

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

const signedURLPlaceholder = "[REDACTED SIGNED URL QUERY]"

// Include escaped slashes because tool arguments may themselves contain JSON.
var httpURLCandidate = regexp.MustCompile(`(?i)(?:https?%3a%2f%2f|https?:\\*/\\*/)[^\s"'<>` + "`" + `]+`)
var signedQueryKey = regexp.MustCompile(`(?i)(?:^|[?&;])(?:x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature|x-goog-credential|x-goog-security-token|googleaccessid|awsaccesskeyid|signature|sig)=`)

// Signed links are bearer capabilities. Drop their entire query before other
// credential patterns run, retaining only the diagnostic host and object path.
func redactSignedURLs(text string) string {
	return httpURLCandidate.ReplaceAllStringFunc(text, func(candidate string) string {
		index := strings.IndexByte(candidate, '?')
		separatorLength := 1
		if index < 0 {
			index = strings.Index(strings.ToLower(candidate), "%3f")
			separatorLength = 3
		}
		if index < 0 || !hasSignedQuery(candidate[index+separatorLength:]) {
			return candidate
		}
		// Preserve prose/Markdown/JSON delimiters outside the URL.
		trimmed := strings.TrimRight(candidate, ".,;)]}\\")
		return candidate[:index+separatorLength] + signedURLPlaceholder + candidate[len(trimmed):]
	})
}
func hasSignedQuery(query string) bool {
	for range 3 {
		query = html.UnescapeString(query)
		query = strings.ReplaceAll(query, `\u0026`, "&")
		if signedQueryKey.MatchString(query) {
			return true
		}
		decoded, err := url.QueryUnescape(query)
		if err != nil || decoded == query {
			return false
		}
		query = decoded
	}
	return signedQueryKey.MatchString(query)
}
func signedURLParameter(key string) bool {
	if decoded, err := url.QueryUnescape(key); err == nil {
		key = decoded
	}
	switch strings.ToLower(key) {
	case "x-amz-signature", "x-amz-credential", "x-amz-security-token", "x-goog-signature", "x-goog-credential", "x-goog-security-token", "googleaccessid", "awsaccesskeyid", "signature", "sig":
		return true
	default:
		return false
	}
}
