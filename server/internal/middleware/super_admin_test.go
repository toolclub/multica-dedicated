package middleware

import (
	"testing"
)

func TestEmailInSuperAdminAllowList(t *testing.T) {
	cases := []struct {
		name  string
		env   string
		email string
		want  bool
	}{
		{name: "empty env", env: "", email: "a@example.com", want: false},
		{name: "empty email", env: "a@example.com", email: "", want: false},
		{name: "exact match", env: "a@example.com", email: "a@example.com", want: true},
		{name: "case insensitive", env: "A@Example.com", email: "a@example.com", want: true},
		{name: "whitespace trimmed", env: " a@example.com , b@example.com ", email: "b@example.com", want: true},
		{name: "absent", env: "a@example.com,b@example.com", email: "c@example.com", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(SuperAdminEmailsEnv, tc.env)
			if got := emailInSuperAdminAllowList(tc.email); got != tc.want {
				t.Fatalf("emailInSuperAdminAllowList(%q) with %s=%q = %v, want %v", tc.email, SuperAdminEmailsEnv, tc.env, got, tc.want)
			}
		})
	}
}
