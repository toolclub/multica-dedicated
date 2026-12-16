package agents

import (
	"encoding/json"
	"strings"
)

// EmbeddedBootstrap is built from the reviewed workspace-compose source, never
// from publisher package content or an arbitrary client-supplied download URL.
func EmbeddedBootstrap() (*Bootstrap, error) {
	body, err := workerFiles.ReadFile("assets/workspace-compose.bootstrap.json")
	if err != nil {
		return nil, err
	}
	var manifest struct {
		Format  string `json:"format"`
		Version string `json:"compose_version"`
		Files   []File `json:"files"`
	}
	if json.Unmarshal(body, &manifest) != nil || manifest.Format != "seeyon.workspace-compose-bootstrap/v1" || !composeVersion.MatchString(manifest.Version) || len(manifest.Files) == 0 {
		return nil, problem(503, "bootstrap_invalid")
	}
	for _, f := range manifest.Files {
		if f.Encoding != "" || f.Path == "" || Digest([]byte(f.Content)) != f.SHA256 {
			return nil, problem(503, "bootstrap_invalid")
		}
	}
	return &Bootstrap{Content: body, Version: manifest.Version, Format: manifest.Format}, nil
}

// ValidateBootstrapReceipt verifies the installed skill against the server's
// reviewed capsule, not publisher-supplied manifests or worker-declared hashes.
func ValidateBootstrapReceipt(bootstrap *Bootstrap, r Receipt) error {
	if bootstrap == nil {
		return problem(503, "bootstrap_unavailable")
	}
	if r.BootstrapSHA256 != Digest(bootstrap.Content) || r.ComposeVersion != bootstrap.Version {
		return problem(400, "bootstrap_receipt_mismatch")
	}
	var manifest struct {
		Files []File `json:"files"`
	}
	if json.Unmarshal(bootstrap.Content, &manifest) != nil || len(manifest.Files) == 0 {
		return problem(503, "bootstrap_invalid")
	}
	if len(r.BootstrapFiles) < len(manifest.Files) || len(r.BootstrapFiles) > len(manifest.Files)*len(clientSkillRoots) {
		return problem(400, "incomplete_bootstrap_installation")
	}
	expected := map[string]string{}
	for _, file := range manifest.Files {
		expected[file.Path] = file.SHA256
		if r.BootstrapFiles[".agents/skills/workspace-compose/"+file.Path] != file.SHA256 {
			return problem(400, "incomplete_bootstrap_installation")
		}
	}
	roots := map[string]bool{}
	for name, hash := range r.BootstrapFiles {
		matched := false
		for _, root := range clientSkillRoots {
			prefix := root + "/workspace-compose/"
			if strings.HasPrefix(name, prefix) {
				relative := strings.TrimPrefix(name, prefix)
				if expected[relative] != hash || len(hash) != 64 {
					return problem(400, "bootstrap_receipt_mismatch")
				}
				roots[prefix] = true
				matched = true
				break
			}
		}
		if !matched {
			return problem(400, "bootstrap_receipt_mismatch")
		}
	}
	for prefix := range roots {
		for relative, hash := range expected {
			if r.BootstrapFiles[prefix+relative] != hash {
				return problem(400, "incomplete_bootstrap_installation")
			}
		}
	}
	return nil
}
