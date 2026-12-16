package ldapauth

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type fakeDirectory struct {
	mu          sync.Mutex
	profiles    map[string]Profile
	disabled    map[string]bool
	unavailable bool
}

type loginOnlyDirectory struct {
	*fakeDirectory
	lookupCalls int
}

// Lookup is unavailable without a service account and must never be used here.
func (d *loginOnlyDirectory) Lookup(context.Context, string) (Profile, error) {
	d.lookupCalls++
	return Profile{}, ErrUnavailable
}

func TestLDAPDirectBindUsesLocalSessionAndRevocation(t *testing.T) {
	s, d, _ := testService(t)
	direct := &loginOnlyDirectory{fakeDirectory: d}
	s.Directory, s.LoginOnly = direct, true
	p := addEmployee(d, "alice")
	ctx := context.Background()
	first, err := s.Login(ctx, p.Login, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.IssueToken(WithEpoch(ctx, first.Epoch), first.User)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.disabled[p.Subject] = true
	d.mu.Unlock()
	if _, err := s.Login(ctx, p.Login, "test-password"); !errors.Is(err, ErrCredentials) {
		t.Fatalf("disabled Bind accepted: %v", err)
	}
	if _, err := s.AuthorizeCredential(ctx, util.UUIDToString(first.ID), token); err != nil {
		t.Fatalf("login-only session attempted directory revalidation: %v", err)
	}
	if err := s.Revoke(ctx, first.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthorizeCredential(ctx, util.UUIDToString(first.ID), token); !errors.Is(err, ErrRevoked) {
		t.Fatalf("local revoke ignored: %v", err)
	}
	d.mu.Lock()
	d.disabled[p.Subject] = false
	p.Name = "Updated Alice"
	d.profiles[p.Subject] = p
	d.mu.Unlock()
	again, err := s.Login(ctx, p.Login, "test-password")
	if err != nil || again.ID != first.ID || again.Name != p.Name {
		t.Fatalf("repeat login: %+v, %v", again, err)
	}
	if _, err := s.AuthorizeCredential(ctx, util.UUIDToString(first.ID), token); !errors.Is(err, ErrRevoked) {
		t.Fatalf("old token resurrected: %v", err)
	}
	if direct.lookupCalls != 0 {
		t.Fatal("login-only mode used background LDAP Lookup")
	}
}

func (d *fakeDirectory) Authenticate(ctx context.Context, login, password string) (Profile, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if password != "test-password" {
		return Profile{}, ErrCredentials
	}
	for _, p := range d.profiles {
		if p.Login == login {
			if d.disabled[p.Subject] {
				return Profile{}, ErrCredentials
			}
			return p, nil
		}
	}
	return Profile{}, ErrCredentials
}
func (d *fakeDirectory) Lookup(ctx context.Context, subject string) (Profile, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return Profile{}, ErrUnavailable
	}
	if d.disabled[subject] {
		return Profile{}, ErrDisabled
	}
	p, ok := d.profiles[subject]
	if !ok {
		return Profile{}, ErrDisabled
	}
	return p, nil
}

func testService(t *testing.T) (*Service, *fakeDirectory, *testutil.Fixture) {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL required")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	d := &fakeDirectory{profiles: map[string]Profile{}, disabled: map[string]bool{}}
	directoryID := "test-" + uuid.NewString()
	s := NewService(pool, d, directoryID)
	f := testutil.New(pool, "", "")
	t.Cleanup(func() {
		f.Exec(t, `DELETE FROM ldap_credential WHERE user_id IN (SELECT user_id FROM ldap_user_binding WHERE directory_id=$1)`, directoryID)
		f.Exec(t, `DELETE FROM "user" WHERE id IN (SELECT user_id FROM ldap_user_binding WHERE directory_id=$1)`, directoryID)
		f.Exec(t, `DELETE FROM ldap_user_binding WHERE directory_id=$1`, directoryID)
	})
	return s, d, f
}
func addEmployee(d *fakeDirectory, login string) Profile {
	p := Profile{Subject: uuid.NewString(), Login: login, Name: login, Email: uuid.NewString() + "@example.com"}
	d.mu.Lock()
	d.profiles[p.Subject] = p
	d.mu.Unlock()
	return p
}
func loginEmployee(t *testing.T, s *Service, p Profile) db.User {
	t.Helper()
	u, e := s.Login(context.Background(), p.Login, "test-password")
	if e != nil {
		t.Fatal(e)
	}
	return u.User
}

func TestLDAPConcurrentProvisioningAndEmailChange(t *testing.T) {
	s, d, f := testService(t)
	p := addEmployee(d, "alice")
	ctx := context.Background()
	results := make(chan db.User, 8)
	errs := make(chan error, 8)
	for range 8 {
		go func() { u, e := s.Login(ctx, p.Login, "test-password"); results <- u.User; errs <- e }()
	}
	var id pgtype.UUID
	for range 8 {
		u := <-results
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
		if id.Valid && u.ID != id {
			t.Fatal("duplicate user created")
		}
		id = u.ID
	}
	if n := f.Count(t, `SELECT count(*) FROM ldap_user_binding WHERE directory_id=$1`, s.DirectoryID); n != 1 {
		t.Fatalf("bindings=%d", n)
	}
	p.Email = uuid.NewString() + "@example.com"
	d.mu.Lock()
	d.profiles[p.Subject] = p
	d.mu.Unlock()
	u := loginEmployee(t, s, p)
	if u.ID != id || u.Email != p.Email {
		t.Fatal("email update changed identity")
	}
}

func TestLDAPRejectsOldUsersAndEmailCollisions(t *testing.T) {
	s, d, f := testService(t)
	p := addEmployee(d, "alice")
	old := f.User(t, "old", p.Email)
	if _, e := s.Login(context.Background(), p.Login, "test-password"); !errors.Is(e, ErrConflict) {
		t.Fatalf("collision: %v", e)
	}
	if _, e := s.AuthorizeCredential(context.Background(), old, "old-token"); !errors.Is(e, ErrRevoked) {
		t.Fatal("old token accepted")
	}
	if n := f.Count(t, `SELECT count(*) FROM ldap_user_binding WHERE user_id=$1`, old); n != 0 {
		t.Fatal("old user linked")
	}
}

func TestLDAPRevokeSurvivesReenableAndCancelsOnlyOriginator(t *testing.T) {
	s, d, f := testService(t)
	p := addEmployee(d, "alice")
	other := addEmployee(d, "bob")
	u := loginEmployee(t, s, p)
	v := loginEmployee(t, s, other)
	ctx := context.Background()
	token, e := s.IssueToken(ctx, u)
	if e != nil {
		t.Fatal(e)
	}
	otherToken, e := s.IssueToken(ctx, v)
	if e != nil {
		t.Fatal(e)
	}
	f.UserID = util.UUIDToString(u.ID)
	f.WorkspaceID = f.Workspace(t, "LDAP", "ldap-"+uuid.NewString()[:8])
	runtime := f.Runtime(t, "Shared")
	issue := f.Issue(t, "shared issue")
	agent := f.Agent(t, "shared", runtime)
	mine := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "originator_user_id": u.ID, "accountable_user_id": u.ID, "status": "running"})
	theirs := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "originator_user_id": v.ID, "accountable_user_id": v.ID, "status": "running"})
	cancelled := map[string]bool{}
	s.CancelTask = func(_ context.Context, id pgtype.UUID, reason string) error {
		cancelled[util.UUIDToString(id)] = true
		return nil
	}
	closed := ""
	s.DisconnectUser = func(id string) { closed = id }
	d.mu.Lock()
	d.disabled[p.Subject] = true
	d.mu.Unlock()
	if _, e = s.AuthorizeCredential(ctx, util.UUIDToString(u.ID), token); !errors.Is(e, ErrDisabled) {
		t.Fatalf("disable: %v", e)
	}
	s.reconcileTasks(ctx)
	if !cancelled[mine] || cancelled[theirs] || closed != util.UUIDToString(u.ID) {
		t.Fatalf("wrong revoke scope: %#v closed=%s", cancelled, closed)
	}
	if _, e = s.AuthorizeCredential(ctx, util.UUIDToString(v.ID), otherToken); e != nil {
		t.Fatalf("other employee rejected: %v", e)
	}
	d.mu.Lock()
	delete(d.disabled, p.Subject)
	d.mu.Unlock()
	if _, e = s.AuthorizeCredential(ctx, util.UUIDToString(u.ID), token); !errors.Is(e, ErrRevoked) {
		t.Fatal("directory reenable resurrected old token")
	}
	loginEmployee(t, s, p)
	if _, e = s.AuthorizeCredential(ctx, util.UUIDToString(u.ID), token); !errors.Is(e, ErrRevoked) {
		t.Fatal("relogin resurrected old token")
	}
	fresh, e := s.IssueToken(ctx, u)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.AuthorizeCredential(ctx, util.UUIDToString(u.ID), fresh); e != nil {
		t.Fatal(e)
	}
	task, e := s.Queries.GetAgentTask(ctx, util.MustParseUUID(mine))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.AuthorizeTask(ctx, task); !errors.Is(e, ErrRevoked) {
		t.Fatal("old task resurrected after relogin")
	}
	child := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "originator_user_id": u.ID, "accountable_user_id": u.ID, "retry_of_task_id": task.ID, "created_at": time.Now().Add(time.Second)})
	task, e = s.Queries.GetAgentTask(ctx, util.MustParseUUID(child))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.AuthorizeTask(ctx, task); !errors.Is(e, ErrRevoked) {
		t.Fatal("retry escaped source revocation")
	}
}

func TestLDAPUnavailableDoesNotBecomeDirectoryDisabled(t *testing.T) {
	s, d, _ := testService(t)
	p := addEmployee(d, "alice")
	u := loginEmployee(t, s, p)
	d.mu.Lock()
	d.unavailable = true
	d.mu.Unlock()
	if _, e := s.Check(context.Background(), u.ID); !errors.Is(e, ErrUnavailable) {
		t.Fatal(e)
	}
	b, e := s.Queries.GetLDAPBinding(context.Background(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	if b.State != "active" {
		t.Fatal(b.State)
	}
}

func TestLDAPOnlineProfileSyncAndIssuanceEpoch(t *testing.T) {
	s, d, f := testService(t)
	p := addEmployee(d, "alice")
	login, err := s.Login(context.Background(), p.Login, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	p.Email = uuid.NewString() + "@example.com"
	d.mu.Lock()
	d.profiles[p.Subject] = p
	d.mu.Unlock()
	if _, err = s.Check(context.Background(), login.ID); err != nil {
		t.Fatal(err)
	}
	u, err := s.Queries.GetUser(context.Background(), login.ID)
	if err != nil || u.Email != p.Email {
		t.Fatal("live profile did not update", err)
	}
	if err = s.Revoke(context.Background(), login.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	loginEmployee(t, s, p)
	if _, err = s.IssueToken(WithEpoch(context.Background(), login.Epoch), u); !errors.Is(err, ErrRevoked) {
		t.Fatalf("old login response issued new epoch: %v", err)
	}
	collision := uuid.NewString() + "@example.com"
	f.User(t, "old", collision)
	p.Email = collision
	d.mu.Lock()
	d.profiles[p.Subject] = p
	d.mu.Unlock()
	if _, err = s.Check(context.Background(), login.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("live email collision accepted: %v", err)
	}
}

func TestLDAPRevocationDoesNotWaitOnTaskTransaction(t *testing.T) {
	s, d, _ := testService(t)
	p := addEmployee(d, "alice")
	u := loginEmployee(t, s, p)
	called := false
	s.CancelTask = func(context.Context, pgtype.UUID, string) error { called = true; return nil }
	d.mu.Lock()
	d.disabled[p.Subject] = true
	d.mu.Unlock()
	if _, err := s.Check(context.Background(), u.ID); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
	if called {
		t.Fatal("task settlement ran inside authorization caller")
	}
	select {
	case <-s.wake:
	default:
		t.Fatal("revocation did not wake cancellation worker")
	}
}
