package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/seeyon/agents/workspacefiles"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestSeeyonWorkspaceFileReportRetriesWithoutExecutingAgain(t *testing.T) {
	if !workspacefiles.Supported {
		t.Skip("workspace files unsupported")
	}
	for _, firstStatus := range []int{408, 429, 503, 403} {
		t.Run(http.StatusText(firstStatus), func(t *testing.T) {
			id, runtimeID := uuid.NewString(), uuid.NewString()
			root := t.TempDir()
			bundle := agentmemory.Bundle{Format: agentmemory.Format, AgentID: uuid.NewString(), WorkspaceID: uuid.NewString(), TaskID: id, Root: root, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano)}
			bundle.Seal()
			command := protocol.WorkspaceFileCommand{ID: id, AgentID: bundle.AgentID, WorkspaceID: bundle.WorkspaceID, Root: root, Path: ".agents/multica/memory", Action: "memory_sync", RuntimeID: runtimeID, ClaimToken: uuid.NewString(), ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), MemoryChecksum: strings.Repeat("a", 64), MemoryBundle: &bundle}
			var claims, permits, reports, permitsAtReport atomic.Int32
			var firstReport atomic.Pointer[[]byte]
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/claim"):
					claims.Add(1)
					_ = json.NewEncoder(w).Encode(command)
				case strings.HasSuffix(r.URL.Path, "/permit"):
					permits.Add(1)
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(r.URL.Path, "/report"):
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					if reports.Add(1) == 1 {
						var receipt protocol.WorkspaceFileReport
						if err := json.Unmarshal(body, &receipt); err != nil || receipt.ClaimToken != command.ClaimToken || receipt.MemorySync == nil || receipt.MemorySync.Checksum != command.MemoryChecksum || receipt.ErrorCode != "" {
							t.Errorf("expected receipt for completed sync, got %+v (%v)", receipt, err)
						}
						firstReport.Store(&body)
						permitsAtReport.Store(permits.Load())
						w.WriteHeader(firstStatus)
						return
					}
					if original := firstReport.Load(); original == nil || !bytes.Equal(body, *original) {
						t.Error("retry changed the original receipt")
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			d := &Daemon{client: NewClient(server.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil)), runtimeIndex: map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "pi"}}}
			d.handleSeeyonWorkspaceFile(context.Background(), runtimeID, id)
			wantReports := int32(2)
			if firstStatus == http.StatusForbidden {
				wantReports = 1
			}
			if claims.Load() != 1 || permits.Load() < 2 || permits.Load() != permitsAtReport.Load() || reports.Load() != wantReports {
				t.Fatalf("claims=%d permits=%d reports=%d (want %d reports)", claims.Load(), permits.Load(), reports.Load(), wantReports)
			}
		})
	}
}

func TestSeeyonWorkspaceFileClaimPermitAndReceipt(t *testing.T) {
	if !workspacefiles.NativeWrites {
		t.Skip("workspace files unsupported")
	}
	for _, scenario := range []string{"success", "revoked", "forged_runtime"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			original := "# Rules\nold"
			if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			runtimeID, id := uuid.NewString(), uuid.NewString()
			sum := sha256.Sum256([]byte(original))
			claimToken := uuid.NewString()
			var permits, reports atomic.Int32
			var receipt protocol.WorkspaceFileReport
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/claim"):
					claimedRuntime := runtimeID
					if scenario == "forged_runtime" {
						claimedRuntime = uuid.NewString()
					}
					_ = json.NewEncoder(w).Encode(protocol.WorkspaceFileCommand{ID: id, RuntimeID: claimedRuntime, AgentID: uuid.NewString(), WorkspaceID: uuid.NewString(), Root: root, Path: "AGENTS.md", Action: "write", Content: "# Rules\nnew", ExpectedChecksum: hex.EncodeToString(sum[:]), ClaimToken: claimToken, ExpiresAt: time.Now().Add(15 * time.Second).UnixMilli()})
				case strings.HasSuffix(r.URL.Path, "/permit"):
					permits.Add(1)
					var input map[string]string
					_ = json.NewDecoder(r.Body).Decode(&input)
					if input["claim_token"] != claimToken {
						t.Error("claim identity missing")
					}
					if scenario == "revoked" {
						w.WriteHeader(403)
					}
					_, _ = w.Write([]byte(`{"ok":true}`))
				case strings.HasSuffix(r.URL.Path, "/report"):
					reports.Add(1)
					_ = json.NewDecoder(r.Body).Decode(&receipt)
					_, _ = w.Write([]byte(`{"ok":true}`))
				default:
					t.Error("unexpected endpoint", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			d := &Daemon{client: NewClient(server.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil)), runtimeIndex: map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "pi"}}}
			d.handleSeeyonWorkspaceFile(context.Background(), runtimeID, id)
			actual, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "success":
				if string(actual) != "# Rules\nnew" || permits.Load() != 2 || reports.Load() != 1 || receipt.Result == nil || receipt.Result.Content != string(actual) {
					t.Fatalf("missing verified receipt: permits=%d reports=%d result=%+v", permits.Load(), reports.Load(), receipt)
				}
			case "revoked":
				if string(actual) != original || receipt.ErrorCode != "workspace_file_authorization_revoked" || receipt.Result != nil {
					t.Fatalf("revoked operation changed file: %+v", receipt)
				}
			case "forged_runtime":
				if string(actual) != original || reports.Load() != 0 || permits.Load() != 0 {
					t.Fatal("cross-runtime command reached filesystem")
				}
			}
		})
	}
}

func TestSeeyonMemorySyncUsesLibraryAndNeverFallsBack(t *testing.T) {
	root := t.TempDir()
	id := uuid.NewString()
	b := agentmemory.Bundle{Format: agentmemory.Format, AgentID: uuid.NewString(), WorkspaceID: uuid.NewString(), TaskID: id, Root: root, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), Entries: []agentmemory.Entry{{ID: uuid.NewString(), Kind: "experience", Scope: "agent", LoadMode: "on_demand", Title: "Exact knowledge", Content: "current saved bytes"}}}
	b.Entries[0].Checksum = agentmemory.Digest(b.Entries[0].Content)
	b.Seal()
	cmd := protocol.WorkspaceFileCommand{ID: id, AgentID: b.AgentID, WorkspaceID: b.WorkspaceID, Root: root, Path: ".agents/multica/memory", Action: "memory_sync", MemoryChecksum: strings.Repeat("a", 64), MemoryBundle: &b}
	count := 0
	permit := func(context.Context) error { count++; return nil }
	receipt, err := executeSeeyonMemorySync(context.Background(), cmd, permit)
	if err != nil || receipt == nil || receipt.Checksum != cmd.MemoryChecksum || !strings.Contains(receipt.IndexPath, "/library/runs/") {
		t.Fatalf("missing library receipt: %+v %v", receipt, err)
	}
	if count < 2 {
		t.Fatal("authorization fence absent")
	}
	blocked := t.TempDir()
	if err = os.WriteFile(filepath.Join(blocked, ".agents"), []byte("owned file"), 0600); err != nil {
		t.Fatal(err)
	}
	b.Root = blocked
	b.TaskID = uuid.NewString()
	b.Seal()
	cmd.ID = b.TaskID
	cmd.Root = blocked
	receipt, err = executeSeeyonMemorySync(context.Background(), cmd, permit)
	if err == nil || receipt != nil {
		t.Fatal("blocked workspace was falsely acknowledged or hidden by private fallback")
	}
}
