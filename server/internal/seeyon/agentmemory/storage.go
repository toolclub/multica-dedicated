package agentmemory

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const retainedSnapshots = 10
const memoryRoot = ".agents/multica/memory"

func readDirectory(root *os.Root, p string) ([]fs.DirEntry, error) {
	f, err := root.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}
func openLock(root *os.Root, p string) (*os.File, error) {
	if info, err := root.Lstat(p); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("agent_memory_unsafe_path")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := root.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	before, err := root.Lstat(p)
	if err != nil {
		f.Close()
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !before.Mode().IsRegular() || !os.SameFile(before, opened) || !singleLink(f, opened) {
		f.Close()
		return nil, errors.New("agent_memory_unsafe_path")
	}
	return f, nil
}
func acquire(ctx context.Context, root *os.Root, p string, shared bool) (func(), error) {
	f, err := openLock(root, p)
	if err != nil {
		return nil, err
	}
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, err := tryFileLock(f, shared)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			var once sync.Once
			return func() { once.Do(func() { unlockFile(f); _ = f.Close() }) }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-timeout.C:
			f.Close()
			return nil, errors.New("agent_memory_sync_locked")
		case <-ticker.C:
		}
	}
}
func lock(ctx context.Context, root *os.Root, base string) (func(), error) {
	// Old directory locks are inert; the kernel releases this lock after a crash.
	return acquire(ctx, root, path.Join(base, ".sync.lock"), false)
}
func holdSnapshot(ctx context.Context, root *os.Root, snapshot string) (func(), error) {
	unlock, err := acquire(ctx, root, path.Join(snapshot, ".active.lock"), true)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(done); unlock() }) }
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				release()
			case <-done:
			}
		}()
	}
	return release, nil
}
func gitEnv() []string {
	result := []string{}
	for _, s := range os.Environ() {
		name, _, _ := strings.Cut(s, "=")
		if strings.HasPrefix(name, "GIT_") {
			continue
		}
		result = append(result, s)
	}
	return append(result, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_OPTIONAL_LOCKS=0")
}
func protectMemoryFromGit(ctx context.Context, directory string, root *os.Root) error {
	command := exec.CommandContext(ctx, "git", "-C", directory, "rev-parse", "--show-toplevel")
	command.Env = gitEnv()
	output, err := command.Output()
	if err != nil {
		// A detected repository with an unavailable Git check cannot safely receive private data.
		for current := directory; ; current = filepath.Dir(current) {
			if _, probe := os.Lstat(filepath.Join(current, ".git")); probe == nil {
				return errors.New("agent_memory_git_check_failed")
			} else if !errors.Is(probe, os.ErrNotExist) {
				return errors.New("agent_memory_git_check_failed")
			}
			if filepath.Dir(current) == current {
				break
			}
		}
	}
	if err == nil {
		top := strings.TrimSpace(string(output))
		resolved, err := filepath.EvalSymlinks(directory)
		if err != nil {
			return err
		}
		target, err := filepath.Rel(top, filepath.Join(resolved, filepath.FromSlash(memoryRoot)))
		if err != nil {
			return err
		}
		tracked := exec.CommandContext(ctx, "git", "-C", top, "ls-files", "-z", "--", filepath.ToSlash(target))
		tracked.Env = gitEnv()
		data, err := tracked.Output()
		if err != nil {
			return errors.New("agent_memory_git_check_failed")
		}
		if len(data) > 0 {
			return errors.New("agent_memory_files_already_tracked")
		}
	}
	if err := mkdirSafe(root, memoryRoot); err != nil {
		return err
	}
	unlock, err := acquire(ctx, root, path.Join(memoryRoot, ".ignore.lock"), false)
	if err != nil {
		return err
	}
	defer unlock()
	p := path.Join(memoryRoot, ".gitignore")
	body, err := readSafe(root, p, 64*1024)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	block := "\n# Multica private Agent memory\n*\n"
	if strings.HasSuffix(string(body), block) {
		return nil
	}
	// Preserve local ignore instructions and append the owned private-data block.
	body = append(body, []byte(block)...)
	temp := path.Join(memoryRoot, ".gitignore-"+uuid.NewString())
	if err := writeExclusive(root, temp, body); err != nil {
		return err
	}
	defer root.Remove(temp)
	return root.Rename(temp, p)
}

type storedSnapshot struct {
	dir      string
	m        Manifest
	modified time.Time
}

func pruneSnapshots(root *os.Root, base, current, agentID string) []string {
	warnings := []string{}
	currentPointer := path.Join(base, current)
	if m, err := readManifest(root, base); err == nil && safeFile(m.IndexPath) {
		currentPointer = path.Join(base, path.Dir(m.IndexPath))
	}
	snapshots := []storedSnapshot{}
	runs := path.Join(base, "runs")
	var scan func(string, bool)
	scan = func(parent string, generations bool) {
		dirs, err := readDirectory(root, parent)
		if err != nil {
			return
		}
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			p := path.Join(parent, d.Name())
			if strings.HasPrefix(d.Name(), ".pending-") && validID(strings.TrimPrefix(d.Name(), ".pending-")) {
				m, err := readManifest(root, p)
				if err == nil && m.AgentID == agentID && ownedSnapshot(root, p, m, true) {
					if err := root.RemoveAll(p); err != nil {
						warnings = append(warnings, "agent_memory_cleanup_deferred")
					}
				}
				continue
			}
			if !validID(d.Name()) {
				continue
			}
			m, err := readManifest(root, p)
			if err == nil && m.AgentID == agentID {
				info, e := root.Lstat(path.Join(p, "manifest.json"))
				if e == nil {
					snapshots = append(snapshots, storedSnapshot{p, m, info.ModTime()})
				}
			}
			if !generations {
				scan(path.Join(p, "generations"), true)
			}
		}
	}
	scan(runs, false)
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].modified.After(snapshots[j].modified) })
	for index, s := range snapshots {
		if index < retainedSnapshots || s.dir == path.Join(base, current) || s.dir == currentPointer {
			continue
		}
		f, err := openLock(root, path.Join(s.dir, ".active.lock"))
		if err != nil {
			continue
		}
		ok, err := tryFileLock(f, false)
		if err != nil || !ok {
			f.Close()
			continue
		}
		safe := ownedSnapshot(root, s.dir, s.m, false)
		unlockFile(f)
		f.Close()
		if !safe {
			continue
		}
		// The global lock prevents new snapshot readers between this check and deletion.
		for p := range s.m.Files {
			if err := root.Remove(path.Join(s.dir, p)); err != nil && !errors.Is(err, os.ErrNotExist) {
				warnings = append(warnings, "agent_memory_cleanup_deferred")
			}
		}
		_ = root.Remove(path.Join(s.dir, "manifest.json"))
		_ = root.Remove(path.Join(s.dir, ".active.lock"))
		_ = root.Remove(path.Join(s.dir, "rules"))
		_ = root.Remove(path.Join(s.dir, "experiences"))
		_ = root.Remove(s.dir)
	}
	// Remove only empty containers left after collecting repair generations.
	if dirs, err := readDirectory(root, runs); err == nil {
		for _, entry := range dirs {
			if entry.IsDir() && validID(entry.Name()) {
				_ = root.Remove(path.Join(runs, entry.Name(), "generations"))
				_ = root.Remove(path.Join(runs, entry.Name()))
			}
		}
	}
	return warnings
}

// Edited, linked or unrecognized files are user data and are never collected.
func ownedSnapshot(root *os.Root, dir string, m Manifest, partial bool) bool {
	if !validID(m.AgentID) || !validID(m.TaskID) {
		return false
	}
	if len(m.Files) == 0 {
		return false
	}
	allowed := map[string]bool{"manifest.json": true, ".active.lock": true}
	if data, err := readSafe(root, path.Join(dir, ".active.lock"), 1); err == nil {
		if len(data) != 0 {
			return false
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	for p, sha := range m.Files {
		if !safeFile(p) || strings.HasPrefix(p, "runs/") {
			return false
		}
		allowed[p] = true
		data, err := readSafe(root, path.Join(dir, p), MaxBundleBytes)
		if partial && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || Digest(string(data)) != sha {
			return false
		}
	}
	var walk func(string, string) bool
	walk = func(p, relative string) bool {
		entries, err := readDirectory(root, p)
		if err != nil {
			return false
		}
		for _, entry := range entries {
			key := path.Join(relative, entry.Name())
			if entry.Type()&os.ModeSymlink != 0 {
				return false
			}
			if entry.IsDir() {
				if !partial && relative == "" && entry.Name() == "generations" {
					continue
				}
				if key != "rules" && key != "experiences" {
					return false
				}
				if !walk(path.Join(p, entry.Name()), key) {
					return false
				}
			} else if !allowed[key] {
				return false
			}
		}
		return true
	}
	return walk(dir, "")
}
