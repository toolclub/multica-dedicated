//go:build windows

package agent

import (
	"path/filepath"
	"strings"
)

// NativeConnectorInvocation uses the existing stdin-preserving npm launcher path.
// Connector arguments contain flags and file paths; protocol payloads use stdin.
func NativeConnectorInvocation(executable string, args []string) (string, []string) {
	name := strings.TrimSuffix(filepath.Base(executable), filepath.Ext(executable))
	if path, rewritten, ok := rewriteCmdToPS1Command(name, executable, args, nil); ok {
		return path, rewritten
	}
	return executable, args
}
