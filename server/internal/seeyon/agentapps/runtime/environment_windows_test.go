//go:build windows

package appsruntime

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeConnectorWindowsEnvironmentPreservesLookupAndIsolatesAccount(t *testing.T) {
	t.Setenv("Path", `C:\Synthetic Tools;C:\Windows\System32`)
	t.Setenv("SystemRoot", `C:\Windows`)
	t.Setenv("APPDATA", `C:\unrelated-profile\Roaming`)
	t.Setenv("LOCALAPPDATA", `C:\unrelated-profile\Local`)
	t.Setenv("USERPROFILE", `C:\unrelated-profile`)
	dir := t.TempDir()
	for name, environment := range map[string][]string{
		"claude":   claudeControlEnvironment(dir),
		"opencode": opencodeControlEnvironment(dir, "synthetic-local-password"),
	} {
		t.Run(name, func(t *testing.T) {
			values := make(map[string]string)
			for _, entry := range environment {
				key, value, _ := strings.Cut(entry, "=")
				values[strings.ToUpper(key)] = value
			}
			if values["PATH"] != `C:\Synthetic Tools;C:\Windows\System32` || values["SYSTEMROOT"] != `C:\Windows` {
				t.Fatal("Windows executable lookup environment was lost")
			}
			for _, key := range []string{"APPDATA", "LOCALAPPDATA", "USERPROFILE"} {
				relative, err := filepath.Rel(dir, values[key])
				if err != nil || values[key] == "" || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
					t.Fatalf("%s escaped the native account directory", key)
				}
			}
		})
	}
}
