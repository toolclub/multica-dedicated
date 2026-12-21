// Regression tests for the shared-agent skill copy (shared-agent-skill-copy,
// sub-requirement ④). They run against a real database through internal/testutil
// because the behavior under test is atomicity across `skill`, `skill_file` and
// `agent_skill`, plus the unique-name retry — none of which a fake Queries
// handle can prove.
package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// sharedSkillCopyFixture seeds a publisher workspace with one agent and one
// skill, shares the agent into the test workspace, and returns the ids a copy
// request needs.
type sharedSkillCopyFixture struct {
	sourceWS string
	agentID  string
	skillID  string
}

func seedSharedSkillCopyFixture(t *testing.T, slug, skillName string) sharedSkillCopyFixture {
	t.Helper()
	sourceWS, _ := seedWorkspace(t, slug+"-src")

	agentID := dbfx.Agent(t, slug+"-agent", "", testutil.Cols{
		"workspace_id": sourceWS,
	})
	skillID := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id":           sourceWS,
		"name":                   skillName,
		"description":            "Source skill description",
		"content":                "# Source skill\nbody stays with the copy",
		"plugin_installation_id": "11111111-1111-1111-1111-111111111111",
	})
	dbfx.InsertNoID(t, "agent_skill", testutil.Cols{
		"agent_id": agentID,
		"skill_id": skillID,
		"enabled":  true,
	}, "agent_id = $1 AND skill_id = $2", agentID, skillID)
	dbfx.Insert(t, "agent_workspace_share", testutil.Cols{
		"agent_id":     agentID,
		"workspace_id": testWorkspaceID,
		"created_by":   testUserID,
		"status":       sharing.StatusActive,
	})

	return sharedSkillCopyFixture{sourceWS: sourceWS, agentID: agentID, skillID: skillID}
}

func addSharedSkillFile(t *testing.T, skillID, path, content string) {
	t.Helper()
	dbfx.Insert(t, "skill_file", testutil.Cols{
		"skill_id": skillID,
		"path":     path,
		"content":  content,
	})
}

// callCreateAgentCopy posts a create whose only skill ids are the given ones.
func callCreateAgentCopy(t *testing.T, name string, skillIDs ...string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.CreateAgent, newRequest(http.MethodPost, "/api/agents", map[string]any{
		"name":       name,
		"runtime_id": handlerTestRuntimeID(t),
		"skill_ids":  skillIDs,
	}))
}

func decodeAgentCopyResponse(t *testing.T, rec *testutil.Response) AgentResponse {
	t.Helper()
	var resp AgentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode create response: %v (%s)", err, rec.Body.String())
	}
	return resp
}

// dropCreatedAgent removes the agent and the skills the request created so the
// shared test workspace never accumulates rows between cases.
func dropCreatedAgent(t *testing.T, resp AgentResponse) {
	t.Helper()
	ctx := context.Background()
	for _, skill := range resp.Skills {
		if _, err := testPool.Exec(ctx, `DELETE FROM skill WHERE id = $1`, skill.ID); err != nil {
			t.Fatalf("cleanup cloned skill: %v", err)
		}
	}
	if resp.ID != "" {
		if _, err := testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, resp.ID); err != nil {
			t.Fatalf("cleanup copied agent: %v", err)
		}
	}
}

func countAgentRows(t *testing.T, name string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent WHERE workspace_id = $1 AND name = $2`, testWorkspaceID, name)
}

func countReceiverSkillRows(t *testing.T, name string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM skill WHERE workspace_id = $1 AND name = $2`, testWorkspaceID, name)
}

func setForeignAgentPolicy(t *testing.T, workspaceID, policy string) {
	t.Helper()
	var previous string
	dbfx.QueryRow(t, `SELECT settings::text FROM workspace WHERE id = $1`, workspaceID).Scan(&previous)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace SET settings = jsonb_build_object('foreign_agent_policy', $1::text) WHERE id = $2`,
		policy, workspaceID,
	); err != nil {
		t.Fatalf("set foreign agent policy: %v", err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(),
			`UPDATE workspace SET settings = $1::jsonb WHERE id = $2`, previous, workspaceID,
		); err != nil {
			t.Fatalf("restore foreign agent policy: %v", err)
		}
	})
}

// A1/A2/A8: a skill on a shared agent is cloned with its body and files, gets a
// local id, drops the source plugin installation and records its provenance.
func TestCreateAgentCopiesSharedSkill(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-basic", "prd-testcase")
	addSharedSkillFile(t, fx.skillID, "references/one.md", "first file")
	addSharedSkillFile(t, fx.skillID, "references/two.md", "second file")

	rec := callCreateAgentCopy(t, "copy-prd-testcase", fx.skillID)
	rec.Want(http.StatusCreated)
	resp := decodeAgentCopyResponse(t, rec)
	t.Cleanup(func() { dropCreatedAgent(t, resp) })

	if len(resp.Skills) != 1 {
		t.Fatalf("created agent should carry one cloned skill, got %+v", resp.Skills)
	}
	cloned := resp.Skills[0]
	if cloned.ID == fx.skillID {
		t.Fatalf("the agent must point at the local clone, not the source skill")
	}
	if cloned.Name != "prd-testcase" {
		t.Fatalf("clone name = %q, want the source name", cloned.Name)
	}

	var (
		workspaceID, content, description, createdBy, originType, originWorkspace,
		originAgent, originSkill, originWorkspaceSlug, originAgentName, originSkillName,
		copiedAt string
		pluginInstallationNull bool
	)
	if err := testPool.QueryRow(context.Background(), `
		SELECT workspace_id, content, description, created_by,
		       config->'origin'->>'type',
		       config->'origin'->>'workspace_id',
		       config->'origin'->>'agent_id',
		       config->'origin'->>'skill_id',
		       config->'origin'->>'workspace_slug',
		       config->'origin'->>'agent_name',
		       config->'origin'->>'skill_name',
		       config->'origin'->>'copied_at',
		       plugin_installation_id IS NULL
		FROM skill WHERE id = $1
	`, cloned.ID).Scan(
		&workspaceID, &content, &description, &createdBy,
		&originType, &originWorkspace, &originAgent, &originSkill,
		&originWorkspaceSlug, &originAgentName, &originSkillName, &copiedAt,
		&pluginInstallationNull,
	); err != nil {
		t.Fatalf("load cloned skill: %v", err)
	}
	if workspaceID != testWorkspaceID {
		t.Fatalf("clone workspace = %s, want the receiver", workspaceID)
	}
	if !strings.Contains(content, "body stays with the copy") {
		t.Fatalf("clone content does not match the source: %q", content)
	}
	if description != "Source skill description" {
		t.Fatalf("clone description = %q", description)
	}
	if createdBy != testUserID {
		t.Fatalf("clone creator = %s, want the copying user", createdBy)
	}
	if !pluginInstallationNull {
		t.Fatalf("clone must not point at the source workspace's plugin installation")
	}
	if originType != agentCopyOriginType {
		t.Fatalf("origin type = %q, want %q", originType, agentCopyOriginType)
	}
	if originWorkspace != fx.sourceWS || originWorkspaceSlug != "skill-copy-basic-src" {
		t.Fatalf("origin workspace = %s (%s), want the publisher", originWorkspace, originWorkspaceSlug)
	}
	if originAgent != fx.agentID || originAgentName != "skill-copy-basic-agent" {
		t.Fatalf("origin agent = %s (%s)", originAgent, originAgentName)
	}
	if originSkill != fx.skillID || originSkillName != "prd-testcase" {
		t.Fatalf("origin skill = %s (%s)", originSkill, originSkillName)
	}
	if copiedAt == "" {
		t.Fatalf("origin must record when the copy happened")
	}

	files := []struct{ path, content string }{}
	rows, err := testPool.Query(context.Background(),
		`SELECT path, content FROM skill_file WHERE skill_id = $1 ORDER BY path`, cloned.ID)
	if err != nil {
		t.Fatalf("list cloned files: %v", err)
	}
	for rows.Next() {
		var f struct{ path, content string }
		if err := rows.Scan(&f.path, &f.content); err != nil {
			t.Fatalf("scan cloned file: %v", err)
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list cloned files: %v", err)
	}
	rows.Close()
	if len(files) != 2 || files[0].path != "references/one.md" || files[0].content != "first file" ||
		files[1].path != "references/two.md" || files[1].content != "second file" {
		t.Fatalf("cloned files do not match the source: %+v", files)
	}

	if n := dbfx.Count(t,
		`SELECT count(*) FROM agent_skill WHERE agent_id = $1 AND skill_id = $2`,
		resp.ID, cloned.ID,
	); n != 1 {
		t.Fatalf("new agent should have the cloned skill attached, rows = %d", n)
	}
}

// CP-7/A6: an id that is neither local nor reachable through a share is still a
// 400 and must not leave an agent (or a skill) behind.
func TestCreateAgentRejectsUnreachableSharedSkill(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	// A skill in another workspace, attached to an agent that was never shared.
	sourceWS, _ := seedWorkspace(t, "skill-copy-unreachable-src")
	agentID := dbfx.Agent(t, "unreachable-agent", "", testutil.Cols{"workspace_id": sourceWS})
	skillID := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": sourceWS,
		"name":         "unreachable-skill",
		"content":      "never leaves its workspace",
	})
	dbfx.InsertNoID(t, "agent_skill", testutil.Cols{
		"agent_id": agentID, "skill_id": skillID, "enabled": true,
	}, "agent_id = $1 AND skill_id = $2", agentID, skillID)

	rec := callCreateAgentCopy(t, "copy-unreachable", skillID)
	rec.Want(http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "skill does not belong to this workspace") {
		t.Fatalf("unexpected rejection body: %s", rec.Body.String())
	}
	if n := countAgentRows(t, "copy-unreachable"); n != 0 {
		t.Fatalf("failed copy left %d agent row(s)", n)
	}
	if n := countReceiverSkillRows(t, "unreachable-skill"); n != 0 {
		t.Fatalf("failed copy left %d skill row(s)", n)
	}

	// An id that does not exist at all takes the same path.
	unknown := "22222222-2222-2222-2222-222222222222"
	rec = callCreateAgentCopy(t, "copy-unknown", unknown)
	rec.Want(http.StatusBadRequest)
	if n := countAgentRows(t, "copy-unknown"); n != 0 {
		t.Fatalf("unknown skill id left %d agent row(s)", n)
	}
}

// CP-8: once the share is gone the agent is invisible, and its skills are no
// longer copyable.
func TestCreateAgentRejectsSkillAfterShareRevoked(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-revoked", "revoked-skill")
	if _, err := testPool.Exec(context.Background(),
		`DELETE FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2`,
		fx.agentID, testWorkspaceID,
	); err != nil {
		t.Fatalf("revoke share: %v", err)
	}

	rec := callCreateAgentCopy(t, "copy-revoked", fx.skillID)
	rec.Want(http.StatusBadRequest)
	if n := countAgentRows(t, "copy-revoked"); n != 0 {
		t.Fatalf("revoked copy left %d agent row(s)", n)
	}
	if n := countReceiverSkillRows(t, "revoked-skill"); n != 0 {
		t.Fatalf("revoked copy left %d skill row(s)", n)
	}
}

// CP-7 (delta): an archived publisher agent is no longer listed in the
// receiver, so it is not reachable either — an existing share row does not make
// its skills copyable.
func TestCreateAgentRejectsSkillFromArchivedSharedAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-archived", "archived-skill")
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET archived_at = now() WHERE id = $1`, fx.agentID,
	); err != nil {
		t.Fatalf("archive source agent: %v", err)
	}

	rec := callCreateAgentCopy(t, "copy-archived", fx.skillID)
	rec.Want(http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "skill does not belong to this workspace") {
		t.Fatalf("archived share should reuse the existing rejection: %s", rec.Body.String())
	}
	if n := countAgentRows(t, "copy-archived"); n != 0 {
		t.Fatalf("archived copy left %d agent row(s)", n)
	}
	if n := countReceiverSkillRows(t, "archived-skill"); n != 0 {
		t.Fatalf("archived copy left %d skill row(s)", n)
	}
}

// CP-14 (delta): a rejected share is a refusal, not a grant.
func TestCreateAgentRejectsSkillThroughRejectedShare(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-rejected", "rejected-skill")
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent_workspace_share SET status = $1 WHERE agent_id = $2 AND workspace_id = $3`,
		sharing.StatusRejected, fx.agentID, testWorkspaceID,
	); err != nil {
		t.Fatalf("reject share: %v", err)
	}

	rec := callCreateAgentCopy(t, "copy-rejected", fx.skillID)
	rec.Want(http.StatusBadRequest)
	if n := countReceiverSkillRows(t, "rejected-skill"); n != 0 {
		t.Fatalf("rejected share still produced %d skill row(s)", n)
	}
}

// CP-3/A3: an existing local skill keeps its name and the clone takes the next
// free suffix; a second copy moves on to (3).
func TestCreateAgentRenamesCopiedSkill(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-rename", "shared-x")
	dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"name":         "shared-x",
		"content":      "already here",
	})

	first := callCreateAgentCopy(t, "copy-rename-1", fx.skillID)
	first.Want(http.StatusCreated)
	firstResp := decodeAgentCopyResponse(t, first)
	t.Cleanup(func() { dropCreatedAgent(t, firstResp) })
	if len(firstResp.Skills) != 1 || firstResp.Skills[0].Name != "shared-x (2)" {
		t.Fatalf("first clone name = %+v, want shared-x (2)", firstResp.Skills)
	}

	second := callCreateAgentCopy(t, "copy-rename-2", fx.skillID)
	second.Want(http.StatusCreated)
	secondResp := decodeAgentCopyResponse(t, second)
	t.Cleanup(func() { dropCreatedAgent(t, secondResp) })
	if len(secondResp.Skills) != 1 || secondResp.Skills[0].Name != "shared-x (3)" {
		t.Fatalf("second clone name = %+v, want shared-x (3)", secondResp.Skills)
	}
}

// CP-3: when every rename attempt is taken, the refusal is a 409 with its own
// code so the form does not read it as an agent-name conflict.
func TestCreateAgentCopyRejectsWhenNoFreeName(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-names", "exhausted-name")
	dbfx.Exec(t, `
		INSERT INTO skill (workspace_id, name, content)
		SELECT $1, CASE WHEN g = 1 THEN $2 ELSE $2 || ' (' || g || ')' END, ''
		FROM generate_series(1, $3::int) AS g
	`, testWorkspaceID, "exhausted-name", maxImportRenameAttempts)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `
			DELETE FROM skill
			WHERE workspace_id = $1 AND (name = $2 OR name LIKE $2 || ' (%')
		`, testWorkspaceID, "exhausted-name")
	})

	rec := callCreateAgentCopy(t, "copy-exhausted", fx.skillID)
	rec.Want(http.StatusConflict)
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode name-exhausted response: %v (%s)", err, rec.Body.String())
	}
	if body.Code != sharedSkillCopyNameExhaustedCode {
		t.Fatalf("name-exhausted code = %q, want %q", body.Code, sharedSkillCopyNameExhaustedCode)
	}
	if n := countAgentRows(t, "copy-exhausted"); n != 0 {
		t.Fatalf("failed copy left %d agent row(s)", n)
	}
	// The pre-seeded names are still the only rows with this base name.
	if n := dbfx.Count(t,
		`SELECT count(*) FROM skill WHERE workspace_id = $1 AND (name = $2 OR name LIKE $2 || ' (%')`,
		testWorkspaceID, "exhausted-name",
	); n != maxImportRenameAttempts {
		t.Fatalf("name-exhausted copy wrote %d extra skill row(s)", n-maxImportRenameAttempts)
	}
}

// A repeated id must not clone twice: the request names one source skill, so
// the result is one clone and one binding.
func TestCreateAgentCopyDeduplicatesRepeatedSkillID(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-dedupe", "dedupe-skill")
	addSharedSkillFile(t, fx.skillID, "notes/one.md", "one")

	rec := callCreateAgentCopy(t, "copy-dedupe", fx.skillID, fx.skillID)
	rec.Want(http.StatusCreated)
	resp := decodeAgentCopyResponse(t, rec)
	t.Cleanup(func() { dropCreatedAgent(t, resp) })

	if len(resp.Skills) != 1 {
		t.Fatalf("repeated id should produce one clone, got %+v", resp.Skills)
	}
	if n := dbfx.Count(t,
		`SELECT count(*) FROM agent_skill WHERE agent_id = $1`, resp.ID,
	); n != 1 {
		t.Fatalf("repeated id should produce one agent_skill row, got %d", n)
	}
	if n := countReceiverSkillRows(t, "dedupe-skill"); n != 1 {
		t.Fatalf("repeated id should produce one local skill, got %d", n)
	}
}

// CP-10/A7: each import cap is enforced, the 413 carries the machine facts the
// form needs, and the whole create rolls back.
func TestCreateAgentRejectsOversizedSharedSkillCopy(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	t.Run("file body over per-file limit", func(t *testing.T) {
		fx := seedSharedSkillCopyFixture(t, "skill-copy-cap-body", "cap-body-skill")
		dbfx.Exec(t, `UPDATE skill SET content = $1 WHERE id = $2`,
			strings.Repeat("z", maxImportFileSize+1), fx.skillID)

		rec := callCreateAgentCopy(t, "copy-cap-body", fx.skillID)
		rec.Want(http.StatusRequestEntityTooLarge)
		assertCapExceeded(t, rec, skillCopyCapCategoryFileSize)
		if !strings.Contains(rec.Body.String(), "per-file limit") {
			t.Fatalf("error should name the per-file cap: %s", rec.Body.String())
		}
		assertNoCopyResidue(t, "copy-cap-body", "cap-body-skill")
	})

	t.Run("supporting file over per-file limit", func(t *testing.T) {
		fx := seedSharedSkillCopyFixture(t, "skill-copy-cap-file", "cap-file-skill")
		addSharedSkillFile(t, fx.skillID, "big.bin", strings.Repeat("a", maxImportFileSize+1))

		rec := callCreateAgentCopy(t, "copy-cap-file", fx.skillID)
		rec.Want(http.StatusRequestEntityTooLarge)
		assertCapExceeded(t, rec, skillCopyCapCategoryFileSize)
		assertNoCopyResidue(t, "copy-cap-file", "cap-file-skill")
	})

	t.Run("bundle limit", func(t *testing.T) {
		fx := seedSharedSkillCopyFixture(t, "skill-copy-cap-bundle", "cap-bundle-skill")
		for i := 0; i < 9; i++ {
			addSharedSkillFile(t, fx.skillID, fmt.Sprintf("bulk/%d.md", i), strings.Repeat("b", maxImportFileSize))
		}

		rec := callCreateAgentCopy(t, "copy-cap-bundle", fx.skillID)
		rec.Want(http.StatusRequestEntityTooLarge)
		assertCapExceeded(t, rec, skillCopyCapCategoryBundleSize)
		if !strings.Contains(rec.Body.String(), "byte limit") {
			t.Fatalf("error should name the bundle cap: %s", rec.Body.String())
		}
		assertNoCopyResidue(t, "copy-cap-bundle", "cap-bundle-skill")
	})

	// The body counts into the bundle total: 8 x 1 MiB of supporting files is
	// exactly at the old total, and adding the body pushes it over.
	t.Run("body counts toward bundle limit", func(t *testing.T) {
		fx := seedSharedSkillCopyFixture(t, "skill-copy-cap-body-bundle", "cap-body-bundle-skill")
		dbfx.Exec(t, `UPDATE skill SET content = $1 WHERE id = $2`,
			strings.Repeat("z", 256<<10), fx.skillID)
		for i := 0; i < 8; i++ {
			addSharedSkillFile(t, fx.skillID, fmt.Sprintf("bulk/%d.md", i), strings.Repeat("b", maxImportFileSize))
		}

		rec := callCreateAgentCopy(t, "copy-cap-body-bundle", fx.skillID)
		rec.Want(http.StatusRequestEntityTooLarge)
		assertCapExceeded(t, rec, skillCopyCapCategoryBundleSize)
		assertNoCopyResidue(t, "copy-cap-body-bundle", "cap-body-bundle-skill")
	})

	t.Run("file count limit", func(t *testing.T) {
		fx := seedSharedSkillCopyFixture(t, "skill-copy-cap-count", "cap-count-skill")
		dbfx.Exec(t, `
			INSERT INTO skill_file (skill_id, path, content)
			SELECT $1, 'bulk/' || g || '.md', 'x'
			FROM generate_series(1, $2::int) AS g
		`, fx.skillID, maxImportFileCount+1)

		rec := callCreateAgentCopy(t, "copy-cap-count", fx.skillID)
		rec.Want(http.StatusRequestEntityTooLarge)
		assertCapExceeded(t, rec, skillCopyCapCategoryFileCount)
		if !strings.Contains(rec.Body.String(), "file limit") {
			t.Fatalf("error should name the file-count cap: %s", rec.Body.String())
		}
		assertNoCopyResidue(t, "copy-cap-count", "cap-count-skill")
	})
}

func assertCapExceeded(t *testing.T, rec *testutil.Response, wantCategory string) {
	t.Helper()
	var body struct {
		Code     string `json:"code"`
		Category string `json:"category"`
		Limit    string `json:"limit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode cap response: %v (%s)", err, rec.Body.String())
	}
	if body.Code != sharedSkillCopyCapExceededCode {
		t.Fatalf("cap code = %q, want %q", body.Code, sharedSkillCopyCapExceededCode)
	}
	if body.Category != wantCategory {
		t.Fatalf("cap category = %q, want %q", body.Category, wantCategory)
	}
	if body.Limit == "" {
		t.Fatalf("cap response must carry the limit the form renders")
	}
}

func assertNoCopyResidue(t *testing.T, agentName, skillName string) {
	t.Helper()
	if n := countAgentRows(t, agentName); n != 0 {
		t.Fatalf("failed copy left %d agent row(s)", n)
	}
	if n := countReceiverSkillRows(t, skillName); n != 0 {
		t.Fatalf("failed copy left %d skill row(s)", n)
	}
}

// CP-9/A7: a failure before the first clone has written anything still rolls
// back the local bindings and leaves the local selection untouched.
func TestCreateAgentCopyFailureBeforeCloneLeavesNoRows(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-orphan-pre", "orphan-before")
	addSharedSkillFile(t, fx.skillID, "big.bin", strings.Repeat("c", maxImportFileSize+1))

	localSkill := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"name":         "local-before-failure",
		"content":      "unchanged",
	})

	rec := callCreateAgentCopy(t, "copy-orphan-pre", localSkill, fx.skillID)
	rec.Want(http.StatusRequestEntityTooLarge)
	if n := countAgentRows(t, "copy-orphan-pre"); n != 0 {
		t.Fatalf("failed copy left %d agent row(s)", n)
	}
	if n := countReceiverSkillRows(t, "orphan-before"); n != 0 {
		t.Fatalf("failed copy left %d cloned skill row(s)", n)
	}
	var content string
	dbfx.QueryRow(t, `SELECT content FROM skill WHERE id = $1`, localSkill).Scan(&content)
	if content != "unchanged" {
		t.Fatalf("local skill changed during a failed copy: %q", content)
	}
}

// CP-9/A7: a clone that already wrote its skill row must be rolled back when a
// later skill in the same request fails. Skill A is small and succeeds first;
// skill B is over a cap and fails the request, so A's clone is the orphan this
// asserts away.
func TestCreateAgentCopyFailureLeavesNoOrphanSkill(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-orphan", "orphan-b")
	addSharedSkillFile(t, fx.skillID, "big.bin", strings.Repeat("d", maxImportFileSize+1))

	// A second, small skill on the same shared agent, written before B fails.
	skillA := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": fx.sourceWS,
		"name":         "orphan-a",
		"content":      "# Small skill A",
	})
	dbfx.InsertNoID(t, "agent_skill", testutil.Cols{
		"agent_id": fx.agentID, "skill_id": skillA, "enabled": true,
	}, "agent_id = $1 AND skill_id = $2", fx.agentID, skillA)

	rec := callCreateAgentCopy(t, "copy-orphan", skillA, fx.skillID)
	rec.Want(http.StatusRequestEntityTooLarge)
	if n := countAgentRows(t, "copy-orphan"); n != 0 {
		t.Fatalf("failed copy left %d agent row(s)", n)
	}
	if n := countReceiverSkillRows(t, "orphan-a"); n != 0 {
		t.Fatalf("clone written before the failure was not rolled back (%d rows)", n)
	}
	if n := countReceiverSkillRows(t, "orphan-b"); n != 0 {
		t.Fatalf("failed copy left %d cloned skill row(s)", n)
	}
}

// W1: an oversized body is refused from its metadata (octet length) — the
// query that loads the body must never run.
func TestCreateAgentCopyRejectsOversizedBodyBeforeReadingIt(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-body-precheck", "precheck-body-skill")
	dbfx.Exec(t, `UPDATE skill SET content = $1 WHERE id = $2`,
		strings.Repeat("z", maxImportFileSize+1), fx.skillID)

	previous := sharedSkillCopyReadContent
	reads := 0
	sharedSkillCopyReadContent = func(ctx context.Context, qtx *db.Queries, skillID pgtype.UUID) (string, error) {
		reads++
		return previous(ctx, qtx, skillID)
	}
	t.Cleanup(func() { sharedSkillCopyReadContent = previous })

	rec := callCreateAgentCopy(t, "copy-body-precheck", fx.skillID)
	rec.Want(http.StatusRequestEntityTooLarge)
	assertCapExceeded(t, rec, skillCopyCapCategoryFileSize)
	assertNoCopyResidue(t, "copy-body-precheck", "precheck-body-skill")
	if reads != 0 {
		t.Fatalf("body query ran %d time(s) before the cap rejection; metadata pre-flight must reject first", reads)
	}
}

// CP-10: the metadata pass and the read are separate READ COMMITTED statements,
// so the bytes actually read get a second validation. This stages the source
// growing between the two: the pre-flight passes and the recheck must still
// reject the copy.
func TestCreateAgentCopyRechecksLimitsAfterReading(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-recheck", "recheck-skill")
	addSharedSkillFile(t, fx.skillID, "notes/small.md", "small")

	previous := sharedSkillCopyAfterPreflight
	sharedSkillCopyAfterPreflight = func(ctx context.Context, skillID pgtype.UUID) {
		if _, err := testPool.Exec(ctx, `
			UPDATE skill_file SET content = $1
			WHERE skill_id = $2 AND path = 'notes/small.md'
		`, strings.Repeat("r", maxImportFileSize+1), skillID); err != nil {
			t.Errorf("inflate file after pre-flight: %v", err)
		}
	}
	t.Cleanup(func() { sharedSkillCopyAfterPreflight = previous })

	rec := callCreateAgentCopy(t, "copy-recheck", fx.skillID)
	rec.Want(http.StatusRequestEntityTooLarge)
	assertCapExceeded(t, rec, skillCopyCapCategoryFileSize)
	assertNoCopyResidue(t, "copy-recheck", "recheck-skill")
}

// CP-2/⑦: SKILL.md is the skill body, not a supporting file; the clone must not
// write a second copy of it into skill_file.
func TestCreateAgentCopySkipsReservedSkillFile(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-reserved", "reserved-skill")
	addSharedSkillFile(t, fx.skillID, "SKILL.md", "this body must not travel as a file")
	addSharedSkillFile(t, fx.skillID, "notes/todo.md", "kept")

	rec := callCreateAgentCopy(t, "copy-reserved", fx.skillID)
	rec.Want(http.StatusCreated)
	resp := decodeAgentCopyResponse(t, rec)
	t.Cleanup(func() { dropCreatedAgent(t, resp) })

	files := dbfx.Count(t, `SELECT count(*) FROM skill_file WHERE skill_id = $1`, resp.Skills[0].ID)
	if files != 1 {
		t.Fatalf("clone should have exactly the non-reserved file, got %d", files)
	}
	var path string
	dbfx.QueryRow(t, `SELECT path FROM skill_file WHERE skill_id = $1`, resp.Skills[0].ID).Scan(&path)
	if path != "notes/todo.md" {
		t.Fatalf("reserved path leaked into the clone: %q", path)
	}
	var content string
	dbfx.QueryRow(t, `SELECT content FROM skill WHERE id = $1`, resp.Skills[0].ID).Scan(&content)
	if !strings.Contains(content, "body stays with the copy") {
		t.Fatalf("clone body should come from skill.content: %q", content)
	}
}

// CP-1/CP-7/⑧: is_global grants reachability without a share row.
func TestCreateAgentCopiesSkillFromGlobalAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	sourceWS, _ := seedWorkspace(t, "skill-copy-global-src")
	agentID := dbfx.Agent(t, "global-source-agent", "", testutil.Cols{
		"workspace_id": sourceWS,
		"is_global":    true,
	})
	skillID := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": sourceWS,
		"name":         "global-skill",
		"content":      "# Global skill",
	})
	dbfx.InsertNoID(t, "agent_skill", testutil.Cols{
		"agent_id": agentID, "skill_id": skillID, "enabled": true,
	}, "agent_id = $1 AND skill_id = $2", agentID, skillID)

	rec := callCreateAgentCopy(t, "copy-global", skillID)
	rec.Want(http.StatusCreated)
	resp := decodeAgentCopyResponse(t, rec)
	t.Cleanup(func() { dropCreatedAgent(t, resp) })
	if len(resp.Skills) != 1 || resp.Skills[0].Name != "global-skill" {
		t.Fatalf("global agent skill not copied: %+v", resp.Skills)
	}
}

// CP-14 (delta): a deny policy stops exporting skills even for a reachable
// shared agent, and is_global does not bypass it. The error carries the stable
// machine code so the UI can translate it.
func TestCreateAgentCopyDeniedByForeignAgentPolicy(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	setForeignAgentPolicy(t, testWorkspaceID, sharing.PolicyDeny)

	t.Run("active share", func(t *testing.T) {
		fx := seedSharedSkillCopyFixture(t, "skill-copy-policy-share", "policy-share-skill")
		rec := callCreateAgentCopy(t, "copy-policy-share", fx.skillID)
		rec.Want(http.StatusConflict)
		assertPolicyDeniedCode(t, rec)
		assertNoCopyResidue(t, "copy-policy-share", "policy-share-skill")
	})

	t.Run("global agent", func(t *testing.T) {
		sourceWS, _ := seedWorkspace(t, "skill-copy-policy-global-src")
		agentID := dbfx.Agent(t, "policy-global-agent", "", testutil.Cols{
			"workspace_id": sourceWS,
			"is_global":    true,
		})
		skillID := dbfx.Insert(t, "skill", testutil.Cols{
			"workspace_id": sourceWS,
			"name":         "policy-global-skill",
			"content":      "# Global skill",
		})
		dbfx.InsertNoID(t, "agent_skill", testutil.Cols{
			"agent_id": agentID, "skill_id": skillID, "enabled": true,
		}, "agent_id = $1 AND skill_id = $2", agentID, skillID)

		rec := callCreateAgentCopy(t, "copy-policy-global", skillID)
		rec.Want(http.StatusConflict)
		assertPolicyDeniedCode(t, rec)
		assertNoCopyResidue(t, "copy-policy-global", "policy-global-skill")
	})
}

func assertPolicyDeniedCode(t *testing.T, rec *testutil.Response) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode policy denial: %v (%s)", err, rec.Body.String())
	}
	if body.Code != "workspace_foreign_agent_policy_denied" {
		t.Fatalf("policy denial code = %q, want workspace_foreign_agent_policy_denied", body.Code)
	}
}

// A10/CP-3: two creates racing for the same source name both succeed. The
// unique index rejects the loser's first attempt; the savepoint retry takes the
// next suffix instead of aborting the whole create.
func TestCreateAgentConcurrentCopiesOfSameSkill(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-concurrent", "racing-skill")
	addSharedSkillFile(t, fx.skillID, "references/race.md", "still here")

	type result struct {
		status int
		body   []byte
	}
	runtimeID := handlerTestRuntimeID(t)
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := httptest.NewRecorder()
			testHandler.CreateAgent(w, newRequest(http.MethodPost, "/api/agents", map[string]any{
				"name":       fmt.Sprintf("copy-racing-%d", i),
				"runtime_id": runtimeID,
				"skill_ids":  []string{fx.skillID},
			}))
			results[i] = result{status: w.Code, body: w.Body.Bytes()}
		}(i)
	}
	wg.Wait()

	names := map[string]bool{}
	for i, res := range results {
		if res.status != http.StatusCreated {
			t.Fatalf("concurrent copy %d failed: %d %s", i, res.status, res.body)
		}
		var resp AgentResponse
		if err := json.Unmarshal(res.body, &resp); err != nil {
			t.Fatalf("decode concurrent response %d: %v", i, err)
		}
		t.Cleanup(func() { dropCreatedAgent(t, resp) })
		if len(resp.Skills) != 1 {
			t.Fatalf("concurrent copy %d skills = %+v", i, resp.Skills)
		}
		names[resp.Skills[0].Name] = true
	}
	if len(names) != 2 {
		t.Fatalf("concurrent copies should have distinct names, got %v", names)
	}
	for _, want := range []string{"racing-skill", "racing-skill (2)"} {
		if !names[want] {
			t.Fatalf("missing expected clone name %q in %v", want, names)
		}
	}
}

// A duplicate must keep the source agent's per-skill enable state. For a
// cross-workspace copy the request names the SOURCE skill id; the attached row
// is the local clone, so the server has to map the flag through the clone.
func TestCreateAgentCopiesSharedSkillDisabled(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := seedSharedSkillCopyFixture(t, "skill-copy-disabled", "disabled-source-skill")

	rec := testutil.Call(t, testHandler.CreateAgent, newRequest(http.MethodPost, "/api/agents", map[string]any{
		"name":               "copy-disabled-skill",
		"runtime_id":         handlerTestRuntimeID(t),
		"skill_ids":          []string{fx.skillID},
		"disabled_skill_ids": []string{fx.skillID},
	}))
	rec.Want(http.StatusCreated)
	resp := decodeAgentCopyResponse(t, rec)
	t.Cleanup(func() { dropCreatedAgent(t, resp) })

	if len(resp.Skills) != 1 {
		t.Fatalf("created agent should carry one cloned skill, got %+v", resp.Skills)
	}
	var enabled bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT enabled FROM agent_skill WHERE agent_id = $1 AND skill_id = $2`,
		resp.ID, resp.Skills[0].ID,
	).Scan(&enabled); err != nil {
		t.Fatalf("load agent_skill: %v", err)
	}
	if enabled {
		t.Fatalf("cloned skill %s is enabled, want disabled like the source", resp.Skills[0].ID)
	}
}

// Same rule for a skill that already lives in the receiving workspace.
func TestCreateAgentAttachesLocalSkillDisabled(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	skillID := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"name":         "local-disabled-skill",
		"description":  "local skill",
		"content":      "# local",
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM skill WHERE id = $1`, skillID)
	})

	rec := testutil.Call(t, testHandler.CreateAgent, newRequest(http.MethodPost, "/api/agents", map[string]any{
		"name":               "copy-local-disabled-skill",
		"runtime_id":         handlerTestRuntimeID(t),
		"skill_ids":          []string{skillID},
		"disabled_skill_ids": []string{skillID},
	}))
	rec.Want(http.StatusCreated)
	resp := decodeAgentCopyResponse(t, rec)
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), `DELETE FROM agent WHERE id = $1`, resp.ID); err != nil {
			t.Fatalf("cleanup agent: %v", err)
		}
	})
	var enabled bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT enabled FROM agent_skill WHERE agent_id = $1 AND skill_id = $2`,
		resp.ID, skillID,
	).Scan(&enabled); err != nil {
		t.Fatalf("load agent_skill: %v", err)
	}
	if enabled {
		t.Fatalf("local skill %s is enabled, want disabled", skillID)
	}
}

func TestSharedAgentCopyDoesNotExportRestrictedSkill(t *testing.T) {
	fx := seedSharedSkillCopyFixture(t, "copy-restricted", "members-only-skill")
	dbfx.Exec(t, "UPDATE skill SET visibility='members' WHERE id=$1", fx.skillID)
	callCreateAgentCopy(t, "copy-restricted", fx.skillID).Want(http.StatusBadRequest)
	if countAgentRows(t, "copy-restricted") != 0 || countReceiverSkillRows(t, "members-only-skill") != 0 {
		t.Fatal("a restricted skill or its partial agent crossed workspaces")
	}
	var listed []AgentResponse
	testutil.Call(t, testHandler.ListAgents, newRequest(http.MethodGet, "/api/agents", nil)).Want(http.StatusOK).JSON(&listed)
	for _, agent := range listed {
		if agent.ID != fx.agentID {
			continue
		}
		if len(agent.Skills) != 1 || !agent.Skills[0].Restricted || agent.Skills[0].Description != "" {
			t.Fatal("receiver may only see a restricted skill's name and binding")
		}
		return
	}
	t.Fatal("shared agent missing from receiver list")
}
