//go:build windows

package agent

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestNativeConnectorNpmLauncherPreservesControlInvocation(t *testing.T) {
	for _, name := range []string{"claude", "opencode", "codex"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			shim := filepath.Join(dir, name+".cmd")
			script := filepath.Join(dir, name+".ps1")
			writeFile(t, shim, "@echo off\r\n")
			writeFile(t, script, "# synthetic launcher\r\n")
			powershell := filepath.Join(dir, "powershell.exe")
			writeFile(t, powershell, "")
			stubPowerShell(t, powershell, true)
			args := []string{"--mcp-config", filepath.Join(dir, "account with spaces", "mcp.json")}
			program, actual := NativeConnectorInvocation(shim, args)
			expected := piPowerShellCommandArgs(script, args)
			if program != powershell || !reflect.DeepEqual(actual, expected) {
				t.Fatalf("unexpected connector invocation %q %#v", program, actual)
			}
		})
	}
}

func TestNativeConnectorExecutableDoesNotRequirePowerShell(t *testing.T) {
	stubPowerShell(t, "", false)
	executable := filepath.Join(t.TempDir(), "claude.exe")
	args := []string{"-p", "--input-format", "stream-json"}
	program, actual := NativeConnectorInvocation(executable, args)
	if program != executable || !reflect.DeepEqual(actual, args) {
		t.Fatalf("native executable was changed: %q %#v", program, actual)
	}
}
