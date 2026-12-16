package handler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	"github.com/multica-ai/multica/server/internal/variables"
)

// insertTestUser creates a throwaway account and removes it after the test.
func insertTestUser(t *testing.T, email string) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(),
		`INSERT INTO "user" (name, email) VALUES ($1, $2) RETURNING id`,
		"Test User", email).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM "user" WHERE email = $1`, email)
	})
	return id
}

// wireVariables installs a real variable service (fresh encryption key) on the
// shared handler for the duration of one test. Without it the handlers answer
// 503 by design, which is what production does when the key is unset.
func wireVariables(t *testing.T) {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("random key: %v", err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	prev := testHandler.Variables
	prevResolver := testHandler.TaskService.VariableResolver
	testHandler.Variables = &variables.Service{Queries: testHandler.Queries, Box: box}
	// The enqueue paths resolve through the task service's seam, so wire it too
	// or buildVariableOverlay stays a no-op and the tests never reach the gate.
	testHandler.TaskService.VariableResolver = testHandler.Variables
	t.Cleanup(func() {
		testHandler.Variables = prev
		testHandler.TaskService.VariableResolver = prevResolver
		testPool.Exec(context.Background(),
			`DELETE FROM user_variable WHERE created_by = $1`, testUserID)
	})
}

func variableRequest(method, name string, body any) *http.Request {
	req := newRequest(method, "/api/me/variables", body)
	if name != "" {
		req = withURLParam(req, "name", name)
	}
	return req
}

func listVariableNames(t *testing.T, body []byte) (names []string, byName map[string]map[string]any) {
	t.Helper()
	var out struct {
		Variables []map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode variables: %v (%s)", err, body)
	}
	byName = map[string]map[string]any{}
	for _, v := range out.Variables {
		name, _ := v["name"].(string)
		names = append(names, name)
		byName[name] = v
	}
	return names, byName
}

// The write-only contract: the list returns a hint and status, never the
// stored value, and a revoke removes the name from the list (spec C-1/C-3/C-5).
func TestVariablesCRUDRoundTrip(t *testing.T) {
	wireVariables(t)

	w := testutil.Call(t, testHandler.SetMyVariable,
		variableRequest(http.MethodPut, "", map[string]any{
			"name": "GITLAB_TOKEN", "value": "glpat-secret-1234",
		})).Want(http.StatusCreated)
	created := w.Map()
	if created["name"] != "GITLAB_TOKEN" {
		t.Fatalf("created name = %v", created["name"])
	}
	if created["hint"] == "" || created["hint"] == "glpat-secret-1234" {
		t.Fatalf("hint must be a masked tail, got %v", created["hint"])
	}
	if _, leaked := created["value"]; leaked {
		t.Fatal("create response leaked the value")
	}

	w = testutil.Call(t, testHandler.ListMyVariables,
		variableRequest(http.MethodGet, "", nil)).Want(http.StatusOK)
	names, byName := listVariableNames(t, w.Body.Bytes())
	if len(names) != 1 || names[0] != "GITLAB_TOKEN" {
		t.Fatalf("names = %v", names)
	}
	if _, leaked := byName["GITLAB_TOKEN"]["value"]; leaked {
		t.Fatal("list response leaked the value")
	}

	// Same name overwrites in place: still exactly one entry.
	testutil.Call(t, testHandler.SetMyVariable,
		variableRequest(http.MethodPut, "", map[string]any{
			"name": "GITLAB_TOKEN", "value": "glpat-secret-9999",
		})).Want(http.StatusCreated)
	w = testutil.Call(t, testHandler.ListMyVariables,
		variableRequest(http.MethodGet, "", nil)).Want(http.StatusOK)
	names, _ = listVariableNames(t, w.Body.Bytes())
	if len(names) != 1 {
		t.Fatalf("overwrite should keep one row, got %v", names)
	}

	testutil.Call(t, testHandler.RevokeMyVariable,
		variableRequest(http.MethodDelete, "GITLAB_TOKEN", nil)).Want(http.StatusOK)
	w = testutil.Call(t, testHandler.ListMyVariables,
		variableRequest(http.MethodGet, "", nil)).Want(http.StatusOK)
	names, _ = listVariableNames(t, w.Body.Bytes())
	if len(names) != 0 {
		t.Fatalf("revoked name still listed: %v", names)
	}
}

func TestVariablesRejectInvalidInput(t *testing.T) {
	wireVariables(t)

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"lowercase", map[string]any{"name": "gitlab_token", "value": "x"}},
		{"dash", map[string]any{"name": "GIT-LAB", "value": "x"}},
		{"leading digit", map[string]any{"name": "1TOKEN", "value": "x"}},
		{"empty value", map[string]any{"name": "MY_TOKEN", "value": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testutil.Call(t, testHandler.SetMyVariable,
				variableRequest(http.MethodPut, "", tc.body)).Want(http.StatusBadRequest)
		})
	}
}

// A reserved system name is a legal name to save (C-2) and simply never
// resolves, because references to it are ignored (C-16).
func TestVariablesAcceptReservedName(t *testing.T) {
	wireVariables(t)

	testutil.Call(t, testHandler.SetMyVariable,
		variableRequest(http.MethodPut, "", map[string]any{
			"name": "PATH", "value": "/usr/bin",
		})).Want(http.StatusCreated)

	w := testutil.Call(t, testHandler.ListMyVariables,
		variableRequest(http.MethodGet, "", nil)).Want(http.StatusOK)
	names, _ := listVariableNames(t, w.Body.Bytes())
	if len(names) != 1 || names[0] != "PATH" {
		t.Fatalf("reserved name should be stored: %v", names)
	}
}

// An expired value stays listed (so the member can refresh it) but reports the
// expired status; dispatch treats it as missing.
func TestVariablesListReportsExpired(t *testing.T) {
	wireVariables(t)

	testutil.Call(t, testHandler.SetMyVariable,
		variableRequest(http.MethodPut, "", map[string]any{
			"name": "OLD_TOKEN", "value": "x", "expires_at": "2000-01-01T00:00:00Z",
		})).Want(http.StatusCreated)

	w := testutil.Call(t, testHandler.ListMyVariables,
		variableRequest(http.MethodGet, "", nil)).Want(http.StatusOK)
	_, byName := listVariableNames(t, w.Body.Bytes())
	got, ok := byName["OLD_TOKEN"]
	if !ok {
		t.Fatalf("expired variable must still be listed: %s", w.Body.String())
	}
	if got["status"] != "expired" {
		t.Fatalf("status = %v, want expired", got["status"])
	}
}

// Variable storage is account-scoped: a member sees only their own names
// (spec C-6).
func TestVariablesArePerUser(t *testing.T) {
	wireVariables(t)

	other := insertTestUser(t, "variables-other@multica.test")
	testutil.Call(t, testHandler.SetMyVariable,
		variableRequest(http.MethodPut, "", map[string]any{
			"name": "SHARED_NAME", "value": "mine",
		})).Want(http.StatusCreated)

	req := variableRequest(http.MethodGet, "", nil)
	req.Header.Set("X-User-ID", other)
	w := testutil.Call(t, testHandler.ListMyVariables, req).Want(http.StatusOK)
	names, _ := listVariableNames(t, w.Body.Bytes())
	if len(names) != 0 {
		t.Fatalf("another member saw %v", names)
	}
}

// The service being unwired (no encryption key) must answer 503 rather than
// panicking on a nil resolver.
func TestVariablesUnwiredReturns503(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	prev := testHandler.Variables
	testHandler.Variables = nil
	t.Cleanup(func() { testHandler.Variables = prev })

	rec := httptest.NewRecorder()
	testHandler.ListMyVariables(rec, variableRequest(http.MethodGet, "", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec.Code)
	}
}

// The reveal path returns the plaintext to the owner only; every other caller
// and every unknown/inactive name get the same 404 (spec: explicit reveal).
func TestVariablesReveal(t *testing.T) {
	wireVariables(t)

	testutil.Call(t, testHandler.SetMyVariable,
		variableRequest(http.MethodPut, "", map[string]any{
			"name": "REVEAL_ME", "value": "secret-value-1234",
		})).Want(http.StatusCreated)

	w := testutil.Call(t, testHandler.RevealMyVariable,
		variableRequest(http.MethodPost, "REVEAL_ME", nil)).Want(http.StatusOK)
	body := w.Map()
	if body["value"] != "secret-value-1234" {
		t.Fatalf("reveal returned %v", body)
	}
	// The reveal is audited (who/which/when; never the value).
	var audited int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM user_variable_reveal WHERE user_id = $1 AND name = 'REVEAL_ME'`,
		testUserID).Scan(&audited); err != nil {
		t.Fatalf("count reveal audit: %v", err)
	}
	if audited < 1 {
		t.Fatal("reveal did not write an audit row")
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM user_variable_reveal WHERE user_id = $1`, testUserID)
	})

	// Unknown name.
	testutil.Call(t, testHandler.RevealMyVariable,
		variableRequest(http.MethodPost, "NOPE", nil)).Want(http.StatusNotFound)

	// Another account cannot reveal someone else's variable.
	other := insertTestUser(t, "variables-reveal-other@multica.test")
	req := variableRequest(http.MethodPost, "REVEAL_ME", nil)
	req.Header.Set("X-User-ID", other)
	testutil.Call(t, testHandler.RevealMyVariable, req).Want(http.StatusNotFound)

	// A revoked name is gone.
	testutil.Call(t, testHandler.RevokeMyVariable,
		variableRequest(http.MethodDelete, "REVEAL_ME", nil)).Want(http.StatusOK)
	testutil.Call(t, testHandler.RevealMyVariable,
		variableRequest(http.MethodPost, "REVEAL_ME", nil)).Want(http.StatusNotFound)
}
