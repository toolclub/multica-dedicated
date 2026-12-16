package fsjail

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanSyntax(t *testing.T) {
	got, err := CleanSyntax("  /Users/dev/project/../project  ")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/Users/dev/project" {
		t.Fatalf("cleaned = %q", got)
	}
	for _, path := range []string{"", "relative/path", "/", "/tmp/../..", "C:\\Users\\dev"} {
		if _, err := CleanSyntax(path); err == nil {
			t.Fatalf("CleanSyntax(%q) succeeded", path)
		}
	}
}

func TestWithin(t *testing.T) {
	if !Within("/work/app", "/work/app") {
		t.Fatal("root itself must be inside")
	}
	if !Within("/work/app/src", "/work/app") {
		t.Fatal("child must be inside")
	}
	if Within("/work/application", "/work/app") {
		t.Fatal("prefix lookalike must be outside")
	}
	if Within("/etc/passwd", "/work/app") {
		t.Fatal("unrelated path must be outside")
	}
}

func TestResolveFollowsDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(link)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Resolve(symlink) = %q, want %q", got, want)
	}
	if _, err := Resolve(filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing path succeeded")
	}
}

func TestExistingCLIStateKeepsOnlyRealConfig(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirs, files := existingCLIState(home)
	if !containsPath(dirs, filepath.Join(home, ".claude")) {
		t.Fatalf("dirs = %v", dirs)
	}
	if !containsPath(files, filepath.Join(home, ".claude.json")) {
		t.Fatalf("files = %v", files)
	}
	if containsPath(dirs, filepath.Join(home, ".codex")) {
		t.Fatal("missing codex dir was allowed")
	}
}

func containsPath(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

func TestExistingToolPathsKeepsOnlyRealDirectories(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{".nvm", ".m2"} {
		if err := os.Mkdir(filepath.Join(home, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".cargo"), []byte("not-a-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	readOnly, writable := existingToolPaths(home)
	if !containsPath(readOnly, filepath.Join(home, ".nvm")) {
		t.Fatalf("readOnly = %v", readOnly)
	}
	if containsPath(readOnly, filepath.Join(home, ".pyenv")) {
		t.Fatal("missing pyenv was allowed")
	}
	if containsPath(readOnly, filepath.Join(home, ".cargo")) {
		t.Fatal("file named .cargo was allowed")
	}
	if !containsPath(writable, filepath.Join(home, ".m2")) {
		t.Fatalf("writable = %v", writable)
	}
	if containsPath(writable, filepath.Join(home, ".gradle")) {
		t.Fatal("missing gradle was allowed")
	}
}

func TestLandlockFileAccessDropsDirectoryBits(t *testing.T) {
	const readDir uint64 = 1 << 3
	handled := landlockExecute | landlockWriteFile | landlockReadFile | readDir | landlockTruncate
	got := landlockAccessForKind(handled, false)
	if got&readDir != 0 {
		t.Fatalf("directory bit survived: %#x", got)
	}
	if got != (landlockExecute | landlockWriteFile | landlockReadFile | landlockTruncate) {
		t.Fatalf("file access = %#x", got)
	}
	if landlockAccessForKind(handled, true) != handled {
		t.Fatal("directory access was narrowed")
	}
}

func TestLinuxBuiltinPaths(t *testing.T) {
	included, writable := linuxBuiltinAccess("/usr/local")
	if !included || writable {
		t.Fatalf("/usr/local included=%v writable=%v", included, writable)
	}
	included, writable = linuxBuiltinAccess("/proc")
	if !included || writable {
		t.Fatalf("/proc included=%v writable=%v", included, writable)
	}
	included, writable = linuxBuiltinAccess("/tmp")
	if !included || !writable {
		t.Fatalf("/tmp included=%v writable=%v", included, writable)
	}
	if included, _ := linuxBuiltinAccess("/home"); included {
		t.Fatal("/home is a builtin allow")
	}
	for _, path := range linuxBuiltinPaths() {
		included, _ := linuxBuiltinAccess(path)
		if !included {
			t.Fatalf("builtin path %s has no access", path)
		}
	}
}

func TestInstallPrefixDoesNotWidenHome(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(home, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(binDir, "tool")
	if err := os.WriteFile(tool, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := installPrefix(tool, home); got != binDir {
		t.Fatalf("~/bin prefix = %q, want %q", got, binDir)
	}

	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	localTool := filepath.Join(localBin, "opencode")
	if err := os.WriteFile(localTool, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := installPrefix(localTool, home); got != localBin {
		t.Fatalf("~/.local/bin prefix = %q, want %q", got, localBin)
	}

	versionDir := filepath.Join(home, ".local", "share", "claude", "versions")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	versioned := filepath.Join(versionDir, "2.1.285")
	if err := os.WriteFile(versioned, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(localBin, "claude")
	if err := os.Symlink(versioned, link); err != nil {
		t.Fatal(err)
	}
	if got := installPrefix(link, home); got != versionDir {
		t.Fatalf("versioned symlink prefix = %q, want %q", got, versionDir)
	}

	top := filepath.Join(home, "claude")
	if err := os.WriteFile(top, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := installPrefix(top, home); got != "" {
		t.Fatalf("binary in home prefix = %q", got)
	}
	if got := installPrefix("/opt/homebrew/bin/codex", home); got != "/opt/homebrew" {
		t.Fatalf("homebrew prefix = %q", got)
	}
}

func TestInstallPrefixDoesNotAllowFilesystemRoot(t *testing.T) {
	if got := InstallPrefix("/bin/cat"); got != "/bin" && got != "" {
		// /bin's parent is /. That must not become an allow rule.
		if got == "/" {
			t.Fatalf("prefix = %q", got)
		}
	}
	if InstallPrefix("/bin/cat") == "/" {
		t.Fatal("prefix escaped to /")
	}
	if got := InstallPrefix("/opt/homebrew/bin/codex"); got != "/opt/homebrew" {
		t.Fatalf("prefix = %q", got)
	}
}
