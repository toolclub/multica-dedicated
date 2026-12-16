package daemon

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestConfinedWorkdirBlockAbsentUnlessConfigured(t *testing.T) {
	if buildConfinedWorkdirBlock("") != "" {
		t.Fatal("empty root produced a prompt block")
	}
	got := buildConfinedWorkdirBlock("/work/app")
	if !strings.Contains(got, "Confined working directory") || !strings.Contains(got, "/work/app") {
		t.Fatalf("block = %q", got)
	}
}

func TestConfinementRejectedHidesPath(t *testing.T) {
	secret := "/Users/owner/secret-project"
	err := confinementRejected(fmt.Errorf("限定目录 %q 不存在: %w", secret, os.ErrNotExist))
	if err == nil {
		t.Fatal("nil error")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "不存在") {
		t.Fatalf("public error leaked the path: %q", err.Error())
	}
	if confinementRejected(nil) != nil {
		t.Fatal("nil cause became an error")
	}
}
