// Package taskidentity binds task credentials to a live provider process ancestry.
// It prevents accidental user-profile fallback, not attacks by the same OS user
// or execution delegated outside the provider's process ancestry.
package taskidentity

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

type Identity struct {
	Token       string `json:"token"`
	ServerURL   string `json:"server_url"`
	WorkspaceID string `json:"workspace_id"`
	AgentID     string `json:"agent_id"`
	TaskID      string `json:"task_id"`
	ConfigRoot  string `json:"config_root"`
}

type process struct {
	PID, Parent int
	Birth       uint64
}

type record struct {
	PID            int    `json:"pid"`
	Birth          uint64 `json:"birth"`
	CredentialPath string `json:"credential_path,omitempty"`
	AgentID        string `json:"agent_id"`
	TaskID         string `json:"task_id"`
	ConfigRoot     string `json:"config_root"`
}

type Registration struct {
	mu     sync.Mutex
	closed bool
	path   string
	record record
}

func registryRoot() (string, error) {
	// Lookup the effective OS account; UserHomeDir trusts mutable HOME/USERPROFILE.
	home, err := accountHome()
	if err != nil {
		return "", err
	}
	if home == "" || !filepath.IsAbs(home) {
		return "", errors.New("task identity: OS account has no absolute home directory")
	}
	return filepath.Join(home, ".multica-task-identity"), nil
}

func validate(id Identity) error {
	if !strings.HasPrefix(id.Token, "mat_") || id.ServerURL == "" || id.WorkspaceID == "" || id.AgentID == "" || id.TaskID == "" || !filepath.IsAbs(id.ConfigRoot) {
		return errors.New("task identity: incomplete task credentials")
	}
	return nil
}

func Register(id Identity) (*Registration, error) {
	root, err := registryRoot()
	if err != nil {
		return nil, err
	}
	return registerPID(root, os.Getpid(), id, readProcess)
}

func register(root string, id Identity, read func(int) (process, error)) (*Registration, error) {
	return registerPID(root, os.Getpid(), id, read)
}

func RegisterProcess(pid int, id Identity) (*Registration, error) {
	root, err := registryRoot()
	if err != nil {
		return nil, err
	}
	return registerPID(root, pid, id, readProcess)
}

func registerPID(root string, pid int, id Identity, read func(int) (process, error)) (*Registration, error) {
	if err := validate(id); err != nil {
		return nil, err
	}
	if err := ensureRegistry(root); err != nil {
		return nil, err
	}
	unlock, err := lockPID(root, pid)
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, err := read(pid)
	if err != nil {
		return nil, fmt.Errorf("task identity: inspect launcher: %w", err)
	}
	if p.PID != pid || p.Birth == 0 {
		return nil, errors.New("task identity: invalid process identity")
	}
	path := filepath.Join(root, strconv.Itoa(p.PID)+".json")
	if existing, err := readLimited(path); err == nil {
		var old record
		if json.Unmarshal(existing, &old) != nil {
			return nil, errors.New("task identity: invalid existing registration")
		}
		if old.PID != p.PID {
			return nil, errors.New("task identity: existing registration PID mismatch")
		}
		if old.Birth == p.Birth && old.CredentialPath != "" {
			return nil, errors.New("task identity: process already registered to an active task")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	credentialDir := filepath.Join(id.ConfigRoot, "task-identity")
	if err := os.MkdirAll(credentialDir, 0700); err != nil {
		return nil, err
	}
	if err := securePath(credentialDir, true); err != nil {
		return nil, err
	}
	if err := checkDir(credentialDir); err != nil {
		return nil, err
	}
	generation := make([]byte, 16)
	if _, err := rand.Read(generation); err != nil {
		return nil, err
	}
	credentialPath := filepath.Join(credentialDir, fmt.Sprintf("%d-%d-%x.json", p.PID, p.Birth, generation))
	if err := writeAtomic(credentialPath, id); err != nil {
		return nil, err
	}
	r := record{PID: p.PID, Birth: p.Birth, CredentialPath: credentialPath, AgentID: id.AgentID, TaskID: id.TaskID, ConfigRoot: id.ConfigRoot}
	if err := writeAtomic(path, r); err != nil {
		os.Remove(credentialPath)
		return nil, err
	}
	return &Registration{path: path, record: r}, nil
}

// Close revokes credentials but preserves a non-secret tombstone. A surviving
// descendant must fail closed while its launcher remains in its ancestry.
func (r *Registration) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	path := r.record.CredentialPath
	unlock, lockErr := lockPID(filepath.Dir(r.path), r.record.PID)
	if lockErr != nil {
		if path != "" {
			return errors.Join(lockErr, os.Remove(path))
		}
		return lockErr
	}
	defer unlock()
	data, readErr := readLimited(r.path)
	var current record
	if readErr != nil || json.Unmarshal(data, &current) != nil || current.PID != r.record.PID || current.Birth != r.record.Birth || current.CredentialPath != path {
		var removeErr error
		if path != "" {
			removeErr = os.Remove(path)
			if os.IsNotExist(removeErr) {
				removeErr = nil
			}
		}
		return errors.Join(errors.New("task identity: registration changed during cleanup"), removeErr)
	}
	r.closed = true
	r.record.CredentialPath = ""
	writeErr := writeAtomic(r.path, r.record)
	var removeErr error
	if path != "" {
		removeErr = os.Remove(path)
		if os.IsNotExist(removeErr) {
			removeErr = nil
		}
	}
	return errors.Join(writeErr, removeErr)
}

func Resolve() (*Identity, error) {
	root, err := registryRoot()
	if err != nil {
		return nil, err
	}
	return resolve(root, os.Getpid(), readProcess)
}

func resolve(root string, pid int, read func(int) (process, error)) (*Identity, error) {
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if err := checkDir(root); err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var childBirth uint64
	for depth := 0; !isRootProcess(pid) && depth < 256; depth++ {
		if seen[pid] {
			return nil, errors.New("task identity: cyclic process ancestry")
		}
		seen[pid] = true
		p, err := read(pid)
		if err != nil {
			// An exited parent ends the live ancestry. Access denial or a
			// failure to inspect the current CLI remains an unknown identity.
			if childBirth != 0 && (os.IsNotExist(err) || errors.Is(err, syscall.ESRCH)) {
				return nil, nil
			}
			return nil, fmt.Errorf("task identity: cannot inspect ancestry: %w", err)
		}
		if p.PID != pid || p.Birth == 0 {
			return nil, errors.New("task identity: unstable process ancestry")
		}
		// A newer process with the parent's PID is unrelated after PID reuse.
		if childBirth != 0 && p.Birth > childBirth {
			return nil, nil
		}
		path := filepath.Join(root, strconv.Itoa(pid)+".json")
		info, err := os.Lstat(path)
		if err == nil {
			if !info.Mode().IsRegular() {
				return nil, errors.New("task identity: unsafe registration file")
			}
			if e := checkPrivate(path); e != nil {
				return nil, e
			}
			data, e := readLimited(path)
			if e != nil {
				return nil, e
			}
			var r record
			if e = json.Unmarshal(data, &r); e != nil {
				return nil, fmt.Errorf("task identity: invalid registration: %w", e)
			}
			again, e := read(pid)
			if e != nil || again != p {
				return nil, errors.New("task identity: process changed during resolution")
			}
			if r.PID != pid {
				return nil, errors.New("task identity: registration PID mismatch")
			}
			if r.Birth == p.Birth {
				if r.CredentialPath == "" {
					return nil, errors.New("task identity: task credentials revoked; restart the task")
				}
				if !filepath.IsAbs(r.CredentialPath) {
					return nil, errors.New("task identity: invalid credential path")
				}
				if e = checkPrivate(r.CredentialPath); e != nil {
					return nil, errors.New("task identity: task credentials unavailable; restart the task")
				}
				credentialInfo, e := os.Lstat(r.CredentialPath)
				if e != nil || !credentialInfo.Mode().IsRegular() {
					return nil, errors.New("task identity: unsafe credential file")
				}
				credentialData, e := readLimited(r.CredentialPath)
				if e != nil {
					return nil, errors.New("task identity: task credentials unavailable; restart the task")
				}
				var identity Identity
				if e = json.Unmarshal(credentialData, &identity); e != nil {
					return nil, errors.New("task identity: invalid task credentials")
				}
				if identity.AgentID != r.AgentID || identity.TaskID != r.TaskID || identity.ConfigRoot != r.ConfigRoot || filepath.Dir(r.CredentialPath) != filepath.Join(identity.ConfigRoot, "task-identity") || !strings.HasPrefix(filepath.Base(r.CredentialPath), fmt.Sprintf("%d-%d-", r.PID, r.Birth)) {
					return nil, errors.New("task identity: credential scope mismatch")
				}
				if e = validate(identity); e != nil {
					return nil, e
				}
				return &identity, nil
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		again, e := read(pid)
		if e != nil || again != p {
			return nil, errors.New("task identity: process changed during resolution")
		}
		childBirth = p.Birth
		pid = p.Parent
	}
	if !isRootProcess(pid) {
		return nil, errors.New("task identity: ancestry depth exceeded")
	}
	return nil, nil
}

func checkDir(path string) error {
	s, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !s.IsDir() {
		return errors.New("task identity: unsafe registry directory")
	}
	return checkPrivate(path)
}

func writeAtomic(path string, r any) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".identity-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = securePath(f.Name(), false); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// RegistryRoot returns the fixed OS-account location for sandbox read grants.
func RegistryRoot() (string, error) { return registryRoot() }

// EnsureRegistry prepares the fixed path before a filesystem sandbox is built.
func EnsureRegistry() (string, error) {
	root, err := registryRoot()
	if err != nil {
		return "", err
	}
	return root, ensureRegistry(root)
}

func ensureRegistry(root string) error {
	_, before := os.Lstat(root)
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	if os.IsNotExist(before) {
		if err := securePath(root, true); err != nil {
			return err
		}
	}
	return checkDir(root)
}

func lockPID(root string, pid int) (func(), error) {
	path := filepath.Join(root, strconv.Itoa(pid)+".lock")
	if err := os.Mkdir(path, 0700); err != nil {
		return nil, errors.New("task identity: registration busy or interrupted; retry after task cleanup")
	}
	return func() { _ = os.Remove(path) }, nil
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if len(data) > 65536 {
		return nil, errors.New("task identity: oversized identity file")
	}
	return data, err
}

// Prepare validates daemon-provided identity before a runtime is started. An
// adapter probe without any task identity is deliberately left unregistered.
func Prepare(env map[string]string) (*Identity, string, error) {
	id := Identity{Token: env["MULTICA_TOKEN"], ServerURL: env["MULTICA_SERVER_URL"], WorkspaceID: env["MULTICA_WORKSPACE_ID"], AgentID: env["MULTICA_AGENT_ID"], TaskID: env["MULTICA_TASK_ID"], ConfigRoot: env["MULTICA_TASK_CONFIG_ROOT"]}
	if id == (Identity{}) {
		return nil, "", nil
	}
	if err := validate(id); err != nil {
		return nil, "", err
	}
	root, err := EnsureRegistry()
	if err != nil {
		return nil, "", err
	}
	return &id, root, nil
}
