package handler

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type ldapTestDirectory struct {
	profiles map[string]ldapauth.Profile
	disabled map[string]bool
}

func (d *ldapTestDirectory) Authenticate(_ context.Context, login, password string) (ldapauth.Profile, error) {
	if password != "test-password" {
		return ldapauth.Profile{}, ldapauth.ErrCredentials
	}
	for _, p := range d.profiles {
		if p.Login == login && !d.disabled[p.Subject] {
			return p, nil
		}
	}
	return ldapauth.Profile{}, ldapauth.ErrCredentials
}
func (d *ldapTestDirectory) Lookup(_ context.Context, subject string) (ldapauth.Profile, error) {
	if d.disabled[subject] {
		return ldapauth.Profile{}, ldapauth.ErrDisabled
	}
	p, ok := d.profiles[subject]
	if !ok {
		return p, ldapauth.ErrDisabled
	}
	return p, nil
}

func ldapTestHandler(t *testing.T) (*Handler, *ldapTestDirectory, *testutil.Fixture) {
	t.Helper()
	t.Setenv("AUTH_PROVIDER", "ldap")
	q := db.New(testPool)
	hub := realtime.NewHub()
	go hub.Run()
	h := New(q, testPool, hub, events.New(), nil, nil, nil, analytics.NoopClient{}, Config{AllowSignup: false, DisableWorkspaceCreation: true})
	d := &ldapTestDirectory{profiles: map[string]ldapauth.Profile{}, disabled: map[string]bool{}}
	h.LDAP = ldapauth.NewService(testPool, d, "test-"+uuid.NewString())
	h.LDAP.CancelTask = func(ctx context.Context, id pgtype.UUID, reason string) error {
		_, e := h.TaskService.CancelTaskWithReason(ctx, id, "LDAP account unavailable", reason)
		return e
	}
	h.TaskService.AuthorizeExecution = func(ctx context.Context, task db.AgentTaskQueue) error {
		_, err := h.LDAP.AuthorizeTask(ctx, task)
		return err
	}
	f := testutil.New(testPool, "", "")
	f.Cleanup(t, `DELETE FROM ldap_user_binding WHERE directory_id=$1`, h.LDAP.DirectoryID)
	return h, d, f
}
func ldapEmployee(t *testing.T, h *Handler, d *ldapTestDirectory, f *testutil.Fixture, login string) LoginResponse {
	t.Helper()
	p := ldapauth.Profile{Subject: uuid.NewString(), Login: login, Name: login, Email: uuid.NewString() + "@example.com"}
	d.profiles[p.Subject] = p
	var out LoginResponse
	testutil.Call(t, h.LDAPLogin, testutil.JSONRequest("POST", "/auth/ldap", map[string]string{"username": login, "password": "test-password"})).Want(200).JSON(&out)
	f.Cleanup(t, `DELETE FROM "user" WHERE id=$1`, out.User.ID)
	f.Cleanup(t, `DELETE FROM ldap_credential WHERE user_id=$1`, out.User.ID)
	return out
}
func ldapRequest(method, path, token string, body any) *http.Request {
	return testutil.WithHeaders(testutil.JSONRequest(method, path, body), "Authorization", "Bearer "+token)
}

func TestLDAPWorkspaceAndInvitationWithoutEmail(t *testing.T) {
	h, d, f := ldapTestHandler(t)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	t.Setenv("SMTP_HOST", "127.0.0.1")
	t.Setenv("SMTP_PORT", port)
	t.Setenv("SMTP_FROM_EMAIL", "test@example.com")
	var mailConnections atomic.Int32
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			mailConnections.Add(1)
			_ = c.Close()
		}
	}()
	h.EmailService = service.NewEmailService()
	alice := ldapEmployee(t, h, d, f, "alice")
	r := chi.NewRouter()
	r.Use(middleware.Auth(h.Queries, nil, nil))
	r.Use(h.RequireLDAPAccess)
	r.Post("/api/workspaces", h.CreateWorkspace)
	r.Get("/api/workspaces", h.ListWorkspaces)
	r.With(middleware.RequireWorkspaceRoleFromURL(h.Queries, "id", "owner", "admin")).Post("/api/workspaces/{id}/members", h.CreateInvitation)
	r.Get("/api/invitations", h.ListMyInvitations)
	r.Post("/api/invitations/{id}/accept", h.AcceptInvitation)
	var ws WorkspaceResponse
	testutil.Call(t, r.ServeHTTP, ldapRequest("POST", "/api/workspaces", alice.Token, map[string]string{"name": "LDAP test", "slug": "ldap-" + uuid.NewString()[:8]})).Want(201).JSON(&ws)
	f.WorkspaceID = ws.ID
	f.UserID = alice.User.ID
	// Use the application's workspace deletion path at cleanup so all native
	// seeded statuses and membership records follow their ordinary cleanup.
	t.Cleanup(func() {
		req := testutil.WithHeaders(testutil.WithURLParams(testutil.JSONRequest("DELETE", "/api/workspaces/"+ws.ID, nil), "id", ws.ID), "X-User-ID", alice.User.ID)
		testutil.Call(t, h.DeleteWorkspace, req).Want(204)
	})
	member, e := h.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{WorkspaceID: parseUUID(ws.ID), UserID: parseUUID(alice.User.ID)})
	if e != nil || member.Role != "owner" {
		t.Fatal("creator is not owner", e)
	}
	bobProfile := ldapauth.Profile{Subject: uuid.NewString(), Login: "bob", Name: "Bob", Email: uuid.NewString() + "@example.com"}
	d.profiles[bobProfile.Subject] = bobProfile
	var invitation InvitationResponse
	testutil.Call(t, r.ServeHTTP, ldapRequest("POST", "/api/workspaces/"+ws.ID+"/members", alice.Token, map[string]string{"email": bobProfile.Email, "role": "member"})).Want(201).JSON(&invitation)
	var bob LoginResponse
	testutil.Call(t, h.LDAPLogin, testutil.JSONRequest("POST", "/auth/ldap", map[string]string{"username": "bob", "password": "test-password"})).Want(200).JSON(&bob)
	f.Cleanup(t, `DELETE FROM "user" WHERE id=$1`, bob.User.ID)
	f.Cleanup(t, `DELETE FROM ldap_credential WHERE user_id=$1`, bob.User.ID)
	var invites []InvitationResponse
	testutil.Call(t, r.ServeHTTP, ldapRequest("GET", "/api/invitations", bob.Token, nil)).Want(200).JSON(&invites)
	if len(invites) != 1 || invites[0].ID != invitation.ID {
		t.Fatalf("first-login invitations: %+v", invites)
	}
	// An email match cannot consume an invitation already pinned to another
	// employee, as can happen when a directory address is reassigned.
	f.Exec(t, `UPDATE workspace_invitation SET invitee_user_id=$1 WHERE id=$2`, alice.User.ID, invitation.ID)
	testutil.Call(t, r.ServeHTTP, ldapRequest("POST", "/api/invitations/"+invitation.ID+"/accept", bob.Token, nil)).Want(403)
	f.Exec(t, `UPDATE workspace_invitation SET invitee_user_id=NULL WHERE id=$1`, invitation.ID)
	testutil.Call(t, r.ServeHTTP, ldapRequest("POST", "/api/invitations/"+invitation.ID+"/accept", bob.Token, nil)).Want(200)
	testutil.Call(t, r.ServeHTTP, ldapRequest("POST", "/api/workspaces/"+ws.ID+"/members", bob.Token, map[string]string{"email": "another@example.com", "role": "member"})).Want(403)
	time.Sleep(50 * time.Millisecond)
	if mailConnections.Load() != 0 {
		t.Fatal("LDAP invitation attempted email delivery")
	}
}

func TestLDAPCredentialBoundaryAndTaskStopControl(t *testing.T) {
	h, d, f := ldapTestHandler(t)
	a := ldapEmployee(t, h, d, f, "alice")
	b := ldapEmployee(t, h, d, f, "bob")
	f.UserID = a.User.ID
	f.WorkspaceID = f.Workspace(t, "LDAP control", "ctrl-"+uuid.NewString()[:8])
	runtime := f.Runtime(t, "shared", testutil.Cols{"daemon_id": "test-daemon"})
	agent := f.Agent(t, "agent", runtime)
	issue := f.Issue(t, "shared task")
	taskID := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "originator_user_id": a.User.ID, "accountable_user_id": a.User.ID, "status": "running", "dispatched_at": testutil.Raw("now()")})
	otherID := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "originator_user_id": b.User.ID, "accountable_user_id": b.User.ID, "status": "dispatched", "dispatched_at": testutil.Raw("now()")})
	task, e := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if e != nil {
		t.Fatal(e)
	}
	rt, e := h.Queries.GetAgentRuntime(context.Background(), parseUUID(runtime))
	if e != nil {
		t.Fatal(e)
	}
	binding, e := h.LDAP.Check(context.Background(), parseUUID(a.User.ID))
	if e != nil {
		t.Fatal(e)
	}
	control, e := h.ldapControlToken(task, rt, binding)
	if e != nil {
		t.Fatal(e)
	}
	router := chi.NewRouter()
	router.Use(h.LDAPDaemonAuth(middleware.DaemonAuth(h.Queries, nil, nil)))
	router.Post("/api/daemon/tasks/{taskId}/authorization", h.LDAPTaskAuthorization)
	router.Post("/api/daemon/tasks/{taskId}/cancel-ack", h.AckTaskCancelled)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", "/api/daemon/tasks/"+taskID+"/authorization", control, nil)).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", "/api/daemon/tasks/"+otherID+"/authorization", control, nil)).Want(401)
	protected := middleware.Auth(h.Queries, nil, nil)(h.RequireLDAPAccess(http.HandlerFunc(h.GetMe)))
	legacy, e := h.issueJWT(mustUser(t, h, a.User.ID))
	if e != nil {
		t.Fatal(e)
	}
	testutil.Call(t, protected.ServeHTTP, ldapRequest("GET", "/api/me", legacy, nil)).Want(401)
	for subject, p := range d.profiles {
		if p.Login == "alice" {
			d.disabled[subject] = true
		}
	}
	testutil.Call(t, protected.ServeHTTP, ldapRequest("GET", "/api/me", a.Token, nil)).Want(403)
	testutil.Call(t, protected.ServeHTTP, ldapRequest("GET", "/api/me", b.Token, nil)).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", "/api/daemon/tasks/"+taskID+"/authorization", control, nil)).Want(401)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", "/api/daemon/tasks/"+taskID+"/cancel-ack", control, map[string]string{"branch_name": "ldap-preserved"})).Want(200)
	task, e = h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if e != nil || task.Status != "cancelled" || !task.LdapStopAckAt.Valid || !strings.HasPrefix(task.FailureReason.String, "ldap_") {
		t.Fatalf("task not cancelled with reason: %+v %v", task, e)
	}
	otherTask, e := h.Queries.GetAgentTask(context.Background(), parseUUID(otherID))
	if e != nil || otherTask.Status != "dispatched" {
		t.Fatal("other employee task stopped", e)
	}
	// Task tokens inherit Bob's identity even though Alice enrolled the runtime.
	raw, e := auth.GenerateAgentTaskToken()
	if e != nil {
		t.Fatal(e)
	}
	_, e = h.TaskService.FinalizeTaskClaim(context.Background(), otherTask, db.CreateTaskTokenParams{
		TokenHash: auth.HashToken(raw), TaskID: otherTask.ID, AgentID: otherTask.AgentID, WorkspaceID: parseUUID(f.WorkspaceID), UserID: parseUUID(a.User.ID), ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
	}, service.CommentDeliveryReceipt{}, false, func(_ *db.Queries, token *db.CreateTaskTokenParams) error {
		token.UserID = parseUUID(a.User.ID)
		return nil
	}, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.Cleanup(t, `DELETE FROM task_token WHERE task_id=$1`, otherTask.ID)
	tt, e := h.Queries.GetTaskTokenByHash(context.Background(), auth.HashToken(raw))
	if e != nil || uuidToString(tt.UserID) != b.User.ID {
		t.Fatal("task token used runtime owner", e)
	}
	testutil.Call(t, protected.ServeHTTP, ldapRequest("GET", "/api/me", raw, nil)).Want(200)
	// A prior dispatch's capability must not authorize a later run of the task.
	f.Exec(t, `UPDATE agent_task_queue SET dispatched_at=dispatched_at+interval '1 second' WHERE id=$1`, task.ID)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", "/api/daemon/tasks/"+taskID+"/cancel-ack", control, nil)).Want(401)
}

func TestLDAPSharedAgentTaskLifecycle(t *testing.T) {
	h, directory, f := ldapTestHandler(t)
	employee := ldapEmployee(t, h, directory, f, "shared-owner")
	f.UserID = employee.User.ID
	publisherWS := f.Workspace(t, "LDAP publisher", "pub-"+uuid.NewString()[:8])
	f.WorkspaceID = publisherWS
	runtimeID := f.Runtime(t, "shared runtime", testutil.Cols{"daemon_id": "shared-daemon"})
	agentID := f.Agent(t, "shared Mika", runtimeID)
	receiverWS := f.Workspace(t, "LDAP receiver", "recv-"+uuid.NewString()[:8])
	f.Exec(t, `INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by) VALUES ($1, $2, $3)`, agentID, receiverWS, employee.User.ID)
	f.Cleanup(t, `DELETE FROM agent_workspace_share WHERE agent_id=$1`, agentID)
	f.WorkspaceID = receiverWS
	issueID := f.Issue(t, "shared task")
	taskID := f.Task(t, agentID, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID,
		"originator_user_id": employee.User.ID, "accountable_user_id": employee.User.ID,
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
	binding, err := h.LDAP.Check(context.Background(), parseUUID(employee.User.ID))
	if err != nil {
		t.Fatal(err)
	}
	control, err := h.ldapControlToken(task, runtime, binding)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(h.LDAPDaemonAuth(middleware.DaemonAuth(h.Queries, nil, nil)))
	router.Post("/api/daemon/tasks/{taskId}/authorization", h.LDAPTaskAuthorization)
	router.Post("/api/daemon/runtimes/{runtimeId}/tasks/{taskId}/prepare-lease", h.ExtendTaskPrepareLease)
	router.Post("/api/daemon/runtimes/{runtimeId}/tasks/{taskId}/skill-bundles/resolve", h.ResolveTaskSkillBundles)
	router.Post("/api/daemon/tasks/{taskId}/start", h.StartTask)
	router.Get("/api/daemon/tasks/{taskId}/status", h.GetTaskStatus)
	router.Post("/api/daemon/tasks/{taskId}/cancel-ack", h.AckTaskCancelled)
	taskPath := "/api/daemon/tasks/" + taskID
	runtimeTaskPath := "/api/daemon/runtimes/" + runtimeID + "/tasks/" + taskID
	var authorization struct {
		TaskID string `json:"task_id"`
		Epoch  string `json:"epoch"`
		TTL    int64  `json:"ttl_ms"`
	}
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", taskPath+"/authorization", control, nil)).Want(200).JSON(&authorization)
	if authorization.TaskID != taskID || authorization.Epoch != uuidToString(binding.Epoch) || authorization.TTL != ldapauth.ExecutionTTL.Milliseconds() {
		t.Fatalf("invalid shared-task authorization: %+v", authorization)
	}
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", runtimeTaskPath+"/prepare-lease", control, nil)).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", runtimeTaskPath+"/skill-bundles/resolve", control, map[string]any{"skills": []any{}})).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", taskPath+"/start", control, nil)).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", taskPath+"/authorization", control, nil)).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest("GET", taskPath+"/status", control, nil)).Want(200)
	testutil.Call(t, router.ServeHTTP, ldapRequest("POST", taskPath+"/cancel-ack", control, nil)).Want(200)
	task, err = h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil || task.Status != "cancelled" || !task.LdapStopAckAt.Valid {
		t.Fatalf("shared task stop receipt not settled: status=%s ack=%v err=%v", task.Status, task.LdapStopAckAt.Valid, err)
	}
}

func mustUser(t *testing.T, h *Handler, id string) db.User {
	t.Helper()
	u, e := h.Queries.GetUser(context.Background(), parseUUID(id))
	if e != nil {
		t.Fatal(e)
	}
	return u
}

func TestLDAPPATLogoutAndLegacyDaemon(t *testing.T) {
	h, d, f := ldapTestHandler(t)
	a := ldapEmployee(t, h, d, f, "alice")
	raw, err := auth.GeneratePATToken()
	if err != nil {
		t.Fatal(err)
	}
	pat, err := h.createPersonalAccessToken(context.Background(), a.User.ID, "test", raw, 24*time.Hour, nil, pgtype.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	f.Cleanup(t, `DELETE FROM personal_access_token WHERE id=$1`, pat.ID)
	protected := middleware.Auth(h.Queries, nil, nil)(h.RequireLDAPAccess(http.HandlerFunc(h.GetMe)))
	testutil.Call(t, protected.ServeHTTP, ldapRequest("GET", "/api/me", raw, nil)).Want(200)
	renew := middleware.Auth(h.Queries, nil, nil)(h.RequireLDAPAccess(http.HandlerFunc(h.RenewCurrentPersonalAccessToken)))
	testutil.Call(t, renew.ServeHTTP, ldapRequest("POST", "/api/tokens/current/renew", raw, nil)).Want(200)
	c, err := h.Queries.GetLDAPCredential(context.Background(), auth.HashToken(raw))
	if err != nil || time.Until(c.ExpiresAt.Time) < 80*24*time.Hour {
		t.Fatal("LDAP PAT expiry not renewed", err)
	}
	claim := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.ldapClaimAllowed(w, r) {
			w.WriteHeader(200)
		}
	})
	testutil.Call(t, claim.ServeHTTP, ldapRequest("POST", "/api/daemon/tasks/claim", raw, nil)).Want(426)
	req := ldapRequest("POST", "/api/daemon/tasks/claim", raw, nil)
	req.Header.Set("X-Client-Capabilities", ldapExecutionCapability)
	req.Header.Set("X-User-ID", a.User.ID)
	testutil.Call(t, claim.ServeHTTP, req).Want(200)
	testutil.Call(t, h.Logout, ldapRequest("POST", "/auth/logout", a.Token, nil)).Want(200)
	testutil.Call(t, protected.ServeHTTP, ldapRequest("GET", "/api/me", a.Token, nil)).Want(401)
	if _, err = h.Queries.RevokePersonalAccessToken(context.Background(), db.RevokePersonalAccessTokenParams{ID: pat.ID, UserID: pat.UserID}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.LDAP.AuthorizeCredential(context.Background(), a.User.ID, raw); err == nil {
		t.Fatal("revoked PAT still usable on an open socket")
	}
}
