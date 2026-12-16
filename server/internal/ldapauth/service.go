package ldapauth

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type Service struct {
	Pool        *pgxpool.Pool
	Queries     *db.Queries
	Directory   Directory
	DirectoryID string
	// LoginOnly uses the last successful Bind profile and local revocation state.
	// It never claims to detect later LDAP disablement or unavailability.
	LoginOnly bool
	wake      chan struct{}
	// Cancellation is supplied by the application to preserve task settlement.
	CancelTask     func(context.Context, pgtype.UUID, string) error
	DisconnectUser func(string)
}

func NewService(pool *pgxpool.Pool, d Directory, directoryID string) *Service {
	return &Service{Pool: pool, Queries: db.New(pool), Directory: d, DirectoryID: directoryID, wake: make(chan struct{}, 1)}
}

func conflict(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrConflict
	}
	return err
}

// VerificationReadError keeps an unavailable authority distinct from an
// authority that conclusively has no matching identity or execution.
func VerificationReadError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRevoked
	}
	return ErrUnavailable
}

type LoginResult struct {
	db.User
	Epoch pgtype.UUID
}

// Login serializes provisioning by stable subject. Only this password-backed
// path reactivates a revoked binding; online checks can never resurrect it.
func (s *Service) Login(ctx context.Context, login, password string) (LoginResult, error) {
	p, err := s.Directory.Authenticate(ctx, login, password)
	if err != nil {
		return LoginResult{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	defer tx.Rollback(ctx)
	// A transaction lock prevents duplicate first-login creation across replicas.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", s.DirectoryID+"/"+p.Subject); err != nil {
		return LoginResult{}, err
	}
	// Recheck the enabled profile after Bind and subject serialization, including
	// first login. A stale successful Bind never provisions a disabled employee.
	if !s.LoginOnly {
		fresh, err := s.Directory.Lookup(ctx, p.Subject)
		if err != nil {
			return LoginResult{}, err
		}
		if fresh.Subject != p.Subject {
			return LoginResult{}, ErrProfile
		}
		p = fresh
	}
	q := s.Queries.WithTx(tx)
	b, err := q.GetLDAPBindingBySubject(ctx, db.GetLDAPBindingBySubjectParams{DirectoryID: s.DirectoryID, SubjectID: p.Subject})
	var u db.User
	if errors.Is(err, pgx.ErrNoRows) {
		// Serialize case-insensitive email comparisons without changing old users.
		if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,1))", p.Email); err != nil {
			return LoginResult{}, err
		}
		if _, err = q.FindLDAPEmailConflict(ctx, db.FindLDAPEmailConflictParams{Lower: p.Email, ID: pgtype.UUID{Bytes: uuid.Nil, Valid: true}}); err == nil {
			return LoginResult{}, ErrConflict
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return LoginResult{}, err
		}
		u, err = q.CreateUser(ctx, db.CreateUserParams{Name: p.Name, Email: p.Email})
		if err != nil {
			return LoginResult{}, conflict(err)
		}
		b, err = q.CreateLDAPBinding(ctx, db.CreateLDAPBindingParams{DirectoryID: s.DirectoryID, SubjectID: p.Subject, UserID: u.ID, LoginName: p.Login})
		if err != nil {
			return LoginResult{}, conflict(err)
		}
	} else if err != nil {
		return LoginResult{}, err
	} else {
		b, err = q.LockLDAPBinding(ctx, b.UserID)
		if err != nil {
			return LoginResult{}, err
		}
		if !s.LoginOnly {
			fresh, err := s.Directory.Lookup(ctx, b.SubjectID)
			if err != nil {
				return LoginResult{}, err
			}
			if fresh.Subject != p.Subject {
				return LoginResult{}, ErrProfile
			}
			p = fresh
		}
	}
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,1))", p.Email); err != nil {
		return LoginResult{}, err
	}
	if _, err = q.FindLDAPEmailConflict(ctx, db.FindLDAPEmailConflictParams{Lower: p.Email, ID: b.UserID}); err == nil {
		return LoginResult{}, ErrConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return LoginResult{}, err
	}
	u, err = q.UpdateLDAPUserProfile(ctx, db.UpdateLDAPUserProfileParams{ID: b.UserID, Name: p.Name, Email: p.Email})
	if err != nil {
		return LoginResult{}, conflict(err)
	}
	if _, err = q.ActivateLDAPBinding(ctx, db.ActivateLDAPBindingParams{UserID: b.UserID, Epoch: b.Epoch, LoginName: p.Login}); err != nil {
		return LoginResult{}, err
	}
	return LoginResult{User: u, Epoch: b.Epoch}, tx.Commit(ctx)
}

// Check validates local state and, in search mode, live directory state.
// The second DB read prevents a lookup from overriding a concurrent revoke.
func (s *Service) Check(ctx context.Context, userID pgtype.UUID) (db.LdapUserBinding, error) {
	b, err := s.Queries.GetLDAPBinding(ctx, userID)
	if err != nil {
		return b, VerificationReadError(err)
	}
	if b.DirectoryID != s.DirectoryID || b.State != "active" {
		return b, ErrRevoked
	}
	if s.LoginOnly {
		return b, nil
	}
	p, err := s.Directory.Lookup(ctx, b.SubjectID)
	if err != nil && !errors.Is(err, ErrDisabled) && !errors.Is(err, ErrProfile) {
		return b, ErrUnavailable
	}
	if err != nil || p.Subject != b.SubjectID {
		// Revocation has its own bounded context so a disconnected HTTP caller
		// cannot prevent a conclusive identity failure from being persisted.
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if e := s.Revoke(revokeCtx, b.UserID, "disabled"); e != nil {
			slog.Error("LDAP revocation persistence failed", "user_id", util.UUIDToString(b.UserID), "error", e)
		}
		if errors.Is(err, ErrDisabled) {
			return b, ErrDisabled
		}
		return b, ErrProfile
	}
	// Keep invitation matching tied to today's directory email, even when the
	// employee has not signed in again since the address changed.
	if err = s.syncProfile(ctx, b, p); err != nil {
		return b, err
	}
	current, err := s.Queries.GetLDAPBinding(ctx, b.UserID)
	if err != nil {
		return b, VerificationReadError(err)
	}
	if current.State != "active" || current.Epoch != b.Epoch {
		return current, ErrRevoked
	}
	return current, nil
}

func (s *Service) Revoke(ctx context.Context, userID pgtype.UUID, state string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	_, err = q.RevokeLDAPBinding(ctx, db.RevokeLDAPBindingParams{UserID: userID, State: state})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err = q.RevokeLDAPPersonalTokens(ctx, userID); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if s.DisconnectUser != nil {
		s.DisconnectUser(util.UUIDToString(userID))
	}
	// Cancellation runs outside the caller's transaction. An enqueue or retry
	// may hold task/chat locks while discovering revocation; synchronous task
	// settlement here would wait on those same locks. The durable binding and
	// execution lease already reject further work while the worker settles it.
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

type epochContextKey struct{}

func WithEpoch(ctx context.Context, epoch pgtype.UUID) context.Context {
	return context.WithValue(ctx, epochContextKey{}, epoch)
}

func (s *Service) RegisterCredential(ctx context.Context, userID pgtype.UUID, token string, expiry time.Time) error {
	b, err := s.Check(ctx, userID)
	if err != nil {
		return err
	}
	if expected, ok := ctx.Value(epochContextKey{}).(pgtype.UUID); ok && expected != b.Epoch {
		return ErrRevoked
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	locked, err := q.LockLDAPBinding(ctx, userID)
	if err != nil {
		return err
	}
	if locked.State != "active" || locked.Epoch != b.Epoch {
		return ErrRevoked
	}
	if err = q.CreateLDAPCredential(ctx, db.CreateLDAPCredentialParams{TokenHash: auth.HashToken(token), UserID: userID, Epoch: b.Epoch, ExpiresAt: pgtype.Timestamptz{Time: expiry, Valid: true}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) IssueToken(ctx context.Context, user db.User) (string, error) {
	expiry := time.Now().Add(auth.AuthTokenTTL())
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": util.UUIDToString(user.ID), "email": user.Email, "name": user.Name, "jti": uuid.NewString(), "iat": time.Now().Unix(), "exp": expiry.Unix(), "provider": "ldap"}).SignedString(auth.JWTSecret())
	if err != nil {
		return "", err
	}
	if err = s.RegisterCredential(ctx, user.ID, token, expiry); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Service) AuthorizeCredential(ctx context.Context, userID, token string) (pgtype.UUID, error) {
	// User-revoked PATs must close existing sockets too; a native auth cache
	// must not extend their life until the next reconnect.
	if strings.HasPrefix(token, "mul_") {
		if _, err := s.Queries.GetPersonalAccessTokenByHash(ctx, auth.HashToken(token)); err != nil {
			return pgtype.UUID{}, VerificationReadError(err)
		}
	}
	c, err := s.Queries.GetLDAPCredential(ctx, auth.HashToken(token))
	if err != nil {
		return pgtype.UUID{}, VerificationReadError(err)
	}
	if util.UUIDToString(c.UserID) != userID {
		return c.Epoch, ErrRevoked
	}
	b, err := s.Check(ctx, c.UserID)
	if err != nil {
		return c.Epoch, err
	}
	if b.Epoch != c.Epoch {
		return c.Epoch, ErrRevoked
	}
	return b.Epoch, nil
}

// TaskOriginator excludes accountable/agent/runtime owners: those are audit or
// infrastructure identities, not the human who authorized this execution.
func TaskOriginator(task db.AgentTaskQueue) pgtype.UUID {
	if task.OriginatorUserID.Valid {
		return task.OriginatorUserID
	}
	return task.InitiatorUserID
}

func (s *Service) AuthorizeTask(ctx context.Context, task db.AgentTaskQueue) (db.LdapUserBinding, error) {
	uid := TaskOriginator(task)
	if !uid.Valid {
		return db.LdapUserBinding{}, ErrRevoked
	}
	b, err := s.Check(ctx, uid)
	if err != nil {
		return b, err
	}
	return b, s.checkTaskGeneration(ctx, task, b)
}

func (s *Service) checkTaskGeneration(ctx context.Context, task db.AgentTaskQueue, b db.LdapUserBinding) error {
	uid := TaskOriginator(task)
	if b.RevokedAt.Valid && !task.CreatedAt.Time.After(b.RevokedAt.Time) {
		return ErrRevoked
	}
	// Automatic retries and delegated descendants retain the authorization of
	// their source. Manual reruns are new human actions and are not traversed.
	seen := map[pgtype.UUID]bool{task.ID: true}
	pending := []pgtype.UUID{task.RetryOfTaskID, task.DelegatedFromTaskID, task.ParentTaskID}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !id.Valid || seen[id] {
			continue
		}
		seen[id] = true
		if len(seen) > 256 {
			return ErrRevoked
		}
		parent, e := s.Queries.GetAgentTask(ctx, id)
		if e != nil {
			return VerificationReadError(e)
		}
		if TaskOriginator(parent) == uid && b.RevokedAt.Valid && !parent.CreatedAt.Time.After(b.RevokedAt.Time) {
			return ErrRevoked
		}
		pending = append(pending, parent.RetryOfTaskID, parent.DelegatedFromTaskID, parent.ParentTaskID)
	}
	return nil
}

// Run repairs incomplete cancellation after a crash and checks idle identities.
// Each replica runs this idempotent sweep; request checks remain uncached.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(MonitorInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
			bindings, err := s.Queries.ListLDAPBindings(ctx, s.DirectoryID)
			if err != nil {
				slog.Error("LDAP monitor read failed", "error", err)
				continue
			}
			sem := make(chan struct{}, 8)
			done := make(chan struct{}, len(bindings))
			for _, b := range bindings {
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				go func(id pgtype.UUID) { defer func() { <-sem; done <- struct{}{} }(); _, _ = s.Check(ctx, id) }(b.UserID)
			}
			for range bindings {
				select {
				case <-done:
				case <-ctx.Done():
					return
				}
			}
		}
		s.reconcileTasks(ctx)
		_ = s.Queries.DeleteExpiredLDAPCredentials(ctx)
	}
}

func (s *Service) reconcileTasks(ctx context.Context) {
	tasks, err := s.Queries.ListLDAPTasksToCheck(ctx)
	if err != nil {
		return
	}
	for _, task := range tasks {
		b, e := s.Queries.GetLDAPBinding(ctx, TaskOriginator(task))
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			slog.Warn("LDAP task authorization check unavailable", "task_id", util.UUIDToString(task.ID), "error", e)
			continue
		}
		if e == nil && b.DirectoryID == s.DirectoryID && b.State == "active" {
			e = s.checkTaskGeneration(ctx, task, b)
			if errors.Is(e, ErrUnavailable) {
				slog.Warn("LDAP task generation check unavailable", "task_id", util.UUIDToString(task.ID))
				continue
			}
			if e == nil {
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		if s.CancelTask == nil {
			continue
		}
		stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		e = s.CancelTask(stopCtx, task.ID, "ldap_authorization_revoked")
		cancel()
		if e != nil {
			slog.Error("LDAP task cancellation failed", "task_id", util.UUIDToString(task.ID), "error", e)
		}
	}
}

func (s *Service) syncProfile(ctx context.Context, b db.LdapUserBinding, p Profile) error {
	u, err := s.Queries.GetUser(ctx, b.UserID)
	if err != nil {
		return ErrUnavailable
	}
	if u.Email == p.Email && u.Name == p.Name {
		return nil
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ErrUnavailable
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	locked, err := q.LockLDAPBinding(ctx, b.UserID)
	if err != nil {
		return ErrUnavailable
	}
	if locked.State != "active" || locked.Epoch != b.Epoch {
		return ErrRevoked
	}
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,1))", p.Email); err != nil {
		return ErrUnavailable
	}
	if _, err = q.FindLDAPEmailConflict(ctx, db.FindLDAPEmailConflictParams{Lower: p.Email, ID: b.UserID}); err == nil {
		return ErrConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return ErrUnavailable
	}
	if _, err = q.UpdateLDAPUserProfile(ctx, db.UpdateLDAPUserProfileParams{ID: b.UserID, Name: p.Name, Email: p.Email}); err != nil {
		return conflict(err)
	}
	return tx.Commit(ctx)
}
