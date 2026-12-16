package taskidentity

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func fixtureIdentity(t *testing.T) Identity {
	return Identity{Token: "mat_test", ServerURL: "https://example.invalid", WorkspaceID: "workspace", AgentID: "agent", TaskID: "task", ConfigRoot: t.TempDir()}
}

func TestResolveAndRevoke(t *testing.T) {
	root := privateTestRoot(t)
	id := fixtureIdentity(t)
	pid := os.Getpid()
	read := func(n int) (process, error) {
		if n == pid {
			return process{pid, 1, 100}, nil
		}
		return process{n, pid, 101}, nil
	}
	r, err := register(root, id, read)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolve(root, pid+1, read)
	if err != nil || got == nil || *got != id {
		t.Fatalf("resolve = %v, %v", got, err)
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = resolve(root, pid+1, read)
	if got != nil || err == nil {
		t.Fatalf("revoked resolve = %v, %v", got, err)
	}
	data, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), id.Token) {
		t.Fatal("tombstone contains token")
	}
}

func TestResolveHumanAndPIDReuse(t *testing.T) {
	root := privateTestRoot(t)
	p := process{42, 1, 200}
	read := func(int) (process, error) { return p, nil }
	got, err := resolve(root, 42, read)
	if got != nil || err != nil {
		t.Fatalf("human = %v, %v", got, err)
	}
	if err = writeAtomic(filepath.Join(root, "42.json"), record{PID: 42, Birth: 100, CredentialPath: "unused"}); err != nil {
		t.Fatal(err)
	}
	got, err = resolve(root, 42, read)
	if got != nil || err != nil {
		t.Fatalf("reused PID = %v, %v", got, err)
	}
}

func TestResolveUncertaintyFailsClosed(t *testing.T) {
	for _, test := range []string{"inspect", "corrupt", "revoked", "cycle", "changed"} {
		t.Run(test, func(t *testing.T) {
			root := privateTestRoot(t)
			calls := 0
			read := func(n int) (process, error) {
				calls++
				switch test {
				case "inspect":
					return process{}, errors.New("denied")
				case "cycle":
					return process{n, n, 100}, nil
				case "changed":
					return process{n, 1, uint64(calls)}, nil
				}
				return process{n, 1, 100}, nil
			}
			path := filepath.Join(root, "42.json")
			if test == "corrupt" {
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if test == "revoked" {
				if err := writeAtomic(path, record{PID: 42, Birth: 100}); err != nil {
					t.Fatal(err)
				}
			}
			got, err := resolve(root, 42, read)
			if got != nil || err == nil {
				t.Fatalf("resolve = %v, %v", got, err)
			}
		})
	}
}

func TestRegisterRejectsIncompleteCredentials(t *testing.T) {
	id := fixtureIdentity(t)
	id.Token = "pat_user"
	_, err := register(t.TempDir(), id, readProcess)
	if err == nil {
		t.Fatal("accepted user token")
	}
}

func TestReadCurrentProcess(t *testing.T) {
	p, err := readProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if p.PID != os.Getpid() || p.Birth == 0 {
		t.Fatalf("process = %+v", p)
	}
}

func TestRegistryRootDoesNotTrustHome(t *testing.T) {
	before, err := registryRoot()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	after, err := registryRoot()
	if err != nil || before != after {
		t.Fatalf("root changed: %q to %q: %v", before, after, err)
	}
}

func TestRegistrationPermissions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "registry")
	id := fixtureIdentity(t)
	r, err := register(root, id, readProcess)
	if err != nil {
		t.Fatal(err)
	}
	s, err := os.Stat(filepath.Join(root, strconv.Itoa(os.Getpid())+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && s.Mode().Perm() != 0600 {
		t.Fatalf("mode = %v", s.Mode())
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
}

func privateTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := securePath(root, true); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestCredentialsStayOutsideRegistry(t *testing.T) {
	root := privateTestRoot(t)
	id := fixtureIdentity(t)
	r, err := register(root, id, readProcess)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), id.Token) {
		t.Fatal("registry contains token")
	}
	if !strings.HasPrefix(r.record.CredentialPath, id.ConfigRoot+string(os.PathSeparator)) {
		t.Fatal("credentials outside task root")
	}
	if err = os.Remove(r.record.CredentialPath); err != nil {
		t.Fatal(err)
	}
	got, err := resolve(root, os.Getpid(), readProcess)
	if got != nil || err == nil {
		t.Fatalf("missing credentials = %v, %v", got, err)
	}
}

func TestDuplicateRegistrationAndOldClose(t *testing.T) {
	root := privateTestRoot(t)
	id := fixtureIdentity(t)
	r, err := register(root, id, readProcess)
	if err != nil {
		t.Fatal(err)
	}
	other := id
	other.TaskID = "different-task"
	if _, err = register(root, other, readProcess); err == nil {
		t.Fatal("overwrote an active registration")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := register(root, other, readProcess)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := resolve(root, os.Getpid(), readProcess)
	if err != nil || got == nil || got.TaskID != other.TaskID {
		t.Fatalf("old Close revoked new task: %v, %v", got, err)
	}
}

func TestCloseRemovesCredentialsWhenRegistryLocked(t *testing.T) {
	root := privateTestRoot(t)
	r, err := register(root, fixtureIdentity(t), readProcess)
	if err != nil {
		t.Fatal(err)
	}
	credential := r.record.CredentialPath
	unlock, err := lockPID(root, os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err = r.Close(); err == nil {
		t.Fatal("expected busy registry error")
	}
	if _, err = os.Stat(credential); !os.IsNotExist(err) {
		t.Fatalf("credentials survived failure: %v", err)
	}
}

func TestOversizedRegistrationFailsClosed(t *testing.T) {
	root := privateTestRoot(t)
	path := filepath.Join(root, strconv.Itoa(os.Getpid())+".json")
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", 65537)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := securePath(path, false); err != nil {
		t.Fatal(err)
	}
	got, err := resolve(root, os.Getpid(), readProcess)
	if got != nil || err == nil {
		t.Fatalf("oversized file: %v, %v", got, err)
	}
}

func TestPrepareRejectsPartialIdentity(t *testing.T) {
	id, root, err := Prepare(nil)
	if id != nil || root != "" || err != nil {
		t.Fatalf("probe = %v, %q, %v", id, root, err)
	}
	for _, key := range []string{"MULTICA_TASK_ID", "MULTICA_AGENT_ID", "MULTICA_TOKEN", "MULTICA_SERVER_URL", "MULTICA_WORKSPACE_ID", "MULTICA_TASK_CONFIG_ROOT"} {
		t.Run(key, func(t *testing.T) {
			id, root, err := Prepare(map[string]string{key: "present"})
			if id != nil || root != "" || err == nil {
				t.Fatalf("partial identity = %v, %q, %v", id, root, err)
			}
		})
	}
}

func TestLiveAncestryEndsAtExitedOrReusedParent(t *testing.T) {
	for _, kind := range []string{"missing-parent", "reused-parent", "permission-denied", "missing-self"} {
		t.Run(kind, func(t *testing.T) {
			root := privateTestRoot(t)
			read := func(pid int) (process, error) {
				if kind == "missing-self" {
					return process{}, os.ErrNotExist
				}
				if pid == 42 {
					return process{42, 43, 100}, nil
				}
				switch kind {
				case "missing-parent":
					return process{}, os.ErrNotExist
				case "permission-denied":
					return process{}, os.ErrPermission
				default:
					return process{43, 1, 200}, nil
				}
			}
			got, err := resolve(root, 42, read)
			wantErr := kind == "permission-denied" || kind == "missing-self"
			if got != nil || (err != nil) != wantErr {
				t.Fatalf("resolve = %v, %v; want error %v", got, err, wantErr)
			}
		})
	}
}
