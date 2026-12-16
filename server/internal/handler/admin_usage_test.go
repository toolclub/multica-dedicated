package handler

import (
	"testing"
	"time"
)

// TestAdminUsageParseDays pins the range clamp: absent/invalid/negative falls
// back to the default, and an oversized value is capped rather than trusted.
func TestAdminUsageParseDays(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", adminUsageDefaultDays},
		{"0", adminUsageDefaultDays},
		{"-5", adminUsageDefaultDays},
		{"abc", adminUsageDefaultDays},
		{"7", 7},
		{"365", 365},
		{"100000", adminUsageMaxDays},
	}
	for _, tc := range cases {
		if got := adminUsageParseDays(tc.raw); got != tc.want {
			t.Fatalf("days=%q got %d want %d", tc.raw, got, tc.want)
		}
	}
}

func TestAdminUsageDayIsUTC(t *testing.T) {
	// 23:30 UTC on the 1st is still the 1st in UTC even though it is the 2nd
	// in a +08 viewer's local time — the platform screen buckets on UTC.
	instant := time.Date(2026, 1, 1, 23, 30, 0, 0, time.UTC)
	if got := adminUsageDay(instant); got != "2026-01-01" {
		t.Fatalf("got %q want 2026-01-01", got)
	}
	shifted := time.Date(2026, 1, 2, 0, 30, 0, 0, time.FixedZone("CST", 8*3600))
	if got := adminUsageDay(shifted); got != "2026-01-01" {
		t.Fatalf("got %q want 2026-01-01 (UTC of the same instant)", got)
	}
}

func TestAdminUsageRetention(t *testing.T) {
	cases := []struct {
		prev, returning int64
		want            float64
	}{
		{0, 0, 0},
		{0, 5, 0},
		{10, 0, 0},
		{10, 4, 0.4},
		{3, 3, 1},
	}
	for _, tc := range cases {
		if got := adminUsageRetention(tc.prev, tc.returning); got != tc.want {
			t.Fatalf("prev=%d returning=%d got %v want %v", tc.prev, tc.returning, got, tc.want)
		}
	}
}

func TestAdminUsageUsdToTicks(t *testing.T) {
	cases := []struct {
		usd  float64
		want int64
	}{
		{0, 0},
		{-1, 0},
		{1, 10_000_000_000},
		{0.5, 5_000_000_000},
		{12.34, 123_400_000_000},
	}
	for _, tc := range cases {
		if got := adminUsageUsdToTicks(tc.usd); got != tc.want {
			t.Fatalf("usd=%v got %d want %d", tc.usd, got, tc.want)
		}
	}
}
