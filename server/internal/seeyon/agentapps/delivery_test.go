package agentapps

import (
	"strings"
	"testing"
)

func TestUnknownRuntimeUsesCommandDeliveryWithoutLosingApplications(t *testing.T) {
	for _, provider := range []string{"new-runtime", "cursor", "omp"} {
		if UsesNativeMCP(provider, false) {
			t.Fatalf("unverified MCP projection enabled for %s", provider)
		}
	}
	if UsesNativeMCP("pi", true) || !UsesNativeMCP("pi", false) {
		t.Fatal("custom execution profiles must use the default command projection")
	}
	prompt := TaskToolInstructions(map[string]string{"figma": "http://127.0.0.1:12345/private-capability"}, false)
	if !strings.Contains(prompt, "multica app call") || !strings.Contains(prompt, "figma") || strings.Contains(prompt, "private-capability") {
		t.Fatal("default command delivery lost instructions or exposed its capability")
	}
	if got := TaskToolInstructions(nil, false); got != "" {
		t.Fatal("unconnected tasks received application instructions")
	}
}
