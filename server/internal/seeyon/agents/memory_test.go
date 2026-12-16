package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func memoryCall(t *testing.T, s *Service, method, path string, body any, status int, out any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	result := testutil.Call(t, s.Router().ServeHTTP, req).Want(status)
	if out != nil {
		result.JSON(out)
	}
}
func TestMemoryPublishedEditingOwnershipAndTombstones(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	pack.Files = []File{{Path: "profile/rules.md", Content: "Use pnpm for this project.", SHA256: Digest([]byte("Use pnpm for this project."))}, {Path: "knowledge/experience.md", Content: "Check the service port first.", SHA256: Digest([]byte("Check the service port first."))}}
	_, err := store.Publish(ctx, op, pack)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	listing := saved.Selection.ListingID
	var list memoryList
	memoryCall(t, service, "GET", "/memory?listing_id="+listing, nil, 200, &list)
	if len(list.Items) != 2 || !list.CanManage {
		t.Fatalf("unexpected imported memory: %+v", list)
	}
	entry := list.Items[0]
	input := memoryInput{Kind: entry.Kind, Title: entry.Title, Content: "Updated advice", LoadMode: entry.LoadMode, Status: "active", Checksum: entry.Checksum}
	var updated Memory
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, input, 200, &updated)
	if updated.Checksum == entry.Checksum || updated.Content != "Updated advice" {
		t.Fatalf("edit not saved: %+v", updated)
	}
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, input, 409, nil)
	h.actor.UserID = NewID()
	h.actor.WorkspaceAdmin = true
	memoryCall(t, service, "GET", "/memory?listing_id="+listing, nil, 200, &list)
	if list.CanManage || list.Items[0].CanEdit {
		t.Fatal("workspace admin was allowed to edit publisher memory")
	}
	input.Checksum = updated.Checksum
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, input, 403, nil)
	h.actor.WorkspaceID = NewID()
	memoryCall(t, service, "GET", "/memory?listing_id="+listing, nil, 404, nil)
	h.actor = Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}
	memoryCall(t, service, "DELETE", "/memory/"+entry.ID, map[string]string{"checksum": updated.Checksum}, 200, nil)
	memoryCall(t, service, "GET", "/memory?listing_id="+listing, nil, 200, &list)
	if len(list.Items) != 1 {
		t.Fatal("deleted seed memory reappeared")
	}
}

func TestMemoryPrivateExperienceFrozenPerTaskAndDisabledOnNextTask(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	fx.User(t, "Memory owner", "memory-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	rt := fx.Runtime(t, "Memory runtime")
	agent := fx.Agent(t, "Memory agent", rt)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, fx.WorkspaceID)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	input := memoryInput{AgentID: agent, Kind: "experience", Title: "构建排查", Content: "Check the lockfile before reinstalling.", Summary: "Inspect dependencies first", Tags: []string{"pnpm"}, LoadMode: "matched", Status: "active"}
	var entry Memory
	memoryCall(t, service, "POST", "/memory", input, 201, &entry)
	newTask := func() string {
		return fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "originator_user_id": fx.UserID, "accountable_user_id": fx.UserID})
	}
	task := newTask()
	b, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, task, "", "issue", "pnpm install failed", "/workspace", false)
	if err != nil || b == nil || len(b.Entries) != 1 || !b.Entries[0].Selected || !b.ValidDigest() {
		t.Fatalf("bad snapshot: %+v %v", b, err)
	}
	input.Content = "Use the revised build command."
	input.Checksum = entry.Checksum
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, input, 200, &entry)
	frozen, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, task, "", "issue", "different prompt", "/other", false)
	if err != nil || frozen.Checksum != b.Checksum || frozen.Entries[0].Content != b.Entries[0].Content {
		t.Fatalf("in-flight memory changed: %+v %v", frozen, err)
	}
	next, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, newTask(), "", "issue", "pnpm install failed", "/workspace", false)
	if err != nil || next.Entries[0].Content != input.Content {
		t.Fatalf("new task did not see edit: %+v %v", next, err)
	}
	input.Status = "disabled"
	input.Checksum = entry.Checksum
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, input, 200, &entry)
	empty, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, newTask(), "", "issue", "pnpm install failed", "/workspace", false)
	if err != nil || empty == nil || len(empty.Entries) != 0 {
		t.Fatalf("disabled memory not replaced with empty snapshot: %+v %v", empty, err)
	}
	memoryCall(t, service, "DELETE", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum}, 200, nil)
	empty, err = store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, newTask(), "", "issue", "pnpm install failed", "/workspace", false)
	if err != nil || empty == nil || len(empty.Entries) != 0 {
		t.Fatalf("deleted memory lost empty snapshot: %+v %v", empty, err)
	}
	h.actor.UserID = NewID()
	memoryCall(t, service, "GET", "/memory?agent_id="+agent, nil, 404, nil)
	h.actor.UserID = fx.UserID
	input.Kind = "rule"
	memoryCall(t, service, "POST", "/memory", input, 201, nil)
	q := db.New(store.Pool)
	_, err = resolveMemoryScope(ctx, q, Actor{UserID: fx.UserID, WorkspaceID: NewID()}, "", agent)
	if err == nil {
		t.Fatal("cross-workspace memory accessible")
	}
}

func TestMemoryValidationAndMatching(t *testing.T) {
	scope := memoryScope{Kind: "listing", ID: NewID()}
	good := memoryInput{Kind: "rule", Title: "SQL 规范", Content: "Use existing query patterns.", LoadMode: "always", Status: "active"}
	if _, err := validateMemory(good, scope); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*memoryInput){func(v *memoryInput) { v.Content = strings.Repeat("x", 32769) }, func(v *memoryInput) { v.Content = "Bearer abcdefghijklmnopqrstuvwxyz123456" }, func(v *memoryInput) { v.LoadMode = "surprise" }, func(v *memoryInput) { v.ProjectID = "not-uuid" }} {
		bad := good
		change(&bad)
		if _, err := validateMemory(bad, scope); err == nil {
			t.Fatalf("accepted invalid memory: %+v", bad)
		}
	}
	if !matchesMemory(Memory{Tags: []string{"LDAP"}}, "排查 ldap 登录失败") || matchesMemory(Memory{Tags: []string{"LDAP"}}, "修复页面布局") {
		t.Fatal("memory tags matching incorrect")
	}
}

func TestMemoryInstallationReceiptUsesFrozenFilesAndStableAgentIdentity(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	export := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	pack.Files = append(pack.Files, File{Path: "knowledge/experience.md", Content: "Use the recorded verification command.", SHA256: Digest([]byte("Use the recorded verification command."))})
	if _, err := store.Publish(ctx, export, pack); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, export.ID)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	service := &Service{Store: store, Host: &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}}
	project := fx.Project(t, "Scoped installation")
	for _, taskType := range []string{"issue", "chat"} {
		input := memoryInput{ListingID: saved.Selection.ListingID, ProjectID: project, TaskType: taskType, Kind: "rule", LoadMode: "always", Status: "active", Title: "Scoped " + taskType, Content: "Read the build output."}
		memoryCall(t, service, "POST", "/memory", input, 201, nil)
	}
	op := Operation{ID: NewID(), TaskID: NewID(), OwnerID: fx.UserID, WorkspaceID: fx.WorkspaceID, Selection: Selection{ListingID: saved.Selection.ListingID, Root: "/workspace"}}
	bundle, err := store.installationMemory(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	op.Context.MemoryBundle = bundle
	if bundle.AgentID != memoryInstallationAgentID(op) || len(bundle.Entries) == 0 {
		t.Fatalf("invalid installation memory: %+v", bundle)
	}
	files := InstallationMemoryFiles(op)
	receipt := Receipt{MemoryFiles: map[string]string{}}
	var index string
	for _, f := range files {
		if strings.HasSuffix(f.Path, "/index.md") {
			index = f.Content
		}
		receipt.MemoryFiles[f.Path] = f.SHA256
		if !strings.HasPrefix(f.Path, ".agents/multica/memory/"+bundle.AgentID+"/") {
			t.Fatal("wrong materialization namespace")
		}
	}
	for _, expected := range []string{"# Installed agent memory", "load: always", "Only for project " + project + ". Only for task type issue.", "Only for project " + project + ". Only for task type chat."} {
		if !strings.Contains(index, expected) {
			t.Fatalf("initial standalone index missing %q: %s", expected, index)
		}
	}
	if err = validateMemoryReceipt(op, receipt); err != nil {
		t.Fatal(err)
	}
	for p := range receipt.MemoryFiles {
		delete(receipt.MemoryFiles, p)
		break
	}
	if validateMemoryReceipt(op, receipt) == nil {
		t.Fatal("accepted incomplete memory materialization")
	}
}

func TestFrozenLegacyInstallationKeepsItsIndexReceipt(t *testing.T) {
	bundle := agentmemory.Bundle{AgentID: NewID(), WorkspaceID: NewID(), TaskID: NewID(), Format: agentmemory.Format}
	op := Operation{Context: Context{MemoryBundle: &bundle}}
	const oldIndex = "# Agent memory\n\nThis is the authorized memory snapshot for this task. Apply relevant experience only after checking current project facts. Workspace and user instructions still apply.\n\nNo active memory applies to this task.\n"
	receipt := Receipt{MemoryFiles: map[string]string{}}
	for _, file := range InstallationMemoryFiles(op) {
		receipt.MemoryFiles[file.Path] = file.SHA256
		if strings.HasSuffix(file.Path, "/index.md") {
			receipt.MemoryFiles[file.Path] = Digest([]byte(oldIndex))
		}
	}
	if err := validateMemoryReceipt(op, receipt); err != nil {
		t.Fatalf("pre-upgrade operation lost its original receipt: %v", err)
	}
}

func TestMemoryDeliveryReceiptRequiresExactTaskIdentityAndDigest(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	fx.User(t, "Delivery owner", "delivery-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	rt := fx.Runtime(t, "Delivery runtime", testutil.Cols{"metadata": `{"capabilities":["seeyon-agent-memory-v2"]}`})
	agent := fx.Agent(t, "Delivery agent", rt)
	task := fx.Task(t, agent, testutil.Cols{"originator_user_id": fx.UserID, "accountable_user_id": fx.UserID, "runtime_id": rt})
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, fx.WorkspaceID)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	input := memoryInput{AgentID: agent, Kind: "experience", Title: "Delivery proof", Content: "PRIVATE_BODY_NOT_IN_TRACE", LoadMode: "on_demand", Status: "active"}
	memoryCall(t, service, "POST", "/memory", input, 201, nil)
	var pending struct {
		Status      string                `json:"status"`
		CapturedAt  string                `json:"captured_at"`
		DeliveredAt string                `json:"delivered_at"`
		Checksum    string                `json:"checksum"`
		Entries     []memoryDeliveryEntry `json:"entries"`
	}
	memoryCall(t, service, "GET", "/memory/runs/"+task, nil, 200, &pending)
	if pending.Status != "pending" || pending.CapturedAt != "" || pending.DeliveredAt != "" || pending.Checksum != "" || pending.Entries == nil || len(pending.Entries) != 0 {
		t.Fatalf("incorrect pending trace: %+v", pending)
	}
	bundle, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, task, "", "issue", "", "/workspace", false)
	if err != nil {
		t.Fatal(err)
	}
	var trace struct {
		Status           string                `json:"status"`
		DeliveryLocation string                `json:"delivery_location"`
		DeliveredAt      string                `json:"delivered_at"`
		Entries          []memoryDeliveryEntry `json:"entries"`
	}
	memoryCall(t, service, "GET", "/memory/runs/"+task, nil, 200, &trace)
	if trace.Status != "prepared" || trace.DeliveredAt != "" || len(trace.Entries) != 1 {
		t.Fatalf("incorrect prepared trace: %+v", trace)
	}
	memoryCall(t, service, "POST", "/memory/runs/"+task+"/delivered", map[string]string{"checksum": bundle.Checksum}, 403, nil)
	h.actor.Human = false
	h.actor.AgentID = agent
	h.actor.TaskID = task
	memoryCall(t, service, "POST", "/memory/runs/"+task+"/delivered", map[string]string{"checksum": "bad"}, 409, nil)
	memoryCall(t, service, "POST", "/memory/runs/"+task+"/delivered", map[string]string{"checksum": bundle.Checksum, "delivery_location": "model_learned"}, 400, nil)
	memoryCall(t, service, "POST", "/memory/runs/"+task+"/delivered", map[string]string{"checksum": bundle.Checksum, "delivery_location": "execution"}, 200, nil)
	frozen, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, task, "", "issue", "", "/workspace", false)
	if err != nil || !frozen.ValidDigest() {
		t.Fatalf("receipt metadata corrupted immutable bundle: %v", err)
	}
	h.actor.Human = true
	fx.Exec(t, `UPDATE agent_task_queue SET status='completed' WHERE id=$1`, task)
	memoryCall(t, service, "GET", "/memory/runs/"+task, nil, 200, &trace)
	if trace.Status != "delivered" || trace.DeliveredAt == "" || trace.DeliveryLocation != "execution" {
		t.Fatalf("missing actual delivery trace: %+v", trace)
	}
	h.actor.UserID = NewID()
	memoryCall(t, service, "GET", "/memory/runs/"+task, nil, 404, nil)
	nextOwner := fx.User(t, "Next owner", "next-owner-"+NewID()+"@example.test")
	fx.Exec(t, `UPDATE agent SET owner_id=$2 WHERE id=$1`, agent, nextOwner)
	h.actor.UserID = nextOwner
	memoryCall(t, service, "GET", "/memory/runs/"+task, nil, 200, &trace)
	if len(trace.Entries) != 0 {
		t.Fatal("historical receipt exposed the previous owner's private titles")
	}
}

func TestMemoryRunPendingRequiresTaskWorkspaceAndAuthorizedViewer(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	fx.User(t, "Pending owner", "pending-owner-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	originator := fx.User(t, "Pending caller", "pending-caller-"+NewID()+"@example.test")
	runtime := fx.Runtime(t, "Pending runtime", testutil.Cols{"metadata": `{"capabilities":["seeyon-agent-memory-v2"]}`})
	agent := fx.Agent(t, "Pending agent", runtime)
	task := fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "originator_user_id": originator, "accountable_user_id": originator})
	host := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: host}
	memoryCall(t, service, "POST", "/memory", memoryInput{AgentID: agent, Kind: "experience", Title: "Pending guidance", Content: "Owner guidance"}, 201, nil)
	url := "/memory/runs/" + task
	for _, status := range []string{"queued", "dispatched", "running"} {
		fx.Exec(t, `UPDATE agent_task_queue SET status=$2 WHERE id=$1`, task, status)
		for _, viewer := range []string{fx.UserID, originator} {
			host.actor.UserID = viewer
			var trace struct {
				Status string `json:"status"`
			}
			memoryCall(t, service, "GET", url, nil, 200, &trace)
			if trace.Status != "pending" {
				t.Fatalf("task %s had trace %+v", status, trace)
			}
		}
	}
	host.actor.UserID = NewID()
	memoryCall(t, service, "GET", url, nil, 404, nil)
	host.actor.UserID = originator
	host.actor.WorkspaceID = NewID()
	memoryCall(t, service, "GET", url, nil, 404, nil)
	host.actor.WorkspaceID = fx.WorkspaceID
	memoryCall(t, service, "GET", "/memory/runs/"+NewID(), nil, 404, nil)
	for _, status := range []string{"completed", "failed", "cancelled"} {
		fx.Exec(t, `UPDATE agent_task_queue SET status=$2 WHERE id=$1`, task, status)
		memoryCall(t, service, "GET", url, nil, 404, nil)
	}
	// Cross-workspace execution does not receive this memory extension.
	receiver := fx.Workspace(t, "Pending receiver", "pending-receiver-"+NewID())
	sharedTask := fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "workspace_id": receiver, "originator_user_id": originator, "accountable_user_id": originator})
	host.actor.UserID = fx.UserID
	memoryCall(t, service, "GET", "/memory/runs/"+sharedTask, nil, 404, nil)
	host.actor.UserID = originator
	host.actor.WorkspaceID = receiver
	memoryCall(t, service, "GET", "/memory/runs/"+sharedTask, nil, 404, nil)
}

func TestMemoryRunPendingOnlyForEligibleAgents(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	fx.User(t, "Eligibility owner", "eligibility-owner-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	runtime := fx.Runtime(t, "Eligibility runtime", testutil.Cols{"metadata": `{"capabilities":["seeyon-agent-memory-v2"]}`})
	agent := fx.Agent(t, "Eligibility agent", runtime)
	task := fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "originator_user_id": fx.UserID, "accountable_user_id": fx.UserID})
	host := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: host}
	url := "/memory/runs/" + task
	// A plain Agent that has never used memory has nothing to prepare.
	memoryCall(t, service, "GET", url, nil, 404, nil)
	var entry Memory
	memoryCall(t, service, "POST", "/memory", memoryInput{AgentID: agent, Kind: "experience", Title: "Eligible guidance", Content: "Owner guidance"}, 201, &entry)
	memoryCall(t, service, "GET", url, nil, 200, nil)
	fx.Exec(t, `UPDATE agent SET kind='system' WHERE id=$1`, agent)
	memoryCall(t, service, "GET", url, nil, 404, nil)
	fx.Exec(t, `UPDATE agent SET kind='user' WHERE id=$1`, agent)
	fx.Exec(t, `UPDATE agent_runtime SET metadata='{"capabilities":["seeyon-agent-memory-v1"]}'::jsonb WHERE id=$1`, runtime)
	memoryCall(t, service, "GET", url, nil, 404, nil)
	fx.Exec(t, `UPDATE agent_runtime SET metadata='{"capabilities":["seeyon-agent-memory-v2"]}'::jsonb WHERE id=$1`, runtime)
	// Tombstones still require an empty snapshot to replace prior guidance.
	memoryCall(t, service, "DELETE", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum}, 200, nil)
	memoryCall(t, service, "GET", url, nil, 200, nil)
}

func TestMemoryLongLegacyImportPreservesEditableContent(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	content := strings.Repeat("较长历史规则，保留所有内容。\n", 2500)
	pack.Files = []File{{Path: "profile/rules.md", Content: content, SHA256: Digest([]byte(content))}}
	if _, err := store.Publish(ctx, op, pack); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	actor := Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID}
	scope, err := resolveMemoryScope(ctx, db.New(store.Pool), actor, saved.Selection.ListingID, "")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := listMemoryScope(ctx, db.New(store.Pool), actor, scope)
	if err != nil || len(entries) < 2 {
		t.Fatalf("long legacy not imported: %d %v", len(entries), err)
	}
	total := 0
	for _, e := range entries {
		total += len(e.Content)
		if !utf8.ValidString(e.Content) || len(e.Content) > agentmemory.MaxContentBytes || !e.CanEdit || e.LoadMode != "always" {
			t.Fatalf("bad long-memory segment: %+v", e)
		}
	}
	if total != len(content) || strings.Join(splitMemoryContent(content), "") != content {
		t.Fatal("legacy content lost")
	}
}
func TestMemoryInstallationFreezePreservesFirstSnapshot(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "running")
	op.TaskID = NewID()
	if err := store.UpdateOperation(ctx, op, "running"); err != nil {
		t.Fatal(err)
	}
	first := &agentmemory.Bundle{Format: agentmemory.Format, AgentID: NewID(), TaskID: op.TaskID, WorkspaceID: fx.WorkspaceID, CapturedAt: "2026-11-10T00:00:00Z", Entries: []agentmemory.Entry{}}
	first.Seal()
	saved, err := store.freezeInstallationMemory(ctx, op, first)
	if err != nil {
		t.Fatal(err)
	}
	second := *first
	second.CapturedAt = "2026-11-10T00:00:01Z"
	second.Seal()
	// A concurrent payload request or heartbeat loaded op before the freeze.
	// Its stale full-operation write must keep the snapshot already delivered.
	op.Stage = "materialize"
	if err = store.UpdateOperation(ctx, op, "running"); err != nil {
		t.Fatal(err)
	}
	repeated, err := store.freezeInstallationMemory(ctx, op, &second)
	if err != nil || saved.Checksum != repeated.Checksum {
		t.Fatalf("snapshot replaced by concurrent initializer: %+v %v", repeated, err)
	}
	current, err := store.Operation(ctx, op.ID)
	if err != nil || current.Stage != op.Stage || current.Context.MemoryBundle == nil || current.Context.MemoryBundle.Checksum != first.Checksum {
		t.Fatalf("state update lost progress or frozen memory: %+v %v", current, err)
	}
	op.State = "failed"
	if err = store.UpdateOperation(ctx, op, "running"); err != nil {
		t.Fatal(err)
	}
	op.State = "pending"
	op.Attempt++
	op.TaskID = ""
	if err = store.UpdateOperation(ctx, op, "failed"); err != nil {
		t.Fatal(err)
	}
	current, err = store.Operation(ctx, op.ID)
	if err != nil || current.Attempt != op.Attempt || current.Context.MemoryBundle == nil || current.Context.MemoryBundle.Checksum != first.Checksum {
		t.Fatalf("retry lost frozen memory: %+v %v", current, err)
	}
}
func TestMemoryMandatoryRulesBeyondInlineBudgetBecomeRequiredReads(t *testing.T) {
	entries := []agentmemory.Entry{
		{Kind: "rule", Selected: true, LoadMode: "always", Content: strings.Repeat("r", 5*1024)},
		{Kind: "rule", Selected: true, LoadMode: "matched", Content: strings.Repeat("r", 5*1024)},
	}
	selectMemoryRules(entries)
	if !entries[0].Selected || !entries[1].Selected || entries[0].RequiredRead || !entries[1].RequiredRead {
		t.Fatal("mandatory rule silently dropped or 8 KiB inline budget exceeded")
	}
	oversized := []agentmemory.Entry{
		{Kind: "rule", Selected: true, LoadMode: "always", Content: strings.Repeat("r", 20*1024)},
	}
	selectMemoryRules(oversized)
	if !oversized[0].Selected || !oversized[0].RequiredRead {
		t.Fatal("oversized single rule must remain selected as required_read, not inline or dropped")
	}
}

func TestMemoryExperienceSelectionIsBoundedAndPrefersAlways(t *testing.T) {
	entries := make([]agentmemory.Entry, 0, 30)
	for i := 0; i < 29; i++ {
		entries = append(entries, agentmemory.Entry{Kind: "experience", Title: "Matched", Summary: strings.Repeat("s", 1200), LoadMode: "matched", Selected: true})
	}
	entries = append(entries, agentmemory.Entry{Kind: "experience", Title: "Always", Summary: "Critical summary", LoadMode: "always", Selected: true})
	selectMemoryExperiences(entries)
	count, size := 0, 0
	for _, e := range entries {
		if e.Selected {
			count++
			size += len(e.Title) + len(e.Summary) + 128
		}
	}
	if !entries[len(entries)-1].Selected || count > agentmemory.DefaultInlineExperienceCount || size > agentmemory.DefaultInlineExperienceBytes || count == len(entries) {
		t.Fatalf("unbounded selection count=%d bytes=%d", count, size)
	}
}

func TestMemorySeedImportDoesNotGrowWhenPublishedSourceChanges(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	original := "Original reviewed experience."
	pack.Files = []File{{Path: "knowledge/experience.md", Content: original, SHA256: Digest([]byte(original))}}
	if _, err := store.Publish(ctx, op, pack); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	actor := Actor{WorkspaceID: fx.WorkspaceID, UserID: fx.UserID}
	q := db.New(store.Pool)
	scope, err := resolveMemoryScope(ctx, q, actor, saved.Selection.ListingID, "")
	if err != nil {
		t.Fatal(err)
	}
	first, err := listMemoryScope(ctx, q, actor, scope)
	if err != nil {
		t.Fatal(err)
	}
	next := storeOperation(t, store, fx, "awaiting_review")
	next.Selection.ListingID = saved.Selection.ListingID
	larger := strings.Repeat("New unreviewed additional details.\\n", 3000)
	pack.Files = []File{{Path: "knowledge/experience.md", Content: larger, SHA256: Digest([]byte(larger))}}
	if _, err = store.Publish(ctx, next, pack); err != nil {
		t.Fatal(err)
	}
	after, err := listMemoryScope(ctx, q, actor, scope)
	if err != nil || len(after) != 1 || after[0].Content != original || after[0].Checksum != first[0].Checksum {
		t.Fatalf("new package mutated reviewed memory: count=%d error=%v", len(after), err)
	}
}
