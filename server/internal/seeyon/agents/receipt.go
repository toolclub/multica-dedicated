package agents

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

func InstallPath(operationID, source string) string {
	if strings.HasPrefix(source, "skills/") {
		return ".agents/" + source
	}
	return path.Join(".agents/seeyon/agents", operationID, path.Base(source))
}

func ValidateReceipt(op Operation, p Package, sha string, receipt Receipt) error {
	if err := validateMemoryReceipt(op, receipt); err != nil {
		return err
	}
	if receipt.WorkspaceStatus != "ready" || receipt.ExecutionPermissions != "full_access" || receipt.Doctor.Status != "passed" || receipt.Doctor.Checks < 1 {
		return problem(400, "workspace_verification_required")
	}
	if (receipt.Format != "seeyon.agent-installation/v1" && receipt.Format != "seeyon.agent-installation/v2") || receipt.OperationID != op.ID || receipt.PackageSHA256 != sha || receipt.RequestedRoot != op.Selection.Root || receipt.ResolvedRoot == "" || receipt.ProductLine != p.Requirements.ProductLine || !composeVersion.MatchString(receipt.ComposeVersion) {
		return problem(400, "invalid_receipt")
	}
	if receipt.Format == "seeyon.agent-installation/v1" && receipt.Snapshot != nil {
		return problem(400, "invalid_workspace_snapshot")
	}
	if receipt.Format == "seeyon.agent-installation/v2" {
		if err := validateWorkspaceSnapshot(receipt.Snapshot); err != nil {
			return err
		}
		if len(receipt.Snapshot.Checks) != receipt.Doctor.Checks {
			return problem(400, "invalid_workspace_snapshot")
		}
		for _, file := range p.Files {
			if strings.HasPrefix(file.Path, "skills/") && strings.HasSuffix(file.Path, "/SKILL.md") && strings.Count(file.Path, "/") == 2 {
				found := false
				for _, skill := range receipt.Snapshot.Skills {
					if skill.Name == strings.Split(file.Path, "/")[1] && skill.Origin == "package" && skill.SHA256 == file.SHA256 {
						found = true
					}
				}
				if !found {
					return problem(400, "incomplete_installation")
				}
			}
		}
	}
	input := op.Selection
	input.Root = receipt.ResolvedRoot
	if err := validateSelection(&input, "install"); err != nil {
		return problem(400, "invalid_receipt")
	}
	if !versionAtLeast(receipt.ComposeVersion, p.Requirements.ComposeVersion) {
		return problem(409, "version_incompatible")
	}
	if op.Selection.ProductLine != "" && op.Selection.ProductLine != receipt.ProductLine {
		return problem(409, "product_incompatible")
	}
	providerAllowed := false
	for _, v := range p.Requirements.Providers {
		if v == op.Context.Provider {
			providerAllowed = true
		}
	}
	if !providerAllowed {
		return problem(409, "provider_incompatible")
	}
	platformAllowed := false
	for _, v := range p.Requirements.Platforms {
		if v == receipt.Platform {
			platformAllowed = true
		}
	}
	if !platformAllowed {
		return problem(409, "platform_incompatible")
	}
	if len(receipt.Files) != len(p.Files) {
		return problem(400, "incomplete_installation")
	}
	for _, file := range p.Files {
		if receipt.Files[InstallPath(op.ID, file.Path)] != file.SHA256 {
			return problem(400, "incomplete_installation")
		}
	}
	if len(receipt.MaterializedFiles) > MaxFiles*len(clientSkillRoots)+1 {
		return problem(400, "invalid_receipt")
	}
	expected := map[string]string{}
	for _, file := range p.Files {
		expected[InstallPath(op.ID, file.Path)] = file.SHA256
	}
	guide := path.Join(".agents/seeyon/agents", op.ID, "AGENTS.md")
	expected[guide] = Digest([]byte(InstalledGuidance(op.ID, p)))
	for name, hash := range expected {
		if receipt.MaterializedFiles[name] != hash {
			return problem(400, "incomplete_installation")
		}
	}
	aliasSkills := map[string]string{}
	for name, hash := range receipt.MaterializedFiles {
		if actual, ok := expected[name]; ok && actual == hash {
			continue
		}
		found := false
		for _, root := range clientSkillRoots[1:] {
			if !strings.HasPrefix(name, root+"/") {
				continue
			}
			relative := strings.TrimPrefix(name, root+"/")
			if expected[".agents/skills/"+relative] != hash || len(hash) != 64 || !revision.MatchString(hash) {
				return problem(400, "invalid_receipt")
			}
			skill := strings.SplitN(relative, "/", 2)[0]
			aliasSkills[root+"/"+skill] = skill
			found = true
			break
		}
		if !found {
			return problem(400, "invalid_receipt")
		}
	}
	for prefix, skill := range aliasSkills {
		for _, file := range p.Files {
			if strings.HasPrefix(file.Path, "skills/"+skill+"/") {
				if receipt.MaterializedFiles[prefix+strings.TrimPrefix(file.Path, "skills/"+skill)] != file.SHA256 {
					return problem(400, "incomplete_installation")
				}
			}
		}
	}
	return nil
}

func InstalledInstructions(op Operation, p Package) string {
	text := p.Agent.Instructions
	for _, file := range p.Files {
		if file.Path == "profile/rules.md" || file.Path == "knowledge/experience.md" {
			text += fmt.Sprintf("\n\nFor this agent's reusable working guidance, read `%s` from the bound workspace. Apply only relevant guidance and verify it against the current task; preserve the workspace's shared rules.", InstallPath(op.ID, file.Path))
		}
	}
	return text
}

func versionAtLeast(actual, required string) bool {
	if !composeVersion.MatchString(actual) || !composeVersion.MatchString(required) {
		return false
	}
	a, b := strings.Split(actual, "."), strings.Split(required, ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return true
}

var clientSkillRoots = []string{".agents/skills", ".claude/skills", ".codex/skills", ".cursor/skills", ".opencode/skills", ".pi/skills", ".gemini/skills", ".dsh/skills", ".github/skills", ".workbuddy/skills", ".codebuddy/skills"}

func InstalledGuidance(operationID string, p Package) string {
	text := "# Installed agent guidance\n\nRead the workspace root AGENTS.md first and preserve its shared rules.\n"
	for _, file := range p.Files {
		if !strings.HasPrefix(file.Path, "skills/") {
			text += fmt.Sprintf("\nRead `%s` for this agent's relevant reusable guidance.", InstallPath(operationID, file.Path))
		}
	}
	return text + "\n\nPersonal skills are installed in .agents/skills; use the configured client adapter when required.\n"
}
