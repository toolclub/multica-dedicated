// Package callbackurl validates native callback paths against a configured relay.
package callbackurl

import (
	"net/url"
	"regexp"
)

var nativeSuffix = regexp.MustCompile(`^/callback/[A-Za-z0-9_-]{1,128}$`)

// Matches permits the configured root callback and a native client's opaque
// per-server suffix. Origin, escaping and all other URL components stay fixed.
func Matches(issued, configured string) bool {
	expected, err := url.Parse(configured)
	if err != nil || expected.Host == "" || expected.Path != "/callback" || expected.RawPath != "" || expected.User != nil || expected.RawQuery != "" || expected.ForceQuery || expected.Fragment != "" {
		return false
	}
	actual, err := url.Parse(issued)
	if err != nil || actual.Scheme != expected.Scheme || actual.Host != expected.Host || actual.User != nil || actual.RawPath != "" || actual.RawQuery != "" || actual.ForceQuery || actual.Fragment != "" {
		return false
	}
	return actual.Path == expected.Path || nativeSuffix.MatchString(actual.Path)
}
