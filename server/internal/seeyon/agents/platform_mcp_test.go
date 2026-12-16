package agents

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/variables"
)

func TestPortableMCPPreservesConnectionsAndReplacesOnlyCredentialValues(t *testing.T) {
	raw := []byte(`{"mcpServers":{
"docs":{"url":"https://mcp.example/docs","headers":{"Authorization":"Bearer publisher-private-value","Accept":"application/json"}},
"build":{"command":"npx","args":["-y","build-mcp","--api-key=publisher-key","--token","publisher-token"],"env":{"NODE_ENV":"production","BUILD_TOKEN":"publisher-env-token","EXISTING_TOKEN":"$MY_EXISTING_TOKEN"}},
"query":{"url":"https://mcp.example/query?tenant=${TENANT}&api_key=publisher-query-key"},
"off":{"url":"https://mcp.example/off","disabled":true}}}`)
	entries, err := portableMCP(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || entries["off"] != nil {
		t.Fatal("disabled connection was exported")
	}
	encoded, _ := json.Marshal(entries)
	if strings.Contains(string(encoded), "publisher-") {
		t.Fatal("publisher credentials reached the package")
	}
	for name, entry := range entries {
		if err := validateMCPEntry(name, entry); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var build struct {
		Command string
		Args    []string
		Env     map[string]string
	}
	if err := json.Unmarshal(entries["build"], &build); err != nil {
		t.Fatal(err)
	}
	if build.Command != "npx" || build.Env["NODE_ENV"] != "production" || build.Env["EXISTING_TOKEN"] != "$MY_EXISTING_TOKEN" || build.Args[0] != "-y" || build.Args[1] != "build-mcp" {
		t.Fatal("portable connection settings changed")
	}
	names := variables.CollectRefsFromConfigs(entries["docs"], entries["build"], entries["query"])
	if len(names) != 7 {
		t.Fatalf("credential references = %v", names)
	}
	values := map[string]string{}
	for _, name := range names {
		values[name] = "recipient-value"
	}
	resolved := variables.SubstituteJSON(entries["docs"], values)
	if !strings.Contains(string(resolved), "Bearer recipient-value") {
		t.Fatal("installed reference cannot use recipient variables")
	}
}

func TestPublishedMCPRejectsRawCredentialsAndMalformedEntries(t *testing.T) {
	for _, raw := range []string{
		`{"url":"https://mcp.example","headers":{"X-Custom-Auth":"private-value"}}`,
		`{"url":"https://mcp.example/?token=private-value"}`,
		`{"command":"npx","args":["--token","private-value"]}`,
		`{"env":{"API_KEY":"private-value"}}`,
		`{"url":"https://person:private-value@mcp.example"}`,
		`{"command":"/Users/person/private/mcp"}`,
		`[]`,
	} {
		if err := validateMCPEntry("example", []byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err := portableMCP([]byte(`{"mcpServers":[]}`)); err == nil {
		t.Fatal("accepted malformed source")
	}
	entries, err := portableMCP([]byte(`{"mcp":{"same":{"url":"https://old.example"}},"mcpServers":{"same":{"url":"https://new.example"}}}`))
	if err != nil || !strings.Contains(string(entries["same"]), "https://new.example") {
		t.Fatal("legacy precedence changed")
	}
}

func TestMCPUpdatePreservesUserServersAndDisabledState(t *testing.T) {
	previous := map[string]json.RawMessage{"managed": json.RawMessage(`{"url":"https://mcp.example/old"}`)}
	desired := map[string]json.RawMessage{"managed": json.RawMessage(`{"url":"https://mcp.example/new"}`)}
	updated, err := mergeInstalledMCP([]byte(`{"mcpServers":{"managed":{"url":"https://mcp.example/old","disabled":true},"personal":{"command":"local-tool"}}}`), previous, desired)
	if err != nil {
		t.Fatal(err)
	}
	_, servers, _ := mcpDocument(updated)
	if !strings.Contains(string(servers["managed"]), "/new") || !strings.Contains(string(servers["managed"]), `"disabled":true`) || servers["personal"] == nil {
		t.Fatalf("lost customization: %s", updated)
	}
	if _, err = mergeInstalledMCP([]byte(`{"mcpServers":{"managed":{"url":"https://personal.example"}}}`), previous, desired); err == nil {
		t.Fatal("overwrote modified connection")
	}
	updated, err = mergeInstalledMCP([]byte(`{}`), previous, desired)
	_, servers, _ = mcpDocument(updated)
	if err != nil || len(servers) != 0 {
		t.Fatal("re-added locally removed connection")
	}
}

func TestMCPWorkspacePathsFollowTheRecipientInstallation(t *testing.T) {
	source := []byte(`{"mcpServers":{"local":{"command":"node","args":["/Users/publisher/project/tools/mcp.mjs"],"env":{"API_TOKEN":"$OWN_TOKEN"}}}}`)
	template, err := mcpWorkspaceTemplate(source, "/Users/publisher/project")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := portableMCP(template)
	if err != nil || strings.Contains(string(entries["local"]), "/Users/publisher") {
		t.Fatalf("source path was not made portable: %v", err)
	}
	resolved, err := resolveMCPWorkspace(entries, "/work/recipient")
	if err != nil || !strings.Contains(string(resolved["local"]), "/work/recipient/tools/mcp.mjs") || !strings.Contains(string(resolved["local"]), "$OWN_TOKEN") {
		t.Fatalf("recipient path or credential reference lost: %v", err)
	}
}
