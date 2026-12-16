package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/confinedworkdir/fsjail"
)

func TestConfinedLaunchFailureNeverRunsOriginalCommand(t *testing.T) {
	if err := fsjail.Supported(); err != nil {
		t.Skip(err)
	}
	base := t.TempDir()
	marker := filepath.Join(base, "must-not-run")
	command := NewCommand("/bin/sh", nil)
	command.Jail = &fsjail.Spec{Root: filepath.Join(base, "missing")}
	cmd := command.exec(context.Background(), "-c", `printf ESCAPED > "$1"`, "sh", marker)
	if err := runOwned(cmd, nil); err == nil {
		t.Fatal("invalid jail did not fail")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("original command ran outside jail: %v", err)
	}
}
