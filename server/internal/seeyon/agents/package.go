// Package agents owns Seeyon's portable agent capability marketplace.
package agents

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/seeyon/privatescan"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

const PackageFormat = "seeyon.agent-package/v1"
const ImagePackageFormat = "seeyon.agent-package/v2"
const MaxImageBytes = 4 << 20
const MaxPackageBytes = 8 << 20
const MaxFiles = 200
const MaxFileBytes = 256 << 10

// Keep portable descriptions compatible with CreateAgent and UpdateAgent.
const MaxAgentDescriptionRunes = 255

var ErrInvalidPackage = errors.New("invalid capability package")
var localExperiencePath = regexp.MustCompile(`^knowledge/entries/[a-f0-9]{64}\.md$`)

var skillName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var composeVersion = regexp.MustCompile(`^\d{4}\.\d{1,2}\.\d{1,2}\.\d{1,4}$`)
var revision = regexp.MustCompile(`^[a-f0-9]{40,64}$`)
var windowsDevice = regexp.MustCompile(`^(?:com|lpt)[1-9]$`)
var frontmatter = regexp.MustCompile(`(?s)^---\n(.*?)\n---[\t ]*(?:\n|$)`)
var modelID = regexp.MustCompile(`^[a-zA-Z0-9._:/+-]{1,200}$`)

type Starter struct {
	Label  string `json:"label"`
	Prompt string `json:"prompt"`
}

// Blueprint carries portable capabilities. Receivers bind their own runtime
// and resolve MCP variable references using their personal variables.
type Blueprint struct {
	Description          string                     `json:"description"`
	Instructions         string                     `json:"instructions"`
	ConversationStarters []Starter                  `json:"conversation_starters"`
	RecommendedProvider  string                     `json:"recommended_provider"`
	RecommendedModel     string                     `json:"recommended_model,omitempty"`
	Skills               []PlatformSkill            `json:"skills,omitempty"`
	MCP                  map[string]json.RawMessage `json:"mcp_servers,omitempty"`
}

type PlatformSkill struct {
	Name      string `json:"name"`
	Directory string `json:"directory"`
}

type Requirements struct {
	ProductLine     string   `json:"product_line"`
	ComposeVersion  string   `json:"compose_version"`
	ToolkitRevision string   `json:"toolkit_revision,omitempty"`
	NodeMajor       int      `json:"node_major"`
	Platforms       []string `json:"platforms"`
	Providers       []string `json:"providers"`
}

type File struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	Encoding string `json:"encoding,omitempty"`
	SHA256   string `json:"sha256"`
}

type Package struct {
	Format       string       `json:"format"`
	Agent        Blueprint    `json:"agent"`
	Requirements Requirements `json:"requirements"`
	Files        []File       `json:"files"`
}

type Finding struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func NormalizeName(raw string) (string, string, error) {
	name := strings.Join(strings.Fields(norm.NFKC.String(raw)), " ")
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return "", "", errors.New("name must contain 1–64 characters")
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", "", errors.New("name contains invisible control characters")
		}
	}
	return name, cases.Fold().String(name), nil
}

func AllowedPath(value string) bool {
	if localExperiencePath.MatchString(value) || value == "profile/rules.md" || value == "knowledge/experience.md" {
		return true
	}
	if strings.ContainsAny(value, "\\:\x00\r\n") || strings.HasPrefix(value, "/") || path.Clean(value) != value {
		return false
	}
	parts := strings.Split(value, "/")
	if len(parts) < 3 || parts[0] != "skills" || !skillName.MatchString(parts[1]) || parts[1] == "workspace-compose" {
		return false
	}
	for _, part := range parts {
		for _, r := range part {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return false
			}
		}
		lower := strings.ToLower(part)
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.ContainsAny(part, "<>\"|?*") {
			return false
		}
		stem := strings.SplitN(strings.ToLower(norm.NFKC.String(part)), ".", 2)[0]
		if stem == "con" || stem == "prn" || stem == "aux" || stem == "nul" || windowsDevice.MatchString(stem) {
			return false
		}
		switch lower {
		case "node_modules", "dist", "build", "target", "__pycache__", "logininfo.txt", "_user_meta.json", "config.json", "credentials.json", "id_rsa", "id_ed25519":
			return false
		}
	}
	switch strings.ToLower(path.Ext(value)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".md", ".txt", ".json", ".yaml", ".yml", ".js", ".mjs", ".cjs", ".ts", ".py", ".sh", ".ps1", ".sql", ".html", ".css":
		return true
	}
	return false
}

// CapabilityFileBytes preserves binary bytes and rejects ambiguous encodings.
// Image signatures are checked; this is not OCR or a semantic image review.
func CapabilityFileBytes(file File) ([]byte, error) {
	ext := strings.ToLower(path.Ext(file.Path))
	image := ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp"
	if file.Encoding == "" {
		if image || len(file.Content) > MaxFileBytes {
			return nil, ErrInvalidPackage
		}
		return []byte(file.Content), nil
	}
	if file.Encoding != "base64" || !image || len(file.Content) > base64.StdEncoding.EncodedLen(MaxImageBytes) {
		return nil, ErrInvalidPackage
	}
	data, err := base64.StdEncoding.Strict().DecodeString(file.Content)
	if err != nil || len(data) > MaxImageBytes || base64.StdEncoding.EncodeToString(data) != file.Content || !validImageSignature(ext, data) {
		return nil, ErrInvalidPackage
	}
	return data, nil
}
func validImageSignature(ext string, data []byte) bool {
	switch ext {
	case ".png":
		return len(data) >= 33 && bytes.Equal(data[:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) && string(data[12:16]) == "IHDR" && binary.BigEndian.Uint32(data[8:12]) == 13
	case ".jpg", ".jpeg":
		return len(data) >= 5 && data[0] == 255 && data[1] == 216 && data[2] == 255 && data[len(data)-2] == 255 && data[len(data)-1] == 217
	case ".gif":
		return len(data) >= 14 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") && data[len(data)-1] == 59
	case ".webp":
		return len(data) >= 20 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" && int64(binary.LittleEndian.Uint32(data[4:8]))+8 == int64(len(data)) && (string(data[12:16]) == "VP8 " || string(data[12:16]) == "VP8L" || string(data[12:16]) == "VP8X")
	}
	return false
}

func ScanText(value string) string {
	return privatescan.ScanText(value)
}

func ValidatePackage(p *Package) ([]Finding, error) {
	if p == nil || (p.Format != PackageFormat && p.Format != ImagePackageFormat) || len(p.Files) > MaxFiles+agentmemory.MaxPrivateLibraryEntries || len(p.Agent.Instructions) > 64<<10 || strings.TrimSpace(p.Agent.Instructions) == "" {
		return nil, ErrInvalidPackage
	}
	if utf8.RuneCountInString(p.Agent.Description) > MaxAgentDescriptionRunes {
		return nil, problem(400, "agent_description_too_long")
	}
	if !skillName.MatchString(p.Requirements.ProductLine) || p.Requirements.NodeMajor < 18 || p.Requirements.NodeMajor > 99 || len(p.Requirements.Platforms) == 0 || len(p.Requirements.Providers) == 0 {
		return nil, ErrInvalidPackage
	}
	if !composeVersion.MatchString(p.Requirements.ComposeVersion) || (p.Requirements.ToolkitRevision != "" && !revision.MatchString(p.Requirements.ToolkitRevision)) || (p.Agent.RecommendedModel != "" && !modelID.MatchString(p.Agent.RecommendedModel)) || !skillName.MatchString(p.Agent.RecommendedProvider) {
		return nil, ErrInvalidPackage
	}
	for _, platform := range p.Requirements.Platforms {
		if platform != "darwin" && platform != "linux" && platform != "win32" {
			return nil, ErrInvalidPackage
		}
	}
	for _, provider := range p.Requirements.Providers {
		if !skillName.MatchString(provider) {
			return nil, ErrInvalidPackage
		}
	}
	if len(p.Agent.ConversationStarters) > 3 {
		return nil, ErrInvalidPackage
	}
	findings := make([]Finding, 0)
	inspect := func(name, content string) {
		if code := privatescan.ScanPackageText(name, content); code != "" {
			findings = append(findings, Finding{Path: name, Code: code})
		}
	}
	inspect("agent.instructions", p.Agent.Instructions)
	inspect("agent.description", p.Agent.Description)
	inspect("agent.recommended_model", p.Agent.RecommendedModel)
	inspect("agent.recommended_provider", p.Agent.RecommendedProvider)
	inspect("requirements.product_line", p.Requirements.ProductLine)
	inspect("requirements.providers", strings.Join(p.Requirements.Providers, "\n"))
	inspect("requirements.compose_version", p.Requirements.ComposeVersion)
	inspect("requirements.toolkit_revision", p.Requirements.ToolkitRevision)
	for _, item := range p.Agent.ConversationStarters {
		if len(item.Label) > 100 || len(item.Prompt) > 8000 {
			return nil, ErrInvalidPackage
		}
		inspect("agent.conversation_starters", item.Label+"\n"+item.Prompt)
	}
	seen := map[string]bool{}
	skills := map[string]bool{}
	total, localCount := 0, 0
	for _, file := range p.Files {
		if localExperiencePath.MatchString(file.Path) {
			localCount++
			if localCount > agentmemory.MaxPrivateLibraryEntries || len(file.Content) > agentmemory.MaxContentBytes || strings.TrimSpace(file.Content) == "" {
				return nil, problem(400, "memory_export_limit")
			}
		}
		key := strings.ToLower(norm.NFKC.String(file.Path))
		data, err := CapabilityFileBytes(file)
		if err != nil || (file.Encoding != "" && p.Format != ImagePackageFormat) || !AllowedPath(file.Path) || seen[key] || Digest(data) != file.SHA256 {
			return nil, fmt.Errorf("%w: unsafe or inconsistent file", ErrInvalidPackage)
		}
		seen[key] = true
		total += len(data)
		if total > MaxPackageBytes {
			return nil, ErrInvalidPackage
		}
		if strings.HasPrefix(file.Path, "skills/") {
			parts := strings.Split(file.Path, "/")
			if _, ok := skills[parts[1]]; !ok {
				skills[parts[1]] = false
			}
			if len(parts) == 3 && parts[2] == "SKILL.md" {
				text := strings.ReplaceAll(file.Content, "\r\n", "\n")
				headerText := frontmatter.FindStringSubmatch(text)
				var header struct {
					Name        string `yaml:"name"`
					Description string `yaml:"description"`
				}
				if len(headerText) != 2 || yaml.Unmarshal([]byte(headerText[1]), &header) != nil || header.Name != parts[1] || strings.TrimSpace(header.Description) == "" {
					return nil, ErrInvalidPackage
				}
				skills[parts[1]] = true
			}
		}
		inspect("file.path", file.Path)
		if file.Encoding == "" {
			inspect(file.Path, file.Content)
		}
	}
	if len(p.Files)-localCount > MaxFiles {
		return nil, ErrInvalidPackage
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return nil, ErrInvalidPackage
			}
		}
	}
	for _, hasEntry := range skills {
		if !hasEntry {
			return nil, ErrInvalidPackage
		}
	}
	if err := validatePlatformCapabilities(p); err != nil {
		return nil, err
	}
	return findings, nil
}

func EncodePackage(p Package) ([]byte, string, error) {
	findings, err := ValidatePackage(&p)
	if err != nil {
		return nil, "", err
	}
	if len(findings) != 0 {
		return nil, "", errors.New("package contains private or non-portable content")
	}
	p.Files = append([]File{}, p.Files...)
	sort.Slice(p.Files, func(i, j int) bool { return p.Files[i].Path < p.Files[j].Path })
	data, err := json.Marshal(p)
	if err != nil || len(data) > MaxPackageBytes {
		return nil, "", ErrInvalidPackage
	}
	return data, Digest(data), nil
}
