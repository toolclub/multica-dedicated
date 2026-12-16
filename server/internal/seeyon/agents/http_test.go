package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

var testUser = NewID()
var testWorkspace = NewID()
var testRuntime = NewID()

// A repository double models state preconditions, not SQL implementation.
type memoryRepository struct {
	ops       map[string]Operation
	secrets   map[string][]byte
	bundle    Package
	published *Package
}

func memoryStore() *memoryRepository {
	return &memoryRepository{ops: map[string]Operation{}, secrets: map[string][]byte{}, bundle: packageFixture()}
}
func copyOperation(op Operation) Operation {
	raw, _ := json.Marshal(op)
	var out Operation
	_ = json.Unmarshal(raw, &out)
	return out
}
func (m *memoryRepository) CreateOperation(_ context.Context, op Operation) (Operation, bool, error) {
	for _, old := range m.ops {
		if old.OwnerID == op.OwnerID && old.Selection.RequestKey == op.Selection.RequestKey {
			return copyOperation(old), false, nil
		}
	}
	op.CreatedAt = time.Now()
	op.UpdatedAt = time.Now()
	m.ops[op.ID] = copyOperation(op)
	return op, true, nil
}
func (m *memoryRepository) Operation(_ context.Context, id string) (Operation, error) {
	op, ok := m.ops[id]
	if !ok {
		return op, problem(404, "not_found")
	}
	return copyOperation(op), nil
}
func (m *memoryRepository) Operations(_ context.Context, actor Actor) ([]Operation, error) {
	out := []Operation{}
	for _, op := range m.ops {
		if op.OwnerID == actor.UserID && op.WorkspaceID == actor.WorkspaceID {
			out = append(out, copyOperation(op))
		}
	}
	return out, nil
}
func (m *memoryRepository) UpdateOperation(_ context.Context, op Operation, allowed ...string) error {
	old, ok := m.ops[op.ID]
	if !ok {
		return problem(404, "not_found")
	}
	for _, state := range allowed {
		expectedAttempt := op.Attempt
		if op.State == "pending" && (state == "failed" || state == "cancelled") {
			expectedAttempt--
		}
		if old.State == state && old.Attempt == expectedAttempt {
			op.UpdatedAt = time.Now()
			m.ops[op.ID] = copyOperation(op)
			switch op.State {
			case "failed", "cancelled", "installed", "completed", "published":
				delete(m.secrets, op.ID)
			}
			return nil
		}
	}
	return problem(409, "operation_state_changed")
}
func (m *memoryRepository) AttachTask(_ context.Context, id, task string, attempt int) error {
	op := m.ops[id]
	if op.Attempt != attempt || (op.TaskID != "" && op.TaskID != task) {
		return problem(409, "operation_state_changed")
	}
	op.TaskID = task
	m.ops[id] = op
	return nil
}
func (m *memoryRepository) StoreSecret(_ context.Context, id string, attempt int, b []byte) error {
	if m.ops[id].Attempt != attempt || (m.ops[id].State != "pending" && m.ops[id].State != "running") {
		return problem(409, "operation_state_changed")
	}
	m.secrets[id] = append([]byte(nil), b...)
	return nil
}
func (m *memoryRepository) LoadSecret(_ context.Context, id string, attempt int) ([]byte, error) {
	if m.ops[id].Attempt != attempt {
		return nil, problem(404, "not_found")
	}
	return m.secrets[id], nil
}
func (m *memoryRepository) ClearSecret(_ context.Context, id string, attempt int) error {
	if m.ops[id].Attempt != attempt {
		return problem(409, "operation_state_changed")
	}
	delete(m.secrets, id)
	return nil
}
func (m *memoryRepository) Installations(context.Context, Actor) ([]Installation, error) {
	return []Installation{}, nil
}
func (m *memoryRepository) List(context.Context, Actor, CatalogFilter) ([]Listing, error) {
	return []Listing{}, nil
}
func (m *memoryRepository) Release(context.Context, string, string, string) ([]byte, string, string, error) {
	b, sha, err := EncodePackage(m.bundle)
	return b, sha, "00000000-0000-4000-8000-000000000099", err
}
func (m *memoryRepository) Publish(ctx context.Context, op Operation, p Package) (string, error) {
	if _, _, err := EncodePackage(p); err != nil {
		return "", err
	}
	m.published = &p
	op.State = "published"
	op.Draft = nil
	op.ReleaseID = NewID()
	return op.ReleaseID, m.UpdateOperation(ctx, op, "awaiting_review")
}
func (m *memoryRepository) Withdraw(context.Context, string, Actor) error { return nil }
func (m *memoryRepository) ListRoles(context.Context, Actor) ([]string, error) {
	return []string{}, nil
}
func (m *memoryRepository) UpdateRole(context.Context, Actor, string, string) error {
	return nil
}

type fakeHost struct {
	repository               *memoryRepository
	actor                    Actor
	startErr                 error
	registerErr              error
	lastPrompt               string
	starts                   int
	taskStatus               string
	afterWorkerAuthorization func()
}

func (h *fakeHost) Actor(*http.Request) (Actor, error) {
	if h.actor.UserID == "" {
		return h.actor, problem(401, "authentication_required")
	}
	return h.actor, nil
}
func (h *fakeHost) Options(context.Context, Actor, string) (any, error) {
	return map[string]any{"runtimes": []any{}, "agents": []any{}}, nil
}
func (h *fakeHost) AuthorizeSelection(_ *http.Request, _ Actor, _ Selection, _ string) (Context, error) {
	return Context{Provider: "codex", DaemonID: NewID(), Blueprint: packageFixture().Agent}, nil
}
func (h *fakeHost) PrepareOperation(*http.Request, Actor, Operation) (TaskRef, error) {
	return TaskRef{SessionID: NewID(), AgentID: NewID()}, nil
}
func (h *fakeHost) StartOperation(_ *http.Request, _ Actor, _ Operation, prompt string) (TaskRef, error) {
	h.starts++
	h.lastPrompt = prompt
	return TaskRef{TaskID: NewID()}, h.startErr
}
func (h *fakeHost) AuthorizeWorker(_ context.Context, a Actor, op Operation) error {
	if a.Human || a.UserID != op.OwnerID || a.TaskID != op.TaskID || a.AgentID != op.Context.ExecutorID {
		return problem(404, "not_found")
	}
	if h.afterWorkerAuthorization != nil {
		h.afterWorkerAuthorization()
	}
	return nil
}
func (h *fakeHost) TaskStatus(context.Context, Operation) (string, error) { return h.taskStatus, nil }
func (h *fakeHost) Register(ctx context.Context, _ Actor, op Operation, _ Package, _ Receipt) (string, error) {
	if h.registerErr != nil {
		return "", h.registerErr
	}
	op.State = "completed"
	op.AgentID = NewID()
	return op.AgentID, h.repository.UpdateOperation(ctx, op, "installed")
}
func (h *fakeHost) Cancel(context.Context, Actor, Operation) error { return nil }
func testService(t *testing.T) (*Service, *memoryRepository, *fakeHost) {
	t.Helper()
	m := memoryStore()
	h := &fakeHost{repository: m, actor: Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}}
	box, err := secretbox.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := EmbeddedBootstrap()
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Store: m, Host: h, Sealer: box, Bootstrap: bootstrap}, m, h
}
func callAPI(t *testing.T, s *Service, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var b []byte
	var err error
	if body != nil {
		b, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	return w
}
func requireCode(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("status %d, want %d: %s", w.Code, code, w.Body.String())
	}
}
func selectionFixture() Selection {
	return Selection{WorkspaceID: testWorkspace, RuntimeID: testRuntime, Root: "/work/workspace-v8", Name: "Portable Reviewer", RequestKey: NewID(), ProductLine: "v8", InstallMode: "new", FullAccess: true}
}
func startInstallation(t *testing.T, s *Service, c *GitLabCredentials) (Selection, Operation) {
	t.Helper()
	input := selectionFixture()
	w := callAPI(t, s, "POST", "/"+NewID()+"/install", startRequest{Selection: input, GitLab: c})
	requireCode(t, w, 201)
	var op Operation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
		t.Fatal(err)
	}
	return input, op
}
func actWorker(h *fakeHost, op Operation) {
	h.actor = Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID, TaskID: op.TaskID, AgentID: op.Context.ExecutorID}
}

func TestInstallationCredentialsStayOutOfOperationAndPrompt(t *testing.T) {
	s, m, h := testService(t)
	token := "synthetic-secret-value-only-for-test"
	_, op := startInstallation(t, s, &GitLabCredentials{Server: "http://gitlab.example.test", User: "alice", Token: token})
	raw, _ := json.Marshal(op)
	if strings.Contains(string(raw), token) || strings.Contains(h.lastPrompt, token) || bytes.Contains(m.secrets[op.ID], []byte(token)) {
		t.Fatal("plaintext credential escaped encrypted channel")
	}
	w := callAPI(t, s, "GET", "/operations/"+op.ID+"/credentials", nil)
	requireCode(t, w, 403)
	actWorker(h, op)
	w = callAPI(t, s, "GET", "/operations/"+op.ID+"/payload", nil)
	requireCode(t, w, 200)
	if strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), "gitlab") {
		t.Fatal("payload exposes credentials")
	}
	w = callAPI(t, s, "GET", "/operations/"+op.ID+"/credentials", nil)
	requireCode(t, w, 200)
	if !strings.Contains(w.Body.String(), token) {
		t.Fatal("authorized worker did not receive credential")
	}
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/credentials/consumed", map[string]any{}), 200)
	if len(m.secrets[op.ID]) != 0 {
		t.Fatal("consumed credential retained")
	}
}
func TestCredentialAndSelectionPreconditions(t *testing.T) {
	for name, mutate := range map[string]func(*startRequest, *Service){"full access": func(r *startRequest, _ *Service) { r.FullAccess = false }, "relative path": func(r *startRequest, _ *Service) { r.Root = "relative/path" }, "url credentials": func(r *startRequest, _ *Service) { r.GitLab.Server = "https://alice:secret@gitlab.test" }, "token newline": func(r *startRequest, _ *Service) { r.GitLab.Token = "abc\ndef" }} {
		t.Run(name, func(t *testing.T) {
			s, _, _ := testService(t)
			r := startRequest{Selection: selectionFixture(), GitLab: &GitLabCredentials{Server: "https://gitlab.test", User: "alice", Token: "test-secret"}}
			mutate(&r, s)
			requireCode(t, callAPI(t, s, "POST", "/"+NewID()+"/install", r), 400)
		})
	}
	s, m, _ := testService(t)
	s.Sealer = nil
	r := startRequest{Selection: selectionFixture(), GitLab: &GitLabCredentials{Server: "https://gitlab.test", User: "alice", Token: "test-secret"}}
	requireCode(t, callAPI(t, s, "POST", "/"+NewID()+"/install", r), 503)
	if len(m.ops) != 0 {
		t.Fatal("created operation without encryption")
	}
}
func TestIdempotentStartRejectsRequestReuse(t *testing.T) {
	s, _, h := testService(t)
	input, op := startInstallation(t, s, nil)
	input.ListingID = op.Selection.ListingID
	requireCode(t, callAPI(t, s, "POST", "/"+input.ListingID+"/install", input), 200)
	if h.starts != 1 {
		t.Fatal("duplicate operation launched")
	}
	input.Root = "/another/path"
	requireCode(t, callAPI(t, s, "POST", "/"+input.ListingID+"/install", input), 409)
}
func TestOperationOwnerAndTaskIsolation(t *testing.T) {
	s, _, h := testService(t)
	_, op := startInstallation(t, s, nil)
	h.actor.UserID = NewID()
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID, nil), 404)
	actWorker(h, op)
	h.actor.TaskID = NewID()
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID+"/payload", nil), 404)
	actWorker(h, op)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true}), 403)
}
func TestInstallationNeedsVerifiedReceiptAndRegistration(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	actWorker(h, op)
	w := callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed"})
	requireCode(t, w, 400)
	p := m.bundle
	_, sha, _ := EncodePackage(p)
	receipt := receiptFixture(op, p, sha)
	h.registerErr = problem(409, "agent_name_conflict")
	w = callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Receipt: &receipt})
	requireCode(t, w, 200)
	stored := m.ops[op.ID]
	if stored.State != "installed" || stored.ErrorCode != "agent_name_conflict" {
		t.Fatalf("incorrect pending registration %+v", stored)
	}
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	h.registerErr = nil
	w = callAPI(t, s, "POST", "/operations/"+op.ID+"/register", map[string]string{"name": "Unique Agent"})
	requireCode(t, w, 200)
	if m.ops[op.ID].State != "completed" || m.ops[op.ID].AgentID == "" {
		t.Fatal("receipt did not register Agent")
	}
}
func TestRetryChangesTaskAndRejectsOldWorker(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	actWorker(h, op)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "failed", ErrorCode: "my token is not a safe error"}), 200)
	if m.ops[op.ID].ErrorCode != "local_operation_failed" {
		t.Fatal("untrusted error leaked")
	}
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	h.taskStatus = "cancelled"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/retry", map[string]any{}), 200)
	next := m.ops[op.ID]
	if next.Attempt != 2 || next.TaskID == op.TaskID {
		t.Fatal("retry reused task identity")
	}
	actWorker(h, op)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "failed"}), 404)
}
func TestInstallReportKeepsSafeRepositoryPathsUntilRetry(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	actWorker(h, op)
	w := callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{
		Status: "failed", ErrorCode: "workspace_compose_failed",
		MissingRepositories: []string{"repos/required", "repos/required", "/private/home", "../escape", "https://example.com/repo", "repos/glpat-abcdefghijklmnopqrst"},
		WorkspaceConflicts: []WorkspaceConflict{
			{Path: ".cursor/mcp.json", Reason: "cursor-project-mcp-conflict"},
			{Path: "repos/retained/.codegraph", Reason: "tracked-project-artifact-preserved"},
			{Path: "/private/path", Reason: "tracked-project-artifact-preserved"},
			{Path: "settings.json", Reason: "unrecognized"},
		},
	})
	requireCode(t, w, 200)
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	w = callAPI(t, s, "GET", "/operations/"+op.ID, nil)
	requireCode(t, w, 200)
	var got Operation
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.MissingRepositories) != 1 || got.MissingRepositories[0] != "repos/required" {
		t.Fatalf("unexpected operation diagnostics: %s", w.Body.String())
	}
	if len(got.WorkspaceConflicts) != 2 || got.WorkspaceConflicts[0].Path != ".cursor/mcp.json" || got.WorkspaceConflicts[1].Path != "repos/retained/.codegraph" {
		t.Fatalf("unexpected conflict diagnostics: %+v", got.WorkspaceConflicts)
	}
	h.taskStatus = "cancelled"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/retry", map[string]any{}), 200)
	if len(m.ops[op.ID].MissingRepositories) != 0 || len(m.ops[op.ID].WorkspaceConflicts) != 0 {
		t.Fatal("retry retained stale diagnostics")
	}
}
func TestPublishRequiresReviewAndRehashesEditedDraft(t *testing.T) {
	s, m, h := testService(t)
	input := selectionFixture()
	input.SourceID = NewID()
	w := callAPI(t, s, "POST", "/prepare", input)
	requireCode(t, w, 201)
	var op Operation
	_ = json.Unmarshal(w.Body.Bytes(), &op)
	actWorker(h, op)
	draft := packageFixture()
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &draft}), 200)
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": false}), 400)
	draft.Files[0].Content += "Reviewed reusable guidance.\n"
	w = callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true, "draft": draft})
	requireCode(t, w, 200)
	if m.published == nil || m.published.Files[0].SHA256 != Digest([]byte(draft.Files[0].Content)) {
		t.Fatal("reviewed content hash not recomputed")
	}
}
func TestCancelledOperationCannotAcceptDelayedReport(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/cancel", map[string]any{}), 200)
	actWorker(h, op)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "failed"}), 409)
	if m.ops[op.ID].State != "cancelled" {
		t.Fatal("delayed report changed cancellation")
	}
}
func TestCompletedTaskWithoutReceiptIsFailure(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	h.taskStatus = "completed"
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID, nil), 200)
	if m.ops[op.ID].State != "failed" {
		t.Fatal("chat completion counted as success")
	}
}
func TestReportStageAndBodyValidation(t *testing.T) {
	s, _, h := testService(t)
	_, op := startInstallation(t, s, nil)
	actWorker(h, op)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "running", Stage: "compose"}), 200)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "running", Stage: "secret value"}), 400)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", map[string]any{"status": "completed", "credentials": "unexpected"}), 400)
}

func TestAuthenticatedReadEndpointsAndTrustedWorker(t *testing.T) {
	s, _, h := testService(t)
	bundle, err := EmbeddedBootstrap()
	if err != nil {
		t.Fatal(err)
	}
	s.Bootstrap = bundle
	for _, path := range []string{"/", "/options?workspace_id=" + testWorkspace, "/operations", "/installations"} {
		requireCode(t, callAPI(t, s, "GET", path, nil), 200)
	}
	requireCode(t, callAPI(t, s, "GET", "/?q="+strings.Repeat("a", 201), nil), 400)
	requireCode(t, callAPI(t, s, "GET", "/options?workspace_id=invalid", nil), 400)
	for _, path := range []string{"/worker.mjs", "/bootstrap/workspace-compose.skill"} {
		w := callAPI(t, s, "GET", path, nil)
		requireCode(t, w, 200)
		if Digest(w.Body.Bytes()) != w.Header().Get("X-Content-SHA256") {
			t.Fatal("download hash missing or inconsistent")
		}
	}
	s.Bootstrap = nil
	requireCode(t, callAPI(t, s, "GET", "/bootstrap/workspace-compose.skill", nil), 503)
	h.actor = Actor{}
	for _, path := range []string{"/", "/options?workspace_id=" + testWorkspace, "/operations", "/installations", "/worker.mjs", "/bootstrap/workspace-compose.skill"} {
		requireCode(t, callAPI(t, s, "GET", path, nil), 401)
	}
}
func TestMalformedAndUnknownSelectionCannotDispatch(t *testing.T) {
	s, _, h := testService(t)
	for _, raw := range []string{`{"workspace_id":`, `{} {}`, `{"gitlab":{"token":"private"},"unexpected":true}`} {
		r := httptest.NewRequest("POST", "/prepare", strings.NewReader(raw))
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, r)
		requireCode(t, w, 400)
	}
	for name, mutate := range map[string]func(*Selection){"workspace": func(s *Selection) { s.WorkspaceID = "bad" }, "runtime": func(s *Selection) { s.RuntimeID = "bad" }, "request": func(s *Selection) { s.RequestKey = "bad" }, "helper": func(s *Selection) { s.HelperID = "bad" }, "source": func(s *Selection) { s.SourceID = "bad" }, "listing": func(s *Selection) { s.ListingID = "bad" }, "project": func(s *Selection) { s.ProjectID = "bad" }, "name": func(s *Selection) { s.Name = "" }, "role": func(s *Selection) { s.Role = "other" }, "memory": func(s *Selection) { s.MemoryMode = "upload_raw" }, "product": func(s *Selection) { s.ProductLine = "../../v8" }, "mode": func(s *Selection) { s.InstallMode = "overwrite" }, "model": func(s *Selection) { s.Model = "model\nsecret" }, "root control": func(s *Selection) { s.Root = "/work/\u200bsecret" }, "target": func(s *Selection) { s.TargetAgentID = NewID() }} {
		t.Run(name, func(t *testing.T) {
			input := selectionFixture()
			input.SourceID = NewID()
			mutate(&input)
			requireCode(t, callAPI(t, s, "POST", "/prepare", input), 400)
		})
	}
	if h.starts != 0 {
		t.Fatal("invalid request launched a worker")
	}
}
func TestFailedDispatchPreservesRetryableOperationAndErasesSecret(t *testing.T) {
	s, m, h := testService(t)
	h.startErr = problem(503, "runtime_offline")
	input := selectionFixture()
	w := callAPI(t, s, "POST", "/"+NewID()+"/install", startRequest{Selection: input, GitLab: &GitLabCredentials{Server: "https://gitlab.test", User: "alice", Token: "private-test-value"}})
	requireCode(t, w, 503)
	if len(m.ops) != 1 {
		t.Fatal("failed operation missing")
	}
	for _, op := range m.ops {
		if op.State != "failed" || op.ErrorCode != "execution_start_failed" || len(m.secrets[op.ID]) != 0 {
			t.Fatalf("failed dispatch left invalid state %+v", op)
		}
	}
}
func TestCredentialsRequireActiveInstallAndRejectTamperedCiphertext(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	actWorker(h, op)
	w := callAPI(t, s, "GET", "/operations/"+op.ID+"/credentials", nil)
	requireCode(t, w, 200)
	if !strings.Contains(w.Body.String(), `"gitlab":null`) {
		t.Fatal("missing credentials not represented explicitly")
	}
	m.secrets[op.ID] = []byte("bad ciphertext")
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID+"/credentials", nil), 409)
	s.Sealer = nil
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID+"/credentials", nil), 503)
	saved := m.ops[op.ID]
	saved.State = "installed"
	m.ops[op.ID] = saved
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID+"/credentials", nil), 409)
}
func TestExportRejectsPrivateDraftAndPublishEditsAreRechecked(t *testing.T) {
	s, m, h := testService(t)
	input := selectionFixture()
	input.SourceID = NewID()
	w := callAPI(t, s, "POST", "/prepare", input)
	requireCode(t, w, 201)
	var op Operation
	_ = json.Unmarshal(w.Body.Bytes(), &op)
	actWorker(h, op)
	draft := packageFixture()
	draft.Agent.Instructions = "Never share /Users/alice/private"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &draft}), 422)
	if m.ops[op.ID].Draft != nil {
		t.Fatal("private draft persisted")
	}
	draft = packageFixture()
	draft.Requirements.ProductLine = "comi"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &draft}), 409)
	draft = packageFixture()
	draft.Files[0].SHA256 = "invalid"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &draft}), 400)
	draft = packageFixture()
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &draft}), 200)
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	draft.Files[0].Content += "\npassword: private-test-value"
	w = callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true, "draft": draft})
	requireCode(t, w, 422)
	if strings.Contains(w.Body.String(), "private-test-value") {
		t.Fatal("scanner error returned secret value")
	}
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true, "name": strings.Repeat("a", 65)}), 400)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true, "platforms": []string{"invalid"}}), 400)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true}), 200)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/publish", map[string]any{"approved": true}), 200)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/cancel", map[string]any{}), 409)
}
func TestRetryWaitsForPreviousTaskAndWrongStateCannotRetry(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/retry", map[string]any{}), 409)
	stored := m.ops[op.ID]
	stored.State = "failed"
	m.ops[op.ID] = stored
	h.taskStatus = "running"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/retry", map[string]any{}), 409)
	if m.ops[op.ID].Attempt != 1 {
		t.Fatal("active task superseded")
	}
	h.taskStatus = "cancelled"
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/retry", map[string]any{"gitlab": map[string]string{"server": "file:///private", "user": "u", "token": "t"}}), 400)
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/retry", map[string]any{"gitlab": map[string]string{"server": "https://gitlab.test", "user": "u", "token": "synthetic-token"}}), 200)
}
func TestMissingPlazaReceiptPreservesTerminalReason(t *testing.T) {
	for status, code := range map[string]string{"failed": "execution_failed_before_receipt", "cancelled": "execution_cancelled_before_receipt", "completed": "execution_ended_without_receipt"} {
		t.Run(status, func(t *testing.T) {
			s, m, h := testService(t)
			_, op := startInstallation(t, s, nil)
			h.taskStatus = status
			requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID, nil), 200)
			if got := m.ops[op.ID]; got.State != "failed" || got.ErrorCode != code {
				t.Fatalf("state=%s code=%s", got.State, got.ErrorCode)
			}
		})
	}
}

func TestOperationTimeoutAndInvalidIDs(t *testing.T) {
	s, m, _ := testService(t)
	_, op := startInstallation(t, s, nil)
	stored := m.ops[op.ID]
	stored.UpdatedAt = time.Now().Add(-25 * time.Hour)
	m.ops[op.ID] = stored
	requireCode(t, callAPI(t, s, "GET", "/operations/"+op.ID, nil), 200)
	if m.ops[op.ID].ErrorCode != "operation_timeout" {
		t.Fatal("abandoned operation did not expire")
	}
	requireCode(t, callAPI(t, s, "GET", "/operations/not-an-id", nil), 400)
	requireCode(t, callAPI(t, s, "POST", "/invalid/withdraw", map[string]any{}), 400)
	requireCode(t, callAPI(t, s, "POST", "/"+NewID()+"/withdraw", map[string]any{}), 200)
}
func TestUpdatePayloadPinsPriorReleaseAndDoesNotResetInstalledState(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	stored := m.ops[op.ID]
	stored.Context.PreviousReleaseID = NewID()
	stored.Context.PreviousOperationID = NewID()
	stored.Selection.TargetAgentID = NewID()
	stored.State = "installed"
	m.ops[op.ID] = stored
	actWorker(h, stored)
	w := callAPI(t, s, "GET", "/operations/"+op.ID+"/payload", nil)
	requireCode(t, w, 200)
	if !strings.Contains(w.Body.String(), "previous_package_sha256") || m.ops[op.ID].State != "installed" {
		t.Fatal("update payload lost provenance or regressed state")
	}
}

func TestRequestReplaySurvivesRegistrationSelectionUpdates(t *testing.T) {
	s, m, h := testService(t)
	input, op := startInstallation(t, s, nil)
	saved := m.ops[op.ID]
	saved.Selection.ProjectID = NewID()
	saved.Selection.Name = "Renamed at registration"
	saved.State = "completed"
	m.ops[op.ID] = saved
	requireCode(t, callAPI(t, s, "POST", "/"+op.Selection.ListingID+"/install", input), 200)
	if h.starts != 1 {
		t.Fatal("completed request replay launched again")
	}
}

func TestCredentialHTTPUsesAuthenticatedAttempt(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		status       int
	}{{"GET", "/credentials", 404}, {"POST", "/credentials/consumed", 409}} {
		t.Run(tc.path, func(t *testing.T) {
			s, m, h := testService(t)
			_, op := startInstallation(t, s, nil)
			actWorker(h, op)
			nextSecret := []byte("replacement-encrypted-credential")
			h.afterWorkerAuthorization = func() {
				next := m.ops[op.ID]
				next.Attempt++
				next.TaskID = NewID()
				next.SessionID = NewID()
				m.ops[op.ID] = next
				m.secrets[op.ID] = append([]byte(nil), nextSecret...)
			}
			var body any
			if tc.method == "POST" {
				body = map[string]any{}
			}
			w := callAPI(t, s, tc.method, "/operations/"+op.ID+tc.path, body)
			requireCode(t, w, tc.status)
			if !bytes.Equal(m.secrets[op.ID], nextSecret) {
				t.Fatal("stale authorized endpoint changed newer credential")
			}
			if bytes.Contains(w.Body.Bytes(), nextSecret) {
				t.Fatal("stale endpoint exposed newer credential")
			}
		})
	}
}

func TestReportResponseDoesNotRepeatPrivateDraftOrSourceSkills(t *testing.T) {
	s, m, h := testService(t)
	input := selectionFixture()
	input.SourceID = NewID()
	w := callAPI(t, s, "POST", "/prepare", input)
	requireCode(t, w, 201)
	var op Operation
	_ = json.Unmarshal(w.Body.Bytes(), &op)
	saved := m.ops[op.ID]
	saved.Context.PlatformFiles = packageFixture().Files
	m.ops[op.ID] = saved
	actWorker(h, saved)
	draft := packageFixture()
	w = callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &draft})
	requireCode(t, w, 200)
	if strings.Contains(w.Body.String(), "platform_files") || strings.Contains(w.Body.String(), `"draft"`) {
		t.Fatal("worker report response duplicates private package")
	}
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	w = callAPI(t, s, "GET", "/operations/"+op.ID, nil)
	requireCode(t, w, 200)
	if !strings.Contains(w.Body.String(), `"draft"`) || strings.Contains(w.Body.String(), "platform_files") {
		t.Fatal("private review detail lost draft or duplicates source files")
	}
}

func (m *memoryRepository) CompletionGuard(context.Context, string) (func(), error) {
	return func() {}, nil
}
func (m *memoryRepository) ReconcileOperation(ctx context.Context, op Operation) (Operation, error) {
	err := m.UpdateOperation(ctx, op, "pending", "running")
	var api *APIError
	if err != nil && !(errors.As(err, &api) && api.Code == "operation_state_changed") {
		return Operation{}, err
	}
	return m.Operation(ctx, op.ID)
}

func TestCompletionReportSurvivesTerminalTaskObservationAfterAuthorization(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	s, _, h := testService(t)
	s.Store = store
	op := storeOperation(t, store, fx, "running")
	op.TaskID, op.Context.ExecutorID = NewID(), NewID()
	if err := store.UpdateOperation(context.Background(), op, "running"); err != nil {
		t.Fatal(err)
	}
	actWorker(h, op)
	authorizations := 0
	h.afterWorkerAuthorization = func() {
		authorizations++
		if authorizations == 1 {
			return
		}
		worker := h.actor
		h.actor = Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID, Human: true}
		h.taskStatus = "completed"
		response := callAPI(t, s, "GET", "/operations/"+op.ID, nil)
		requireCode(t, response, 200)
		var observed Operation
		if err := json.Unmarshal(response.Body.Bytes(), &observed); err != nil {
			t.Fatal(err)
		}
		if observed.State != "running" {
			t.Fatalf("GET rejected admitted completion: %s", observed.State)
		}
		h.actor = worker
	}
	draft := packageFixture()
	requireCode(t, callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed", Draft: &draft}), 200)
	saved, err := store.Operation(context.Background(), op.ID)
	if err != nil || saved.State != "awaiting_review" {
		t.Fatalf("completion not persisted: %s %v", saved.State, err)
	}
}

type guardedRepositoryProbe struct {
	Repository
	calls int
}

func (p *guardedRepositoryProbe) CompletionGuard(ctx context.Context, id string) (func(), error) {
	p.calls++
	return p.Repository.CompletionGuard(ctx, id)
}
func TestUnauthorizedCompletionNeverAcquiresGuard(t *testing.T) {
	s, m, h := testService(t)
	_, op := startInstallation(t, s, nil)
	probe := &guardedRepositoryProbe{Repository: m}
	s.Store = probe
	h.actor = Actor{UserID: NewID(), WorkspaceID: op.WorkspaceID, TaskID: NewID(), AgentID: NewID()}
	response := callAPI(t, s, "POST", "/operations/"+op.ID+"/report", reportRequest{Status: "completed"})
	requireCode(t, response, 404)
	if probe.calls != 0 {
		t.Fatal("unauthorized caller acquired completion guard")
	}
}
