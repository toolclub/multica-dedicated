package workflowcli

import (
	"net/http"
	"strings"
	"testing"
)

func TestFrozenReceiptUsesCurrentTask(t *testing.T) {
	key := strings.Repeat("ab", 32)
	output, err := run(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != apiBase+"/"+referenceID+"/execution" || r.URL.Query().Get("receipt") != key || r.Header.Get("Authorization") != "Bearer mat_test" {
			t.Fatal("wrong receipt or task identity")
		}
		_, _ = w.Write([]byte(`{"note":"recorded at dispatch"}`))
	}, "", "execution", "receipt", referenceID, "--key", key)
	if err != nil || !strings.Contains(output, "recorded at dispatch") {
		t.Fatalf("receipt %q: %v", output, err)
	}
}
