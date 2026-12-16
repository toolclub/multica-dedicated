package ldapauth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type verificationReadFault struct {
	db.DBTX
	query string
	err   error
}

func (f verificationReadFault) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if strings.HasPrefix(query, "-- name: "+f.query+" :one\n") {
		return verificationErrorRow{err: f.err}
	}
	return f.DBTX.QueryRow(ctx, query, args...)
}

type verificationErrorRow struct{ err error }

func (r verificationErrorRow) Scan(...any) error { return r.err }

type lookupDirectory struct {
	Directory
	lookup func(context.Context, string) (Profile, error)
}

func (d lookupDirectory) Lookup(ctx context.Context, subject string) (Profile, error) {
	return d.lookup(ctx, subject)
}

func TestLDAPTemporaryDirectoryFailurePreservesCredentialAndEpoch(t *testing.T) {
	for _, reason := range []string{"unavailable", "cancelled", "unexpected"} {
		t.Run(reason, func(t *testing.T) {
			s, directory, fixture := testService(t)
			employee := addEmployee(directory, "alice")
			user := loginEmployee(t, s, employee)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			token, err := s.IssueToken(ctx, user)
			if err != nil {
				t.Fatal(err)
			}
			patID := fixture.Insert(t, "personal_access_token", testutil.Cols{
				"user_id": user.ID, "name": "temporary failure regression", "token_hash": auth.HashToken(uuid.NewString()), "token_prefix": "test",
			})
			before, err := s.Queries.GetLDAPBinding(ctx, user.ID)
			if err != nil {
				t.Fatal(err)
			}
			disconnected := false
			s.DisconnectUser = func(string) { disconnected = true }
			s.Directory = lookupDirectory{Directory: directory, lookup: func(context.Context, string) (Profile, error) {
				switch reason {
				case "cancelled":
					cancel()
					return Profile{}, ctx.Err()
				case "unexpected":
					return Profile{}, errors.New("directory connection reset")
				default:
					return Profile{}, ErrUnavailable
				}
			}}
			if _, err := s.AuthorizeCredential(ctx, util.UUIDToString(user.ID), token); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("temporary lookup must deny this request as unavailable: %v", err)
			}
			after, err := s.Queries.GetLDAPBinding(context.Background(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.State != "active" || after.Epoch != before.Epoch || after.RevokedAt.Valid || disconnected {
				t.Fatalf("temporary lookup revoked identity: before=%+v after=%+v disconnected=%v", before, after, disconnected)
			}
			if n := fixture.Count(t, `SELECT count(*) FROM personal_access_token WHERE id=$1 AND NOT revoked`, patID); n != 1 {
				t.Fatal("temporary lookup revoked the employee's PAT")
			}
			select {
			case <-s.wake:
				t.Fatal("temporary lookup scheduled persistent revocation")
			default:
			}
			s.Directory = directory
			if _, err := s.AuthorizeCredential(context.Background(), util.UUIDToString(user.ID), token); err != nil {
				t.Fatalf("original credential must work after directory recovery: %v", err)
			}
		})
	}
}

func TestLDAPConclusiveDirectoryIdentityFailureStillRevokes(t *testing.T) {
	for _, reason := range []string{"disabled", "ambiguous", "subject_changed"} {
		t.Run(reason, func(t *testing.T) {
			s, directory, _ := testService(t)
			employee := addEmployee(directory, "alice")
			user := loginEmployee(t, s, employee)
			before, err := s.Queries.GetLDAPBinding(context.Background(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			s.Directory = lookupDirectory{Directory: directory, lookup: func(context.Context, string) (Profile, error) {
				if reason == "disabled" {
					return Profile{}, ErrDisabled
				}
				if reason == "ambiguous" {
					return Profile{}, ErrProfile
				}
				changed := employee
				changed.Subject = uuid.NewString()
				return changed, nil
			}}
			_, err = s.Check(context.Background(), user.ID)
			if reason == "disabled" && !errors.Is(err, ErrDisabled) || reason != "disabled" && !errors.Is(err, ErrProfile) {
				t.Fatalf("unexpected definitive identity failure: %v", err)
			}
			after, err := s.Queries.GetLDAPBinding(context.Background(), user.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.State != "disabled" || after.Epoch == before.Epoch || !after.RevokedAt.Valid {
				t.Fatalf("definitive identity failure did not persist revocation: %+v", after)
			}
		})
	}
}

func TestLDAPCredentialReadFailuresDistinguishMissingFromUnavailable(t *testing.T) {
	s, directory, _ := testService(t)
	employee := addEmployee(directory, "alice")
	user := loginEmployee(t, s, employee)
	for _, query := range []string{"GetLDAPCredential", "GetPersonalAccessTokenByHash", "GetLDAPBinding"} {
		for _, fault := range []error{pgx.ErrNoRows, context.DeadlineExceeded, context.Canceled, errors.New("database unavailable")} {
			t.Run(query+"/"+fault.Error(), func(t *testing.T) {
				s.Queries = db.New(s.Pool)
				token, err := s.IssueToken(context.Background(), user)
				if err != nil {
					t.Fatal(err)
				}
				if query == "GetPersonalAccessTokenByHash" {
					token = "mul_test_query_failure"
				}
				s.Queries = db.New(verificationReadFault{DBTX: s.Pool, query: query, err: fault})
				_, err = s.AuthorizeCredential(context.Background(), util.UUIDToString(user.ID), token)
				want := ErrUnavailable
				if errors.Is(fault, pgx.ErrNoRows) {
					want = ErrRevoked
				}
				if !errors.Is(err, want) {
					t.Fatalf("%s: got %v want %v", query, err, want)
				}
			})
		}
	}
}

func TestLDAPTaskGenerationAndReconciliationDoNotRevokeOnReadFailure(t *testing.T) {
	s, directory, fixture := testService(t)
	employee := addEmployee(directory, "alice")
	user := loginEmployee(t, s, employee)
	fixture.UserID = util.UUIDToString(user.ID)
	fixture.WorkspaceID = fixture.Workspace(t, "LDAP recovery", "ldap-recovery-"+uuid.NewString()[:8])
	runtime := fixture.Runtime(t, "test runtime")
	agent := fixture.Agent(t, "test agent", runtime)
	issue := fixture.Issue(t, "test issue")
	parent := fixture.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue, "originator_user_id": user.ID, "accountable_user_id": user.ID, "status": "failed"})
	taskID := fixture.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue, "originator_user_id": user.ID, "accountable_user_id": user.ID, "retry_of_task_id": parent, "status": "running"})
	task, err := s.Queries.GetAgentTask(context.Background(), util.MustParseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	cancelled := false
	s.CancelTask = func(_ context.Context, id pgtype.UUID, _ string) error {
		if id == task.ID {
			cancelled = true
		}
		return nil
	}
	for _, query := range []string{"GetLDAPBinding", "GetAgentTask"} {
		for _, fault := range []error{context.DeadlineExceeded, context.Canceled, errors.New("database reset")} {
			t.Run(query+"/"+fault.Error(), func(t *testing.T) {
				s.Queries = db.New(verificationReadFault{DBTX: s.Pool, query: query, err: fault})
				if _, err := s.AuthorizeTask(context.Background(), task); !errors.Is(err, ErrUnavailable) {
					t.Fatalf("authorization lost transient error classification: %v", err)
				}
				s.reconcileTasks(context.Background())
				if cancelled {
					t.Fatal("temporary verification failure cancelled the running task")
				}
			})
		}
	}
	s.Queries = db.New(verificationReadFault{DBTX: s.Pool, query: "GetAgentTask", err: pgx.ErrNoRows})
	if _, err := s.AuthorizeTask(context.Background(), task); !errors.Is(err, ErrRevoked) {
		t.Fatalf("missing authorization ancestor must still reject: %v", err)
	}
	s.reconcileTasks(context.Background())
	if !cancelled {
		t.Fatal("missing authorization ancestor did not cancel execution")
	}
}
