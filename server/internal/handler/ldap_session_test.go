package handler

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestLDAPSessionRenewalRegistersCredential(t *testing.T) {
	for _, cookieMode := range []bool{false, true} {
		name := "bearer"
		if cookieMode {
			name = "cookie"
		}
		t.Run(name, func(t *testing.T) {
			h, directory, fixture := ldapTestHandler(t)
			employee := ldapEmployee(t, h, directory, fixture, "renew-"+name)
			claims, err := auth.ParseSessionToken(employee.Token)
			if err != nil {
				t.Fatal(err)
			}
			expiry := time.Now().Add(auth.AuthRenewThreshold() / 2)
			claims["exp"] = expiry.Unix()
			old, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(auth.JWTSecret())
			if err != nil {
				t.Fatal(err)
			}
			if err := h.LDAP.RegisterCredential(context.Background(), parseUUID(employee.User.ID), old, expiry); err != nil {
				t.Fatal(err)
			}
			next := http.HandlerFunc(h.RefreshSession)
			req := ldapRequest("POST", "/api/auth/refresh", old, nil)
			if cookieMode {
				next = h.GetMe
				req = testutil.JSONRequest("GET", "/api/me", nil)
				req.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: old})
			}
			protected := middleware.Auth(h.Queries, nil, nil)(h.RequireLDAPAccess(next))
			response := testutil.Call(t, protected.ServeHTTP, req).Want(http.StatusOK)
			renewed := ""
			if cookieMode {
				for _, c := range response.Result().Cookies() {
					if c.Name == auth.AuthCookieName {
						renewed = c.Value
					}
				}
			} else {
				var body RefreshSessionResponse
				response.JSON(&body)
				if !body.Renewed {
					t.Fatal("session was not renewed")
				}
				renewed = body.Token
			}
			if renewed == "" || renewed == old {
				t.Fatal("missing fresh session")
			}
			if _, err := h.LDAP.AuthorizeCredential(context.Background(), employee.User.ID, renewed); err != nil {
				t.Fatalf("new credential is not registered: %v", err)
			}
			renewedClaims, err := auth.ParseSessionToken(renewed)
			if err != nil || renewedClaims["provider"] != "ldap" {
				t.Fatalf("LDAP identity lost: %v", err)
			}
			// A directory revocation must invalidate both generations.
			for subject := range directory.profiles {
				directory.disabled[subject] = true
			}
			for _, token := range []string{old, renewed} {
				if _, err := h.LDAP.AuthorizeCredential(context.Background(), employee.User.ID, token); err == nil {
					t.Fatal("revocation did not invalidate the session")
				}
			}
		})
	}
}

func TestStartClaimHonorsExecutionAuthorization(t *testing.T) {
	for _, status := range []string{"dispatched", "running"} {
		t.Run(status, func(t *testing.T) {
			id, runtimeID, generation := startClaimFixture(t, status)
			denied := errors.New("execution authorization revoked")
			svc := &service.TaskService{Queries: testHandler.Queries, TxStarter: testPool,
				AuthorizeExecution: func(context.Context, db.AgentTaskQueue) error { return denied },
			}
			_, _, err := svc.StartTaskForClaim(context.Background(), db.LockAgentTaskStartClaimParams{
				ID: parseUUID(id), RuntimeID: parseUUID(runtimeID), DispatchedAt: pgtype.Timestamptz{Time: generation, Valid: true},
			})
			if !errors.Is(err, denied) {
				t.Fatalf("start/replay bypassed authorization: %v", err)
			}
			var after string
			dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, id).Scan(&after)
			if after != status {
				t.Fatalf("unauthorized start changed status to %s", after)
			}
		})
	}
}
