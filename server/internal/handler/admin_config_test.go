package handler

import (
	"reflect"
	"testing"
)

// TestNormalizeConfigList pins the allow-list normalization: whitespace and
// case never change identity, a domain's leading "@" is stripped, and order is
// preserved so the console echoes back what the operator typed.
func TestNormalizeConfigList(t *testing.T) {
	cases := []struct {
		name     string
		input    []string
		isDomain bool
		want     []string
	}{
		{
			name:  "trims lowercases and drops empties",
			input: []string{"  Boss@X.com ", "", "   ", "ada@x.com"},
			want:  []string{"boss@x.com", "ada@x.com"},
		},
		{
			name:  "de-duplicates case-insensitively keeping first order",
			input: []string{"a@x.com", "A@X.com", "b@x.com"},
			want:  []string{"a@x.com", "b@x.com"},
		},
		{
			name:     "strips a leading @ from domains",
			input:    []string{"@Company.com", "team.com"},
			isDomain: true,
			want:     []string{"company.com", "team.com"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeConfigList(tc.input, tc.isDomain)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
