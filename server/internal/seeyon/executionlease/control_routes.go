// Package executionlease holds Seeyon execution-control route policy.
package executionlease

import (
	"net/http"
	"strings"
)

// IsTaskSupplementRoute recognizes only the existing current-run delivery
// endpoints. The caller must still verify the task, dispatch and LDAP epoch.
func IsTaskSupplementRoute(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	parts := strings.Split(path, "/")
	if len(parts) < 7 || parts[0] != "" || parts[1] != "api" || parts[2] != "daemon" || parts[3] != "tasks" || parts[4] == "" || parts[5] != "supplements" {
		return false
	}
	return len(parts) == 7 && parts[6] == "claim" ||
		len(parts) == 8 && parts[6] != "" && parts[7] == "ack"
}
