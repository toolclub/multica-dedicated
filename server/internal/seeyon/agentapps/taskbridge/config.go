// Package taskbridge accesses only application brokers bound to the current task.
package taskbridge

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

const configName = "agent-apps.json"
const maxConfigBytes = 1 << 20

// Identity is verified against the task identity restored by the CLI entry point.
type Identity struct {
	TaskID      string `json:"task_id"`
	AgentID     string `json:"agent_id"`
	WorkspaceID string `json:"workspace_id"`
}

type diskConfig struct {
	Identity  Identity          `json:"identity"`
	Endpoints map[string]string `json:"endpoints"`
}

// Config deliberately does not expose capability-bearing broker addresses.
type Config struct{ endpoints map[string]string }

var appIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
var capabilityPath = regexp.MustCompile(`^/[a-zA-Z0-9_-]{20,256}$`)

func validIdentity(identity Identity) bool {
	return identity.TaskID != "" && identity.AgentID != "" && identity.WorkspaceID != ""
}

func validEndpoint(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" || parsed.RawPath != "" {
		return false
	}
	if parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "::1" {
		return false
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port < 1 || port > 65535 || !capabilityPath.MatchString(parsed.Path) {
		return false
	}
	return endpoint == parsed.String()
}

func validEndpoints(endpoints map[string]string) bool {
	for id, endpoint := range endpoints {
		if !appIDPattern.MatchString(id) || !validEndpoint(endpoint) {
			return false
		}
	}
	return true
}

// Write atomically replaces the task file. Cleanup removes only this generation,
// so an older lease cannot delete a newer task bridge configuration.
func Write(root string, identity Identity, endpoints map[string]string) (func(), error) {
	if !filepath.IsAbs(root) || !validIdentity(identity) || !validEndpoints(endpoints) {
		return nil, errors.New("invalid application task configuration")
	}
	raw, err := json.Marshal(diskConfig{Identity: identity, Endpoints: endpoints})
	if err != nil || len(raw) > maxConfigBytes {
		return nil, errors.New("invalid application task configuration")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, errors.New("application task configuration is unavailable")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("application task configuration is unavailable")
	}
	directory, err := os.OpenRoot(root)
	if err != nil {
		return nil, errors.New("application task configuration is unavailable")
	}
	success := false
	defer func() {
		if !success {
			_ = directory.Close()
		}
	}()
	if old, err := directory.Lstat(configName); err == nil && !old.Mode().IsRegular() {
		return nil, errors.New("application task configuration is unavailable")
	} else if err != nil && !os.IsNotExist(err) {
		return nil, errors.New("application task configuration is unavailable")
	}
	temporary := ".agent-apps-" + rand.Text()
	file, err := directory.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, errors.New("application task configuration is unavailable")
	}
	defer directory.Remove(temporary)
	_, writeErr := file.Write(raw)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return nil, errors.New("application task configuration is unavailable")
	}
	if err := directory.Rename(temporary, configName); err != nil {
		return nil, errors.New("application task configuration is unavailable")
	}
	written, err := directory.Lstat(configName)
	if err != nil || !written.Mode().IsRegular() {
		return nil, errors.New("application task configuration is unavailable")
	}
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			defer directory.Close()
			current, err := directory.Lstat(configName)
			if err == nil && os.SameFile(written, current) {
				_ = directory.Remove(configName)
			}
		})
	}
	success = true
	return cleanup, nil
}

// Load never searches a user home or owner profile. Missing task context fails
// before any file is opened; the fixed private task root is the only source.
func Load() (*Config, error) {
	identity := Identity{TaskID: os.Getenv("MULTICA_TASK_ID"), AgentID: os.Getenv("MULTICA_AGENT_ID"), WorkspaceID: os.Getenv("MULTICA_WORKSPACE_ID")}
	root := os.Getenv("MULTICA_TASK_CONFIG_ROOT")
	if !validIdentity(identity) || !filepath.IsAbs(root) {
		return nil, errors.New("application commands require an active task context")
	}
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("application task configuration is unavailable")
	}
	directory, err := os.OpenRoot(root)
	if err != nil {
		return nil, errors.New("application task configuration is unavailable")
	}
	defer directory.Close()
	info, err := directory.Lstat(configName)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxConfigBytes {
		return nil, errors.New("application task configuration is unavailable")
	}
	file, err := directory.Open(configName)
	if err != nil {
		return nil, errors.New("application task configuration is unavailable")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errors.New("application task configuration is unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil || len(raw) > maxConfigBytes {
		return nil, errors.New("application task configuration is unavailable")
	}
	var config diskConfig
	if json.Unmarshal(raw, &config) != nil || config.Identity != identity || !validEndpoints(config.Endpoints) {
		return nil, errors.New("application task configuration does not match the current task")
	}
	return &Config{endpoints: config.Endpoints}, nil
}

// AppIDs lists identifiers only, never broker addresses or native credentials.
func (config *Config) AppIDs() []string {
	ids := make([]string, 0, len(config.endpoints))
	for id := range config.endpoints {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
