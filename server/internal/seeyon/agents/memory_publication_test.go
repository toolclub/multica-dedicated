package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPublishReviewedExperienceSelection(t *testing.T) {
	h, fx, actor, rt, _ := hostFixture(t)
	store := h.Store
	fx.Cleanup(t, "DELETE FROM seeyon_agent_memory WHERE workspace_id=$1", fx.WorkspaceID)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_listing WHERE source_workspace_id=$1", fx.WorkspaceID)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_release WHERE listing_id IN (SELECT id FROM seeyon_agent_listing WHERE source_workspace_id=$1)", fx.WorkspaceID)
	ctx := context.Background()
	source := fx.Agent(t, "private source", rt)

	q := db.New(store.Pool)
	var refs []PublicationMemoryRef
	var sourceRows []Memory
	for i := 0; i < 510; i++ {
		m := Memory{ID: NewID(), Scope: "agent", AgentID: source, UpdatedBy: fx.UserID, Kind: "experience", Title: fmt.Sprintf("检验｜主题 %03d", i), Summary: "适用条件", Category: "检验", Content: fmt.Sprintf("原文 %03d", i), Tags: []string{"检验"}, Status: "active", LoadMode: "on_demand", SourceType: "upload", SourceEvidence: "private evidence", SourceTaskID: NewID(), SourceFile: "private.zip"}
		if i >= 100 {
			m.Status = "searchable"
		}
		m.Checksum = memoryChecksum(m)
		sourceRows = append(sourceRows, m)
		refs = append(refs, PublicationMemoryRef{m.ID, m.Checksum})
	}
	batch, _ := json.Marshal(sourceRows)
	fx.Exec(t, "INSERT INTO seeyon_agent_memory(id,workspace_id,scope,scope_id,data,checksum) SELECT (m->>'id')::uuid,$1,'agent',$2,m,m->>'checksum' FROM jsonb_array_elements($3::jsonb) m", fx.WorkspaceID, source, batch)
	op := storeOperation(t, store, fx, "awaiting_review")
	op.Selection.SourceID = source
	op.Selection.MemoryEntries = &refs
	_, err := store.Publish(ctx, op, packageFixture())
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope := memoryScope{Kind: "listing", ID: saved.Selection.ListingID, Owner: fx.UserID}
	list := func() map[string]Memory {
		t.Helper()
		list, err := listMemoryScope(ctx, q, actor, scope)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]Memory{}
		for _, m := range list {
			if m.SourceType == "published_experience" {
				out[m.Title] = m
			}
		}
		return out
	}
	rows := list()
	if len(rows) != 510 {
		t.Fatal(len(rows))
	}
	assertLargeExperienceInstall(t, h, fx, actor, rt, saved, rows)
	for _, m := range rows {
		if m.SourceTaskID != "" || m.AgentID != "" || m.SourceEvidence != "" || m.SourceFile != "" || m.LoadMode != "on_demand" || m.Category != "检验" || m.Status != "active" {
			t.Fatalf("invalid public projection: %s", m.Title)
		}
	}
	publish := func(selected *[]PublicationMemoryRef) error {
		next := storeOperation(t, store, fx, "awaiting_review")
		next.Selection.ListingID = scope.ID
		next.Selection.SourceID = source
		next.Selection.MemoryEntries = selected
		_, err := store.Publish(ctx, next, packageFixture())
		return err
	}
	if err := publish(nil); err != nil || len(list()) != 510 {
		t.Fatalf("legacy publish: %v", err)
	}
	stale := []PublicationMemoryRef{refs[0]}
	stale[0].Checksum = strings.Repeat("0", 64)
	if err := publish(&stale); err == nil || len(list()) != 510 {
		t.Fatal("stale selection committed")
	}
	// A fresh checksum from another agent must not grant cross-agent access.
	other := fx.Agent(t, "another source", rt)
	foreign := sourceRows[1]
	foreign.ID = NewID()
	foreign.AgentID = other
	foreign.Checksum = memoryChecksum(foreign)
	rawForeign, _ := json.Marshal(foreign)
	fx.Exec(t, "INSERT INTO seeyon_agent_memory(id,workspace_id,scope,scope_id,data,checksum) VALUES($1,$2,'agent',$3,$4,$5)", foreign.ID, fx.WorkspaceID, other, string(rawForeign), foreign.Checksum)
	disallowed := []PublicationMemoryRef{{foreign.ID, foreign.Checksum}}
	if err := publish(&disallowed); err == nil || len(list()) != 510 {
		t.Fatal("published another agent's selected experience")
	}
	unsafe := sourceRows[0]
	unsafe.ID = NewID()
	unsafe.Content = "/Users/privateuser/workspace contains deployment notes."
	unsafe.Checksum = memoryChecksum(unsafe)
	privateRaw, _ := json.Marshal(unsafe)
	fx.Exec(t, "INSERT INTO seeyon_agent_memory(id,workspace_id,scope,scope_id,data,checksum) VALUES($1,$2,'agent',$3,$4,$5)", unsafe.ID, fx.WorkspaceID, source, string(privateRaw), unsafe.Checksum)
	disallowed = []PublicationMemoryRef{{unsafe.ID, unsafe.Checksum}}
	if err := publish(&disallowed); err == nil || len(list()) != 510 {
		t.Fatal("public content scan bypassed")
	}
	old := rows["检验｜主题 000"]
	keep := []PublicationMemoryRef{refs[0]}
	// The publisher's own edits are independent of source updates.
	manual := rows["检验｜主题 002"]
	manual.ManuallyEdited = true
	manual.Content = "publisher override"
	raw, _ := json.Marshal(manual)
	fx.Exec(t, "UPDATE seeyon_agent_memory SET data=$2 WHERE id=$1", manual.ID, string(raw))
	if err := publish(&keep); err != nil {
		t.Fatal(err)
	}
	got := list()
	if len(got) != 2 || got[old.Title].ID != old.ID || got[manual.Title].Content != manual.Content {
		t.Fatal("selection reconcile dropped edits or kept a deselected source")
	}
	fx.Exec(t, "UPDATE seeyon_agent_memory SET deleted=true WHERE id=$1", old.ID)
	if err := publish(&keep); err != nil || len(list()) != 1 {
		t.Fatalf("tombstone revived: %v", err)
	}
	fx.Exec(t, "UPDATE agent SET owner_id=NULL WHERE id=$1", source)
	if err := publish(&keep); err == nil {
		t.Fatal("published after ownership changed")
	}
}

func TestPublicationRefsAreCanonicalAndScopedToExport(t *testing.T) {
	ref := PublicationMemoryRef{NewID(), strings.Repeat("a", 64)}
	for _, refs := range [][]PublicationMemoryRef{{ref, {strings.ToUpper(ref.ID), ref.Checksum}}, {{NewID(), "short"}}} {
		if err := validatePublicationRefs(refs); err == nil {
			t.Fatal("invalid publication accepted")
		}
	}
	refs := []PublicationMemoryRef{ref}
	sel := selectionFixture()
	sel.MemoryEntries = &refs
	if err := validateSelection(&sel, "install"); err == nil {
		t.Fatal("install selected unrelated private memories")
	}
}

func TestWorkspaceExperienceDraftBecomesEditablePublicRows(t *testing.T) {
	h, fx, actor, rt, _ := hostFixture(t)
	ctx := context.Background()
	source := fx.Agent(t, "workspace memory", rt)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_memory WHERE workspace_id=$1", fx.WorkspaceID)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_listing WHERE source_workspace_id=$1", fx.WorkspaceID)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_release WHERE listing_id IN (SELECT id FROM seeyon_agent_listing WHERE source_workspace_id=$1)", fx.WorkspaceID)
	p := packageFixture()
	p.Files = nil // Experience-only templates must still encode an installable files array.
	initial := len(p.Files)
	for i := 0; i < 12; i++ {
		b := fmt.Sprintf("# 货签｜复核 %d\n\n原文  %d\n", i, i)
		p.Files = append(p.Files, File{Path: "knowledge/entries/" + Digest([]byte(fmt.Sprint(i))) + ".md", Content: b, SHA256: Digest([]byte(b))})
	}
	op := storeOperation(t, h.Store, fx, "awaiting_review")
	op.Selection.SourceID = source
	op.Selection.MemoryMode = "entries"
	// The source notebook had already imported this exact local experience.
	imported := Memory{ID: NewID(), Kind: "experience", Scope: "agent", AgentID: source, UpdatedBy: actor.UserID, Title: "货签｜复核 0", Content: p.Files[initial].Content, LoadMode: "on_demand", Status: "active", SourceType: "workspace"}
	imported.Checksum = memoryChecksum(imported)
	importedJSON, _ := json.Marshal(imported)
	fx.Exec(t, "INSERT INTO seeyon_agent_memory(id,workspace_id,scope,scope_id,data,checksum) VALUES($1,$2,'agent',$3,$4,$5)", imported.ID, fx.WorkspaceID, source, string(importedJSON), imported.Checksum)
	refs := []PublicationMemoryRef{{imported.ID, imported.Checksum}}
	op.Selection.MemoryEntries = &refs
	rid, err := h.Store.Publish(ctx, op, p)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := h.Store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	lid := saved.Selection.ListingID
	data, _, _, err := h.Store.Release(ctx, fx.WorkspaceID, lid, rid)
	if err != nil || !strings.Contains(string(data), `"files":[]`) || strings.Contains(string(data), "knowledge/entries/") {
		t.Fatal("unmanaged duplicate of public source", err)
	}
	get := func() map[string]Memory {
		t.Helper()
		rows, err := listMemoryScope(ctx, h.Queries, actor, memoryScope{Kind: "listing", ID: lid, Owner: actor.UserID})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]Memory{}
		for _, m := range rows {
			if m.SourceType == "published_workspace" {
				out[m.Title] = m
			}
		}
		return out
	}
	prior := get()
	var duplicateCount int
	fx.QueryRow(t, "SELECT count(*) FROM seeyon_agent_memory WHERE scope_id=$1 AND data->>'source_type'='published_experience'", lid).Scan(&duplicateCount)
	if duplicateCount != 0 {
		t.Fatal("same unedited directory import published twice")
	}
	if len(prior) != 12 {
		t.Fatal(len(prior))
	}
	// Changing only the notebook selection leaves the reviewed directory set intact.
	dbOnly := storeOperation(t, h.Store, fx, "awaiting_review")
	dbOnly.Selection.SourceID = source
	dbOnly.Selection.ListingID = lid
	dbOnly.Selection.MemoryMode = "none"
	empty := []PublicationMemoryRef{}
	dbOnly.Selection.MemoryEntries = &empty
	if _, err := h.Store.Publish(ctx, dbOnly, packageFixture()); err != nil || len(get()) != len(prior) {
		t.Fatalf("notebook-only edit changed workspace entries: %v", err)
	}
	old := prior["货签｜复核 0"]
	if old.Category != "货签" || old.Content != p.Files[initial].Content {
		t.Fatal("lost title or bytes")
	}
	p.Files = p.Files[:initial+1]
	p.Files[initial].Content += "- 修订条件"
	p.Files[initial].SHA256 = Digest([]byte(p.Files[initial].Content))
	next := storeOperation(t, h.Store, fx, "awaiting_review")
	next.Selection.SourceID = source
	next.Selection.ListingID = lid
	next.Selection.MemoryMode = "entries"
	if _, err := h.Store.Publish(ctx, next, p); err != nil {
		t.Fatal(err)
	}
	now := get()
	if len(now) != 1 || now[old.Title].ID != old.ID || now[old.Title].Content != p.Files[initial].Content {
		t.Fatal("workspace update retained obsolete data or changed identity")
	}
}

func TestPublicationPickerOmitsBodiesAndUsesFinalPublicScan(t *testing.T) {
	item := Memory{ID: NewID(), AgentID: NewID(), Scope: "agent", Kind: "experience", Status: "searchable", Title: "适用范围", Content: "Unique confidential evidence retained in the notebook", Checksum: strings.Repeat("a", 64), SourceEvidence: "Private transcript"}
	blocked := item
	blocked.ID = NewID()
	blocked.Content = "/Users/private-user/notes"
	inherited := item
	inherited.Scope = "listing"
	disabled := item
	disabled.Status = "disabled"
	opts := publicationOptions([]Memory{item, blocked, inherited, disabled})
	if len(opts) != 2 || !opts[0].Publishable || opts[1].Publishable {
		t.Fatal("wrong publishability")
	}
	raw, _ := json.Marshal(opts)
	if strings.Contains(string(raw), item.Content) || strings.Contains(string(raw), item.SourceEvidence) || strings.Contains(string(raw), blocked.Content) {
		t.Fatal("picker leaked private text")
	}
}
