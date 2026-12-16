package handler

import (
	"regexp"
	"strconv"
	"testing"
)

// The admin stats queries are executed as prepared statements, so the number of
// bound arguments must equal the statement's placeholder count. Reusing $1 in
// two places is tempting to "pass twice" — Postgres rejects the extra bind
// parameter, and that shipped once as a 500 on /api/admin/stats. Pin each SQL's
// arity so a change to a query is a conscious change to its caller.
func TestAdminStatsSQLPlaceholderCounts(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want int
	}{
		{"issue status", adminStatsIssueStatusSQL, 0},
		{"issue priority", adminStatsIssuePrioritySQL, 0},
		{"issues by day", adminStatsIssuesByDaySQL, 1},
		{"comments by day", adminStatsCommentsByDaySQL, 1},
		{"top creators", adminStatsTopCreatorsSQL, 3},
		{"projects", adminStatsProjectsSQL, 2},
		{"cli versions", adminStatsCLIVersionsSQL, 0},
	}

	for _, tc := range cases {
		if got := maxSQLPlaceholder(tc.sql); got != tc.want {
			t.Errorf("%s: highest placeholder is $%d, want $%d", tc.name, got, tc.want)
		}
	}
}

func maxSQLPlaceholder(sql string) int {
	matches := regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(sql, -1)
	max := 0
	for _, match := range matches {
		n, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		if n > max {
			max = n
		}
	}
	return max
}
