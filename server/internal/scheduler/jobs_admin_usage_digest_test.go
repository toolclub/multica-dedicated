package scheduler

import (
	"strings"
	"testing"
)

func TestFormatDigestDuration(t *testing.T) {
	cases := []struct {
		secs int64
		want string
	}{
		{0, "0m"},
		{-5, "0m"},
		{90, "1m"},
		{3700, "1h 1m"},
		{90000, "1d 1h"},
	}
	for _, tc := range cases {
		if got := formatDigestDuration(tc.secs); got != tc.want {
			t.Fatalf("secs=%d got %q want %q", tc.secs, got, tc.want)
		}
	}
}

func TestBuildAdminUsageDigest(t *testing.T) {
	summary := adminUsageDigestSummary{
		Tasks:       10,
		Failures:    2,
		RuntimeSecs: 3600,
		CostTicks:   123_400_000_000, // $12.34
		Tokens:      4200,
		ActiveUsers: 7,
	}
	agents := []adminUsageDigestAgent{
		{Name: `Reviewer <script>`, RuntimeSecs: 1800, Tasks: 4},
	}

	subject, body := buildAdminUsageDigest("https://example.com/", summary, agents)

	if subject == "" {
		t.Fatal("empty subject")
	}
	if !strings.Contains(body, "80.0%") {
		t.Fatalf("body missing success rate: %s", body)
	}
	if !strings.Contains(body, "$12.34") {
		t.Fatalf("body missing cost: %s", body)
	}
	if !strings.Contains(body, "https://example.com/admin") {
		t.Fatalf("body missing admin link: %s", body)
	}
	// The agent name is HTML-escaped, so no raw tag survives.
	if strings.Contains(body, "<script>") {
		t.Fatalf("agent name was not escaped: %s", body)
	}
	if !strings.Contains(body, "Reviewer &lt;script&gt;") {
		t.Fatalf("agent name not present escaped: %s", body)
	}
}

func TestBuildAdminUsageDigestFallsBackWithoutAppURL(t *testing.T) {
	_, body := buildAdminUsageDigest("", adminUsageDigestSummary{}, nil)
	if !strings.Contains(body, "https://multica.ai/admin") {
		t.Fatalf("expected fallback admin URL: %s", body)
	}
}
