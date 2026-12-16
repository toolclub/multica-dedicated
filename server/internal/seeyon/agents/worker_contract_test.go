package agents

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
)

type fixedReleaseRepository struct {
	Repository
	content []byte
	sha     string
}

func (r fixedReleaseRepository) Release(context.Context, string, string, string) ([]byte, string, string, error) {
	return r.content, r.sha, "00000000-0000-4000-8000-000000000099", nil
}

// This fixture is emitted by the real Node installPackage workflow after real
// compose/setup/doctor execution against local repositories. It is not a Go
// imitation of the worker's receipt builder. Regenerate using the documented
// AGENT_PLAZA_CONTRACT_OUTPUT switch in assets/worker.test.mjs.
func TestActualNodeWorkerReceiptAcceptedByStrictHTTPContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/worker-installation-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Operation Operation       `json:"operation"`
		Package   Package         `json:"package"`
		SHA       string          `json:"package_sha256"`
		Base64    string          `json:"package_base64"`
		Receipt   json.RawMessage `json:"receipt"`
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	var receipt Receipt
	decoder := json.NewDecoder(bytes.NewReader(fixture.Receipt))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&receipt); err != nil {
		t.Fatalf("real Node receipt shape drifted: %v", err)
	}
	content, err := base64.StdEncoding.DecodeString(fixture.Base64)
	if err != nil || Digest(content) != fixture.SHA {
		t.Fatal("invalid golden package bytes")
	}
	s, m, h := testService(t)
	s.Store = fixedReleaseRepository{Repository: m, content: content, sha: fixture.SHA}
	op := fixture.Operation
	op.State = "running"
	op.Attempt = 1
	op.TaskID = NewID()
	op.SessionID = NewID()
	op.Context.ExecutorID = NewID()
	op.Selection.ListingID = NewID()
	m.ops[op.ID] = op
	actWorker(h, op)
	w := callAPI(t, s, "POST", "/operations/"+op.ID+"/report", map[string]any{"status": "completed", "receipt": fixture.Receipt})
	requireCode(t, w, 200)
	if m.ops[op.ID].State != "completed" || m.ops[op.ID].AgentID == "" {
		t.Fatal("real worker receipt did not lead to registration")
	}
}
func TestReceiptRequiresActualGuidanceAndTrustedComposeFiles(t *testing.T) {
	op := Operation{ID: NewID(), Selection: selectionFixture(), Context: Context{Provider: "codex"}}
	p := packageFixture()
	_, sha, _ := EncodePackage(p)
	s, _, _ := testService(t)
	for name, mutate := range map[string]func(*Receipt){
		"no materialized proof": func(r *Receipt) { r.MaterializedFiles = nil },
		"missing guidance":      func(r *Receipt) { delete(r.MaterializedFiles, ".agents/seeyon/agents/"+op.ID+"/AGENTS.md") },
		"invented guidance": func(r *Receipt) {
			r.MaterializedFiles[".agents/seeyon/agents/"+op.ID+"/AGENTS.md"] = Digest([]byte("other instructions"))
		},
		"missing bootstrap":     func(r *Receipt) { r.BootstrapFiles = nil },
		"other bootstrap":       func(r *Receipt) { r.BootstrapSHA256 = Digest([]byte("untrusted")) },
		"missing compose entry": func(r *Receipt) { delete(r.BootstrapFiles, ".agents/skills/workspace-compose/SKILL.md") },
		"wrong compose script": func(r *Receipt) {
			r.BootstrapFiles[".agents/skills/workspace-compose/scripts/workspace-compose.mjs"] = Digest([]byte("untrusted"))
		},
		"partial adapter": func(r *Receipt) {
			r.BootstrapFiles[".claude/skills/workspace-compose/SKILL.md"] = r.BootstrapFiles[".agents/skills/workspace-compose/SKILL.md"]
		},
		"unexpected file":     func(r *Receipt) { r.BootstrapFiles[".seeyon-ai/config.json"] = sha },
		"empty unknown proof": func(r *Receipt) { r.MaterializedFiles["undeclared"] = "" },
	} {
		t.Run(name, func(t *testing.T) {
			r := receiptFixture(op, p, sha)
			mutate(&r)
			if s.validateInstallationReceipt(context.Background(), op, p, sha, r) == nil {
				t.Fatal("incomplete or untrusted proof accepted")
			}
		})
	}
}
func TestCapabilityCannotShadowTrustedCompose(t *testing.T) {
	if AllowedPath("skills/workspace-compose/SKILL.md") {
		t.Fatal("publisher can shadow platform bootstrap skill")
	}
}
