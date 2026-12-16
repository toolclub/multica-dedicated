package callbackurl

import "testing"

func TestMatchesNativeCallbackSuffix(t *testing.T) {
	configured := "http://127.0.0.1:18278/callback"
	for _, issued := range []string{configured, configured + "/W2QUbtwYBOaR", configured + "/native_1-test"} {
		if !Matches(issued, configured) {
			t.Fatalf("rejected native callback %q", issued)
		}
	}
	for _, issued := range []string{
		"http://localhost:18278/callback/test", "http://127.0.0.1:18279/callback/test", "https://127.0.0.1:18278/callback/test",
		configured + "/../escape", configured + "/%2e%2e", configured + "/%74est", configured + "/a/b", configured + "/", configured + "?redirect=evil", configured + "?",
		"http://user@127.0.0.1:18278/callback", configured + "/test#fragment",
	} {
		if Matches(issued, configured) {
			t.Fatalf("accepted changed callback %q", issued)
		}
	}
}
