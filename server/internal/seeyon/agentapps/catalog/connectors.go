package catalog

import "encoding/json"

// Connector describes authorization clients, independently of model runtimes.
type Connector struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Executable string            `json:"executable"`
	Managed    bool              `json:"managed"`
	Install    map[string]string `json:"install"`
}

func Connectors() []Connector {
	raw, err := definitions.ReadFile("connectors.json")
	if err != nil {
		panic(err)
	}
	var values []Connector
	if err = json.Unmarshal(raw, &values); err != nil {
		panic(err)
	}
	return values
}
func FindConnector(id string) (Connector, bool) {
	for _, c := range Connectors() {
		if c.ID == id {
			return c, true
		}
	}
	return Connector{}, false
}
func Managed(id string) bool { c, ok := FindConnector(id); return ok && c.Managed }

const CapabilityCatalog = "seeyon-agent-app-catalog-v1"

func Capability(id string) string { return "seeyon-agent-app:" + id }
func Capabilities() []string {
	out := []string{CapabilityCatalog}
	for _, d := range DefaultRegistry().List() {
		out = append(out, Capability(d.ID), DefinitionCapability(d))
	}
	return out
}

// DefinitionCapability binds executors to the exact bundled skill manifest.
func DefinitionCapability(d Definition) string {
	return Capability(d.ID) + ":" + d.Version + ":" + d.Revision
}
