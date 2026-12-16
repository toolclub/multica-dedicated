package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type ldapVerificationReadFault struct {
	db.DBTX
	query string
	err   error
}

func (f ldapVerificationReadFault) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if strings.HasPrefix(query, "-- name: "+f.query+" :one\n") {
		return &mockRow{err: f.err}
	}
	return f.DBTX.QueryRow(ctx, query, args...)
}

func TestLDAPControlReadFailureReturnsUnavailableWithoutRevoking(t *testing.T) {
	h, directory, fixture := ldapTestHandler(t)
	employee := ldapEmployee(t, h, directory, fixture, "lease-reader")
	fixture.UserID = employee.User.ID
	fixture.WorkspaceID = fixture.Workspace(t, "LDAP control reads", "ldap-read-"+uuid.NewString()[:8])
	runtimeID := fixture.Runtime(t, "test runtime", testutil.Cols{"daemon_id": "test-control-daemon"})
	agentID := fixture.Agent(t, "test agent", runtimeID)
	taskID := fixture.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "originator_user_id": employee.User.ID, "accountable_user_id": employee.User.ID,
		"status": "running", "dispatched_at": testutil.Raw("now()"),
	})
	task, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := h.Queries.GetAgentRuntime(context.Background(), parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	binding, err := h.LDAP.Check(context.Background(), parseUUID(employee.User.ID))
	if err != nil {
		t.Fatal(err)
	}
	token, err := h.ldapControlToken(task, runtime, binding)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"GetAgentTask", "GetAgentRuntime"} {
		for _, fault := range []error{context.DeadlineExceeded, context.Canceled, errors.New("database connection reset"), pgx.ErrNoRows} {
			t.Run(query+"/"+fault.Error(), func(t *testing.T) {
				h.Queries = db.New(ldapVerificationReadFault{DBTX: testPool, query: query, err: fault})
				called := false
				router := chi.NewRouter()
				router.Use(h.LDAPDaemonAuth(middleware.DaemonAuth(h.Queries, nil, nil)))
				router.Post("/api/daemon/tasks/{taskId}/authorization", func(w http.ResponseWriter, r *http.Request) {
					called = true
					w.WriteHeader(http.StatusNoContent)
				})
				want := http.StatusServiceUnavailable
				if errors.Is(fault, pgx.ErrNoRows) {
					want = http.StatusUnauthorized
				}
				testutil.Call(t, router.ServeHTTP, ldapRequest("POST", "/api/daemon/tasks/"+taskID+"/authorization", token, nil)).Want(want)
				if called {
					t.Fatal("unverified execution reached the protected handler")
				}
			})
		}
	}
	after, err := db.New(testPool).GetAgentTask(context.Background(), task.ID)
	if err != nil || after.Status != "running" {
		t.Fatalf("verification failures changed task state: %+v, %v", after, err)
	}
	afterBinding, err := h.LDAP.Queries.GetLDAPBinding(context.Background(), binding.UserID)
	if err != nil || afterBinding.State != "active" || afterBinding.Epoch != binding.Epoch {
		t.Fatalf("verification failures revoked the employee: %+v, %v", afterBinding, err)
	}
}

func TestLDAPTemporaryCredentialFailureDoesNotClearSessionCookies(t *testing.T) {
	h, directory, fixture := ldapTestHandler(t)
	employee := ldapEmployee(t, h, directory, fixture, "session-reader")
	for _, fault := range []error{context.DeadlineExceeded, pgx.ErrNoRows} {
		t.Run(fault.Error(), func(t *testing.T) {
			h.LDAP.Queries = db.New(ldapVerificationReadFault{DBTX: testPool, query: "GetLDAPCredential", err: fault})
			protected := h.RequireLDAPAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Fatal("unverified identity reached the protected handler")
			}))
			request := testutil.WithHeaders(ldapRequest("GET", "/api/me", employee.Token, nil), "X-User-ID", employee.User.ID)
			want := http.StatusServiceUnavailable
			if errors.Is(fault, pgx.ErrNoRows) {
				want = http.StatusUnauthorized
			}
			response := testutil.Call(t, protected.ServeHTTP, request).Want(want)
			cookies := response.Result().Cookies()
			if want == http.StatusServiceUnavailable && len(cookies) != 0 {
				t.Fatalf("temporary outage cleared existing session cookies: %v", cookies)
			}
			if want == http.StatusUnauthorized && len(cookies) == 0 {
				t.Fatal("missing credential must still clear invalid session cookies")
			}
		})
	}
}

func TestLDAPTaskTokenReadFailureIsUnavailable(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	h := &Handler{Queries: db.New(ldapVerificationReadFault{query: "GetAgentTask", err: context.DeadlineExceeded}), LDAP: &ldapauth.Service{}}
	protected := h.RequireLDAPAccess(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("unverified task token reached the protected handler")
	}))
	request := testutil.WithHeaders(testutil.JSONRequest("GET", "/api/me", nil), "X-Actor-Source", "task_token", "X-Task-ID", uuid.NewString())
	testutil.Call(t, protected.ServeHTTP, request).Want(http.StatusServiceUnavailable)
}

func TestLDAPClaimTemporaryVerificationFailureDoesNotCancelDispatch(t *testing.T) {
	h, directory, fixture := ldapTestHandler(t)
	employee := ldapEmployee(t, h, directory, fixture, "claim-reader")
	fixture.UserID = employee.User.ID
	fixture.WorkspaceID = fixture.Workspace(t, "LDAP claim read", "ldap-claim-"+uuid.NewString()[:8])
	runtimeID := fixture.Runtime(t, "test runtime")
	agentID := fixture.Agent(t, "test agent", runtimeID)
	taskID := fixture.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "originator_user_id": employee.User.ID, "accountable_user_id": employee.User.ID,
		"status": "dispatched", "dispatched_at": testutil.Raw("now()"),
	})
	task, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := h.Queries.GetAgentRuntime(context.Background(), parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	h.LDAP.Queries = db.New(ldapVerificationReadFault{DBTX: testPool, query: "GetLDAPBinding", err: context.DeadlineExceeded})
	_, _, _, _, _, failure := h.buildClaimedTaskResponse(testutil.JSONRequest("POST", "/api/daemon/claim", nil), &task, runtime, runtimeID, fixture.WorkspaceID)
	if failure == nil || failure.status != http.StatusServiceUnavailable {
		t.Fatalf("temporary verification failure must remain retryable: %+v", failure)
	}
	after, err := h.Queries.GetAgentTask(context.Background(), task.ID)
	if err != nil || after.Status != "dispatched" || after.FailureReason.Valid {
		t.Fatalf("claim classified storage failure as revocation: %+v, %v", after, err)
	}
}

func TestWorkflowOriginatorTemporaryReadFailureRemainsRetryable(t *testing.T) {
	for _, query := range []string{"GetLDAPBinding", "GetMemberByUserAndWorkspace"} {
		for _, fault := range []error{context.DeadlineExceeded, pgx.ErrNoRows} {
			t.Run(query+"/"+fault.Error(), func(t *testing.T) {
				queries := db.New(ldapVerificationReadFault{query: query, err: fault})
				h := &Handler{Queries: queries}
				if query == "GetLDAPBinding" {
					h.LDAP = &ldapauth.Service{Queries: queries}
				}
				op := workflows.WorkflowOperation{OriginatorID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(uuid.NewString())}
				_, err := h.workflowRequest(context.Background(), op, "PATCH", uuid.NewString(), nil, func(http.ResponseWriter, *http.Request) {
					t.Fatal("unverified workflow originator reached a write handler")
				})
				var failure *workflows.Failure
				want := http.StatusServiceUnavailable
				if errors.Is(fault, pgx.ErrNoRows) {
					want = http.StatusForbidden
				}
				if !errors.As(err, &failure) || failure.Status != want {
					t.Fatalf("originator error = %v, want status %d", err, want)
				}
			})
		}
	}
}
