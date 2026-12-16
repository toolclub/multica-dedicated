// Package catalog defines the code-shipped applications and native connectors.
package catalog

import (
	"embed"
	"encoding/json"
	"regexp"
)

// Definition is public metadata, never an account or an authorization grant.
type SkillSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}
type AuthorizationPolicy struct {
	Host   string `json:"host"`
	Path   string `json:"path"`
	Issuer string `json:"issuer"`
}

type Definition struct {
	Connectors                   []Connector         `json:"connectors"`
	Authorization                AuthorizationPolicy `json:"authorization"`
	LegacyConnectorSupport       bool                `json:"legacy_connector_support,omitempty"`
	DefaultAuthorizationProvider string              `json:"default_authorization_provider"`
	AuthorizationFallbacks       []string            `json:"authorization_fallbacks"`
	AuthorizationProviders       map[string]string   `json:"authorization_providers"`
	TaskInstructions             string              `json:"task_instructions"`
	SkillDetails                 []SkillSummary      `json:"skill_details"`
	Description                  string              `json:"description"`
	Icon                         string              `json:"icon"`
	Website                      string              `json:"website"`
	Developer                    string              `json:"developer"`
	Author                       string              `json:"author"`
	Category                     string              `json:"category"`
	Version                      string              `json:"version"`
	SupportedProviders           []string            `json:"supported_providers"`
	ID                           string              `json:"id"`
	Name                         string              `json:"name"`
	Endpoint                     string              `json:"endpoint"`
	Source                       string              `json:"source"`
	Revision                     string              `json:"source_revision"`
	Skills                       []string            `json:"skills"`
}

//go:embed plugins/*.json connectors.json
var definitions embed.FS

func Figma() Definition {
	d, _ := DefaultRegistry().Lookup("figma")
	return d
}

// Registry contains code-shipped definitions, never user credentials.
type Registry struct{ definitions []Definition }

func NewRegistry(definitions ...Definition) *Registry {
	seen := map[string]bool{}
	for _, d := range definitions {
		if !registryID.MatchString(d.ID) || seen[d.ID] {
			panic("agentapps: invalid or duplicate code-registered application id")
		}
		seen[d.ID] = true
	}
	return &Registry{definitions: append([]Definition{}, definitions...)}
}
func DefaultRegistry() *Registry {
	entries, err := definitions.ReadDir("plugins")
	if err != nil {
		panic(err)
	}
	var items []Definition
	for _, entry := range entries {
		raw, err := definitions.ReadFile("plugins/" + entry.Name())
		if err != nil {
			panic(err)
		}
		var d Definition
		if err := json.Unmarshal(raw, &d); err != nil {
			panic(err)
		}
		d.Connectors = Connectors()
		items = append(items, d)
	}
	return NewRegistry(items...)
}
func (r *Registry) List() []Definition { return append([]Definition{}, r.definitions...) }
func (r *Registry) Lookup(id string) (Definition, bool) {
	for _, d := range r.definitions {
		if d.ID == id {
			return d, true
		}
	}
	return Definition{}, false
}

var registryID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
