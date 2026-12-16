package main

import (
	"strings"
	"testing"
)

func TestParseMRIID(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"7", 7, true}, {"!12", 12, true}, {"0", 0, false}, {"abc", 0, false}, {"-3", 0, false},
	}
	for _, c := range cases {
		got, err := parseMRIID(c.in)
		if c.ok && (err != nil || got != c.want) {
			t.Errorf("parseMRIID(%q) = %d, %v; want %d", c.in, got, err, c.want)
		}
		if !c.ok && err == nil {
			t.Errorf("parseMRIID(%q) accepted", c.in)
		}
	}
}

// Outside a task the command refuses with the context explanation instead of
// dialing the server.
func TestMRRequiresTaskContext(t *testing.T) {
	t.Setenv("MULTICA_TASK_ID", "")
	err := mrCreateCmd.RunE(mrCreateCmd, []string{"g/r", "feat", "main", "T"})
	if err == nil || !strings.Contains(err.Error(), "inside a running agent task") {
		t.Fatalf("err = %v, want task-context refusal", err)
	}
}
