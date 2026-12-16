package agentmemory

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMemoryLargeSavedContentAndMandatoryReferences(t *testing.T) {
	b := memoryBundle()
	b.Entries = nil
	for i := 0; i < 17; i++ {
		e := Entry{ID: uuid.NewString(), Kind: "experience", Title: strings.Repeat("😀", 160), Summary: strings.Repeat("😀", 600), Content: strings.Repeat("x", MaxContentBytes), Scope: "listing", LoadMode: "on_demand"}
		e.Checksum = Digest(e.Content)
		b.Entries = append(b.Entries, e)
	}
	b.Seal()
	if err := Validate(b, b.WorkspaceID, b.AgentID, b.TaskID); err != nil {
		t.Fatalf("individually valid saved entries rejected: %v", err)
	}
	b.Entries[0].Kind = "rule"
	b.Entries[0].Selected = true
	b.Entries[0].RequiredRead = true
	b.Seal()
	if err := Validate(b, b.WorkspaceID, b.AgentID, b.TaskID); err != nil {
		t.Fatal(err)
	}
	text := Instructions(b, "/workspace/memory")
	if !strings.Contains(text, "mandatory guidance") || strings.Contains(text, strings.Repeat("x", 100)) {
		t.Fatal("required long rule was optional or inlined")
	}
}
func TestMemoryContentChecksumAndPreviousWireFormat(t *testing.T) {
	b := memoryBundle()
	first := b.ContentChecksum
	wire := b.Checksum
	b.TaskID = uuid.NewString()
	b.CapturedAt = time.Now().Add(time.Hour).Format(time.RFC3339Nano)
	b.Root = "/another"
	b.Seal()
	if b.ContentChecksum != first || b.Checksum == wire {
		t.Fatal("content digest depends on task/time/root")
	}
	b.Entries[0], b.Entries[1] = b.Entries[1], b.Entries[0]
	b.Seal()
	if b.ContentChecksum != first {
		t.Fatal("ordering changed guidance digest")
	}
	// These are precisely the old fields; omitted additions must not change its wire digest.
	raw := `{"captured_at":"2026-11-10T00:00:00Z","format":"multica.agent-memory/v1","agent_id":"00000000-0000-4000-8000-000000000001","task_id":"00000000-0000-4000-8000-000000000002","workspace_id":"00000000-0000-4000-8000-000000000003","entries":[],"checksum":""}`
	var old Bundle
	if err := json.Unmarshal([]byte(raw), &old); err != nil {
		t.Fatal(err)
	}
	old.Checksum = Digest(raw)
	if !old.ValidDigest() {
		t.Fatal("pre-upgrade v1 digest rejected")
	}
	if err := Validate(old, old.WorkspaceID, old.AgentID, old.TaskID); err != nil {
		t.Fatal(err)
	}
	b.Entries[0].Title = "changed"
	b.Seal()
	if b.ContentChecksum == first {
		t.Fatal("edited guidance did not change content digest")
	}
}
func TestMemorySameTaskRepairKeepsEditedSnapshot(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	first, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	p := filepath.Join(filepath.Dir(first.IndexPath), entryPath(b.Entries[0]))
	if err := os.WriteFile(p, []byte("local notes"), 0600); err != nil {
		t.Fatal(err)
	}
	next, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Release()
	if !strings.Contains(next.IndexPath, string(filepath.Separator)+"generations"+string(filepath.Separator)) || len(next.Warnings) == 0 {
		t.Fatal("repair generation missing")
	}
	if data, _ := os.ReadFile(p); string(data) != "local notes" {
		t.Fatal("local edit overwritten")
	}
	again, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Release()
	if again.IndexPath != next.IndexPath {
		t.Fatal("unchanged repair was not reused")
	}
}
func TestMemoryStaleDirectoryLockDoesNotBlock(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	p := filepath.Join(root, memoryRoot, b.AgentID, ".sync-lock")
	if err := os.MkdirAll(p, 0700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-24 * time.Hour)
	_ = os.Chtimes(p, old, old)
	d, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	d.Release()
}
func TestMemoryLockHelper(t *testing.T) {
	root := os.Getenv("MULTICA_MEMORY_LOCK_TEST")
	if root == "" {
		return
	}
	f, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	unlock, err := lock(context.Background(), f, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	os.Stdout.WriteString("READY\n")
	for {
		time.Sleep(time.Hour)
	}
}
func TestMemoryProcessDeathReleasesLock(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMemoryLockHelper$")
	cmd.Env = append(os.Environ(), "MULTICA_MEMORY_LOCK_TEST="+root)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	ready := make(chan bool, 1)
	go func() { scanner := bufio.NewScanner(stdout); ready <- scanner.Scan() && scanner.Text() == "READY" }()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("child did not acquire lock")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lock helper timeout")
	}
	f, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := lock(ctx, f, "."); err == nil {
		t.Fatal("concurrent writer admitted")
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	unlock, err := lock(context.Background(), f, ".")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
func TestMemoryGitAddDoesNotStagePrivateData(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s %v", out, err)
	}
	nested := filepath.Join(root, "project")
	_ = os.Mkdir(nested, 0700)
	b := memoryBundle()
	d, err := Materialize(context.Background(), nested, b)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release()
	if out, err := exec.Command("git", "-C", root, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add: %s %v", out, err)
	}
	out, err := exec.Command("git", "-C", root, "ls-files").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "memory") {
		t.Fatalf("private memory staged: %s", out)
	}
	if out, err := exec.Command("git", "-C", root, "add", "-f", filepath.Join(nested, memoryRoot, b.AgentID, "manifest.json")).CombinedOutput(); err != nil {
		t.Fatalf("fixture tracking: %s %v", out, err)
	}
	b.TaskID = uuid.NewString()
	b.Seal()
	if _, err := Materialize(context.Background(), nested, b); err == nil || !strings.Contains(err.Error(), "already_tracked") {
		t.Fatalf("tracked private memory silently rewritten: %v", err)
	}
}
func TestMemoryRetentionPreservesActiveAndEditedSnapshots(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	active, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Release()
	b.TaskID = uuid.NewString()
	b.Seal()
	edited, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	edited.Release()
	p := filepath.Join(filepath.Dir(edited.IndexPath), entryPath(b.Entries[0]))
	_ = os.WriteFile(p, []byte("USER EDIT"), 0600)
	for i := 0; i < 20; i++ {
		b.TaskID = uuid.NewString()
		b.CapturedAt = time.Now().UTC().Format(time.RFC3339Nano)
		b.Seal()
		d, err := Materialize(context.Background(), root, b)
		if err != nil {
			t.Fatal(err)
		}
		d.Release()
	}
	if _, err := os.Stat(active.IndexPath); err != nil {
		t.Fatal("active snapshot was collected")
	}
	if data, _ := os.ReadFile(p); string(data) != "USER EDIT" {
		t.Fatal("edited snapshot was collected")
	}
	dirs, err := os.ReadDir(filepath.Join(root, memoryRoot, b.AgentID, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) > retainedSnapshots+2 {
		t.Fatalf("unbounded untouched snapshots: %d", len(dirs))
	}
}
func TestMemoryPendingCleanupPreservesUnknownFiles(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	base := filepath.Join(root, memoryRoot, b.AgentID, "runs")
	files, m := SnapshotFiles(b)
	raw, _ := json.Marshal(m)
	pending := filepath.Join(base, ".pending-"+uuid.NewString())
	_ = os.MkdirAll(pending, 0700)
	_ = os.WriteFile(filepath.Join(pending, "manifest.json"), raw, 0600)
	_ = os.WriteFile(filepath.Join(pending, "index.md"), []byte(files["index.md"]), 0600)
	unknown := filepath.Join(base, ".pending-"+uuid.NewString())
	_ = os.MkdirAll(unknown, 0700)
	_ = os.WriteFile(filepath.Join(unknown, "manifest.json"), raw, 0600)
	_ = os.WriteFile(filepath.Join(unknown, "user-notes.md"), []byte("keep"), 0600)
	d, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	d.Release()
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("owned partial stage not cleaned")
	}
	if data, _ := os.ReadFile(filepath.Join(unknown, "user-notes.md")); string(data) != "keep" {
		t.Fatal("unknown staging data deleted")
	}
}

func TestMemoryOversizedAndDirectoryEditsRecoverWithoutLosingData(t *testing.T) {
	for _, kind := range []string{"oversized", "directory", "manifest-directory"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			b := memoryBundle()
			first, err := Materialize(context.Background(), root, b)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Release()
			p := filepath.Join(filepath.Dir(first.IndexPath), entryPath(b.Entries[0]))
			if kind == "manifest-directory" {
				p = filepath.Join(root, memoryRoot, b.AgentID, "manifest.json")
			}
			if kind == "oversized" {
				_ = os.WriteFile(p, []byte(strings.Repeat("x", MaxBundleBytes+1)), 0600)
			} else {
				_ = os.Remove(p)
				_ = os.Mkdir(p, 0700)
				_ = os.WriteFile(filepath.Join(p, "user.txt"), []byte("preserve"), 0600)
			}
			b.TaskID = uuid.NewString()
			b.CapturedAt = time.Now().Add(time.Second).Format(time.RFC3339Nano)
			b.Seal()
			next, err := Materialize(context.Background(), root, b)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			if kind == "manifest-directory" {
				matches, _ := filepath.Glob(filepath.Join(root, memoryRoot, b.AgentID, ".manifest-preserved-*", "user.txt"))
				if len(matches) != 1 {
					t.Fatal("manifest directory data lost")
				}
			} else if _, err := os.Stat(p); err != nil {
				t.Fatal("edited file removed")
			}
		})
	}
}

func TestLibrarySyncCannotBeRegressedByTaskSnapshot(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	b.Entries[0].Content = "library source"
	b.Entries[0].Checksum = Digest(b.Entries[0].Content)
	b.Seal()
	permits := 0
	d, err := MaterializeLibrary(context.Background(), root, b, func(context.Context) error { permits++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	d.Release()
	if permits != 2 {
		t.Fatalf("authorization not rechecked at publication: %d", permits)
	}
	currentPath := filepath.Join(root, ".agents/multica/memory", b.AgentID, "library/manifest.json")
	before, err := os.ReadFile(currentPath)
	if err != nil {
		t.Fatal(err)
	}
	old := b
	old.TaskID = uuid.NewString()
	old.CapturedAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	old.Entries = append([]Entry(nil), b.Entries...)
	old.Entries[0].Content = "old in flight rule"
	old.Entries[0].Checksum = Digest(old.Entries[0].Content)
	old.Seal()
	task, err := Materialize(context.Background(), root, old)
	if err != nil {
		t.Fatal(err)
	}
	task.Release()
	after, err := os.ReadFile(currentPath)
	if err != nil || string(before) != string(after) {
		t.Fatal("task replaced synchronized library")
	}
	if _, err = MaterializeLibrary(context.Background(), root, old, nil); err == nil {
		t.Fatal("stale library request incorrectly confirmed current")
	}
}

func TestFailedFirstLibrarySyncPreservesStandaloneCurrent(t *testing.T) {
	for _, failure := range []string{"first authorization", "publication authorization", "snapshot write"} {
		t.Run(failure, func(t *testing.T) {
			root := t.TempDir()
			ctx := context.Background()
			b := memoryBundle()
			task, err := Materialize(ctx, root, b)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(task.Release)
			base := filepath.Join(root, memoryRoot, b.AgentID)
			current := filepath.Join(base, "manifest.json")
			before, err := os.ReadFile(current)
			if err != nil {
				t.Fatal(err)
			}
			library := filepath.Join(base, "library")
			b.TaskID = uuid.NewString()
			b.Seal()
			calls := 0
			_, err = MaterializeLibrary(ctx, root, b, func(context.Context) error {
				calls++
				if _, err := os.Lstat(library); !os.IsNotExist(err) {
					t.Errorf("library became visible before approval: %v", err)
				}
				switch {
				case failure == "first authorization", failure == "publication authorization" && calls == 2:
					return errors.New("authorization denied")
				case failure == "snapshot write":
					stages, err := filepath.Glob(filepath.Join(base, ".library-pending-*"))
					if err != nil || len(stages) != 1 {
						t.Fatalf("expected one staging directory, got %v: %v", stages, err)
					}
					if err = os.WriteFile(filepath.Join(stages[0], "runs"), []byte("blocked"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			})
			if err == nil {
				t.Fatal("expected first sync failure")
			}
			if _, err := os.Lstat(library); !os.IsNotExist(err) {
				t.Fatalf("failed operation left a visible library: %v", err)
			}
			if stages, _ := filepath.Glob(filepath.Join(base, ".library-pending-*")); len(stages) > 0 {
				t.Fatalf("failed operation left staging directories: %v", stages)
			}
			if after, err := os.ReadFile(current); err != nil || string(after) != string(before) {
				t.Fatalf("failed operation changed default current: %v", err)
			}
			retry, err := MaterializeLibrary(ctx, root, b, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(retry.Release)
			if _, err := os.Stat(retry.IndexPath); err != nil || filepath.Dir(filepath.Dir(filepath.Dir(retry.IndexPath))) != library {
				t.Fatalf("retry did not return the published index: %s, %v", retry.IndexPath, err)
			}
			if _, err := os.Stat(filepath.Join(library, "manifest.json")); err != nil {
				t.Fatalf("retry did not publish the current pointer: %v", err)
			}
		})
	}
}

func TestLibrarySyncRecoversLegacyUnpublishedDirectory(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	base := filepath.Join(root, memoryRoot, b.AgentID, "library")
	if err := os.MkdirAll(filepath.Join(base, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, ".sync.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	d, err := MaterializeLibrary(context.Background(), root, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	fs, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	m, err := readManifest(fs, ".")
	if err != nil || m.Checksum != b.Checksum {
		t.Fatalf("authorized retry did not repair the legacy directory: %v", err)
	}
	if err = verifyFiles(fs, ".", m); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentFirstLibrarySyncKeepsNewestCapture(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	latest := memoryBundle()
	old := latest
	old.TaskID = uuid.NewString()
	old.CapturedAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	old.Seal()
	beforePublish := make(chan struct{})
	publish := make(chan struct{})
	newResult := make(chan error, 1)
	oldResult := make(chan error, 1)
	go func() {
		calls := 0
		d, err := MaterializeLibrary(ctx, root, latest, func(context.Context) error {
			calls++
			if calls == 2 {
				close(beforePublish)
				select {
				case <-publish:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
		if err == nil {
			d.Release()
		}
		newResult <- err
	}()
	select {
	case <-beforePublish:
	case err := <-newResult:
		t.Fatalf("latest sync exited before authorization gate: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() {
		d, err := MaterializeLibrary(ctx, root, old, nil)
		if err == nil {
			d.Release()
		}
		oldResult <- err
	}()
	close(publish)
	if err := <-newResult; err != nil {
		t.Fatal(err)
	}
	if err := <-oldResult; err == nil || err.Error() != "agent_memory_sync_superseded" {
		t.Fatalf("stale concurrent library sync result: %v", err)
	}
}

func TestLibrarySyncRetentionUsesAgentIdentity(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	var editedPath, activePath string
	var active Delivery
	for i := 0; i < 15; i++ {
		b.TaskID = uuid.NewString()
		b.CapturedAt = time.Now().UTC().Format(time.RFC3339Nano)
		b.Seal()
		d, err := MaterializeLibrary(context.Background(), root, b, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			editedPath = filepath.Join(filepath.Dir(d.IndexPath), "rules", b.Entries[0].ID+".md")
			if err = os.WriteFile(editedPath, []byte("owner edited"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if i == 1 {
			active = d
			activePath = d.IndexPath
		} else {
			d.Release()
		}
	}
	defer active.Release()
	if _, err := os.Stat(editedPath); err != nil {
		t.Fatal("modified library files removed")
	}
	if _, err := os.Stat(activePath); err != nil {
		t.Fatal("active library snapshot removed")
	}
	dirs, err := os.ReadDir(filepath.Join(root, ".agents/multica/memory", b.AgentID, "library/runs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) > retainedSnapshots+2 {
		t.Fatalf("library retention ignored Agent ID: %d", len(dirs))
	}
}

func TestLibrarySyncRejectsReplacedNamedWorkspace(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	b := memoryBundle()
	permits := 0
	_, err := MaterializeLibrary(context.Background(), root, b, func(context.Context) error {
		permits++
		if permits == 2 {
			if err := os.Rename(root, root+"-moved"); err != nil {
				return err
			}
			return os.Mkdir(root, 0700)
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "root_changed") {
		t.Fatalf("replaced path received success receipt: %v", err)
	}
	if _, err = os.Stat(filepath.Join(root, ".agents")); !os.IsNotExist(err) {
		t.Fatal("replacement directory was touched")
	}
}
