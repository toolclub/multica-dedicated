package appsruntime

import (
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestNativeConnectorsAvailableOnHost(t *testing.T) {
	manager, err := New(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	for _, provider := range []string{"claude", "opencode", protocol.AgentAppManagedCodex} {
		if !manager.supportsProvider(provider) {
			t.Fatalf("native connector %s was disabled on this host", provider)
		}
	}
}
