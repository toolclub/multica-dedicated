package handler

import (
	"strings"
	"testing"
)

func TestSanitizeOctoSSORedirect(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{name: "empty defaults to root", raw: "", want: "/", ok: true},
		{name: "relative path with query", raw: "/octo-space/issues?view=open", want: "/octo-space/issues?view=open", ok: true},
		{name: "absolute url rejected", raw: "https://evil.example/", ok: false},
		{name: "protocol relative url rejected", raw: "//evil.example/path", ok: false},
		{name: "newline rejected", raw: "/ok\nSet-Cookie: bad=1", ok: false},
		{name: "relative path required", raw: "octo-space/issues", ok: false},
		{name: "invalid utf8 rejected", raw: string([]byte{0xff, 0xfe}), ok: false},
		{name: "too long rejected", raw: "/" + strings.Repeat("a", octoSSOMaxRedirectBytes), ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sanitizeOctoSSORedirect(tt.raw)
			if tt.ok {
				if err != nil {
					t.Fatalf("sanitizeOctoSSORedirect returned error: %v", err)
				}
				if got != tt.want {
					t.Fatalf("sanitizeOctoSSORedirect = %q, want %q", got, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("sanitizeOctoSSORedirect(%q) succeeded, want error", tt.raw)
			}
		})
	}
}

func TestValidOctoSSOTicket(t *testing.T) {
	tests := []struct {
		ticket string
		want   bool
	}{
		{ticket: strings.Repeat("a", 32), want: true},
		{ticket: strings.Repeat("a", 128), want: true},
		{ticket: strings.Repeat("a", 31), want: false},
		{ticket: strings.Repeat("a", 129), want: false},
		{ticket: "valid_chars-UNDER_score_0123456789", want: true},
		{ticket: "bad.ticket.with.dot.01234567890123456789", want: false},
		{ticket: "bad ticket with spaces 0123456789012345", want: false},
	}

	for _, tt := range tests {
		if got := validOctoSSOTicket(tt.ticket); got != tt.want {
			t.Fatalf("validOctoSSOTicket(%q) = %v, want %v", tt.ticket, got, tt.want)
		}
	}
}

func TestOctoSSORedirectTarget(t *testing.T) {
	if got := octoSSORedirectTarget("/", "octo-space"); got != "/octo-space/issues" {
		t.Fatalf("root redirect = %q, want /octo-space/issues", got)
	}
	if got := octoSSORedirectTarget("", "octo-space"); got != "/octo-space/issues" {
		t.Fatalf("empty redirect = %q, want /octo-space/issues", got)
	}
	if got := octoSSORedirectTarget("/settings", "octo-space"); got != "/settings" {
		t.Fatalf("explicit redirect = %q, want /settings", got)
	}
	if got := octoSSORedirectTarget("https://evil.example", "octo-space"); got != "/octo-space/issues" {
		t.Fatalf("bad redirect fallback = %q, want /octo-space/issues", got)
	}
	if got := octoSSORedirectTarget("/", ""); got != "/" {
		t.Fatalf("root without workspace = %q, want /", got)
	}
}
