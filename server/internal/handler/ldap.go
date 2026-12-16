package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/executionlease"
	webhookpolicy "github.com/multica-ai/multica/server/internal/seeyon/webhooks"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const ldapExecutionCapability = "ldap-execution-lease-v1"

func ldapError(w http.ResponseWriter, err error) {
	status := http.StatusUnauthorized
	switch {
	case errors.Is(err, ldapauth.ErrUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, ldapauth.ErrDisabled):
		status = http.StatusForbidden
	case errors.Is(err, ldapauth.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, ldapauth.ErrProfile):
		status = http.StatusForbidden
	case errors.Is(err, ldapauth.ErrCredentials), errors.Is(err, ldapauth.ErrRevoked):
	default:
		err = ldapauth.ErrUnavailable
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]string{"error": err.Error(), "code": "ldap_authorization_failed"})
}

func (h *Handler) LDAPLogin(w http.ResponseWriter, r *http.Request) {
	if !ldapauth.Only() || h.LDAP == nil {
		writeError(w, http.StatusServiceUnavailable, "LDAP login unavailable")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid login request")
		return
	}
	u, err := h.LDAP.Login(r.Context(), req.Username, req.Password)
	req.Password = ""
	if err != nil {
		ldapError(w, err)
		return
	}
	token, err := h.LDAP.IssueToken(ldapauth.WithEpoch(r.Context(), u.Epoch), u.User)
	if err != nil {
		ldapError(w, err)
		return
	}
	auth.SetAuthCookies(w, token)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, LoginResponse{Token: token, User: h.userToResponse(u.User)})
}

func requestCredential(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	if c, e := r.Cookie(auth.AuthCookieName); e == nil {
		return c.Value
	}
	return ""
}

// RequireLDAPAccess runs after native signature/token authentication. Every
// LDAP credential must also be registered at issuance and match its epoch.
func (h *Handler) RequireLDAPAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ldapauth.Only() {
			next.ServeHTTP(w, r)
			return
		}
		if h.LDAP == nil {
			ldapError(w, ldapauth.ErrUnavailable)
			return
		}
		if r.Header.Get("X-Actor-Source") == "task_token" {
			id, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task_id")
			if !ok {
				return
			}
			task, err := h.Queries.GetAgentTask(r.Context(), id)
			if err != nil {
				ldapError(w, ldapauth.VerificationReadError(err))
				return
			}
			if (task.Status != "running" && task.Status != "dispatched" && task.Status != "waiting_local_directory") || requestUserID(r) != uuidToString(ldapauth.TaskOriginator(task)) {
				ldapError(w, ldapauth.ErrRevoked)
				return
			}
			if _, err = h.LDAP.AuthorizeTask(r.Context(), task); err != nil {
				ldapError(w, err)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		epoch, err := h.LDAP.AuthorizeCredential(r.Context(), requestUserID(r), requestCredential(r))
		if err != nil {
			if !errors.Is(err, ldapauth.ErrUnavailable) {
				auth.ClearAuthCookies(w)
			}
			ldapError(w, err)
			return
		}
		r = r.WithContext(ldapauth.WithEpoch(r.Context(), epoch))
		h.renewLDAPCookieSession(w, r)
		next.ServeHTTP(w, r)
	})
}

// LDAPBoundary closes alternate machine/API identity paths in the independent
// employee deployment. They cannot call Octo or create unbound users.
func (h *Handler) LDAPBoundary(next http.Handler) http.Handler {
	protectedAsset := middleware.Auth(h.Queries, h.PATCache, nil)(h.RequireLDAPAccess(next))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ldapauth.Only() {
			path := r.URL.Path
			// seeyon: allow token-authenticated autopilot ingress; the router enforces POST.
			blocked := strings.Contains(path, "/octo") || strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/plugin-surfaces/") || (strings.HasPrefix(path, "/api/webhooks/") && !webhookpolicy.IsAutopilotIngress(path)) || strings.Contains(path, "/integrations/") && strings.HasSuffix(path, "/callback")
			if blocked {
				writeError(w, http.StatusForbidden, "endpoint disabled in LDAP mode")
				return
			}
			// Shared download signatures contain no employee identity. Require an
			// active employee session as well, so old links cannot bypass revocation.
			if strings.HasPrefix(path, "/uploads/") || strings.HasPrefix(path, "/api/avatars/") || strings.HasPrefix(path, "/api/attachments/") && strings.HasSuffix(path, "/signed-download") {
				protectedAsset.ServeHTTP(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) RejectNonLDAPLogin(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusForbidden, "this deployment requires LDAP login")
}

// The control token cannot be used as a user credential. Its scope is one task
// dispatch, and only the status/stop-ack paths survive identity revocation.
type ldapControlClaims struct {
	TaskID      string `json:"task_id"`
	RuntimeID   string `json:"runtime_id"`
	WorkspaceID string `json:"workspace_id"`
	Dispatch    string `json:"dispatch"`
	Epoch       string `json:"epoch"`
	jwt.RegisteredClaims
}

func (h *Handler) ldapControlToken(task db.AgentTaskQueue, runtime db.AgentRuntime, b db.LdapUserBinding) (string, error) {
	claims := ldapControlClaims{TaskID: uuidToString(task.ID), RuntimeID: uuidToString(runtime.ID), WorkspaceID: uuidToString(runtime.WorkspaceID), Dispatch: task.DispatchedAt.Time.UTC().Format(time.RFC3339Nano), Epoch: uuidToString(b.Epoch), RegisteredClaims: jwt.RegisteredClaims{Issuer: "multica-ldap-control", ExpiresAt: jwt.NewNumericDate(time.Now().Add(7 * 24 * time.Hour))}}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(auth.JWTSecret())
	return "mlc_" + signed, err
}

type ldapControlKey struct{}

// LDAPDaemonAuth only exempts a verified, dispatch-bound control capability
// from human authentication. Ordinary daemon credentials remain identity gated.
func (h *Handler) LDAPDaemonAuth(native func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		normal := native(h.RequireLDAPAccess(next))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !ldapauth.Only() {
				native(next).ServeHTTP(w, r)
				return
			}
			raw := requestCredential(r)
			if !strings.HasPrefix(raw, "mlc_") {
				// Machine tokens have no employee subject. In this deployment they may
				// only use an already issued task control capability, never enroll or claim.
				if strings.HasPrefix(raw, "mdt_") || strings.HasPrefix(raw, "mcn_") {
					ldapError(w, ldapauth.ErrRevoked)
					return
				}
				normal.ServeHTTP(w, r)
				return
			}
			var c ldapControlClaims
			token, err := jwt.ParseWithClaims(strings.TrimPrefix(raw, "mlc_"), &c, func(*jwt.Token) (any, error) { return auth.JWTSecret(), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("multica-ldap-control"), jwt.WithExpirationRequired())
			if err != nil || !token.Valid {
				ldapError(w, ldapauth.ErrRevoked)
				return
			}

			// Chi has not populated leaf URL params when route middleware runs.
			// Parse only the canonical task segment, then let the leaf router
			// validate the method and the remaining route shape.
			id := ""
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) >= 5 && parts[0] == "api" && parts[1] == "daemon" && parts[2] == "tasks" {
				id = parts[3]
			} else if len(parts) >= 7 && parts[0] == "api" && parts[1] == "daemon" && parts[2] == "runtimes" && parts[3] == c.RuntimeID && parts[4] == "tasks" {
				id = parts[5]
			}

			suffix := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			allowed := map[string]bool{"status": true, "authorization": true, "start": true, "progress": true, "complete": true, "fail": true, "usage": true, "messages": true, "cancel-ack": true, "session": true, "wait-local-directory": true, "prepare-lease": true, "resolve": true, "plugin-hooks": true, "credential": true, "mr": true}
			// seeyon: additions use the same task-bound lease and revocation checks.
			operationAllowed := allowed[suffix] || executionlease.IsTaskSupplementRoute(r.Method, r.URL.Path)
			if len(parts) == 5 && parts[2] == "tasks" && r.Method == http.MethodPost {
				switch suffix {
				case "context-receipt", "rate-limits", "environments", "environment-configs":
					operationAllowed = true
				}
			}
			if id != c.TaskID || !operationAllowed || (len(parts) > 3 && parts[2] == "runtimes" && parts[3] != c.RuntimeID) {
				ldapError(w, ldapauth.ErrRevoked)
				return
			}
			taskID, ok := parseUUIDOrBadRequest(w, id, "task_id")
			if !ok {
				return
			}
			task, err := h.Queries.GetAgentTask(r.Context(), taskID)
			if err != nil {
				ldapError(w, ldapauth.VerificationReadError(err))
				return
			}
			if uuidToString(task.RuntimeID) != c.RuntimeID || task.DispatchedAt.Time.UTC().Format(time.RFC3339Nano) != c.Dispatch {
				ldapError(w, ldapauth.ErrRevoked)
				return
			}
			rt, err := h.Queries.GetAgentRuntime(r.Context(), task.RuntimeID)
			if err != nil {
				ldapError(w, ldapauth.VerificationReadError(err))
				return
			}
			if uuidToString(rt.WorkspaceID) != c.WorkspaceID {
				ldapError(w, ldapauth.ErrRevoked)
				return
			}
			if suffix != "cancel-ack" && suffix != "status" {
				b, err := h.LDAP.AuthorizeTask(r.Context(), task)
				if err != nil {
					ldapError(w, err)
					return
				}
				if uuidToString(b.Epoch) != c.Epoch {
					ldapError(w, ldapauth.ErrRevoked)
					return
				}
			}
			ctx := context.WithValue(r.Context(), ldapControlKey{}, c)
			ctx = middleware.WithDaemonContext(ctx, c.WorkspaceID, rt.DaemonID.String)
			r.Header.Del("X-User-ID")
			r.Header.Del("X-Actor-Source")
			r.Header.Del("X-Agent-ID")
			r.Header.Del("X-Task-ID")
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ldapExecutionStoppedReason names the settlement label for a run the server
// stopped without a more specific persisted reason. Shared by the
// authorization refusal (which writes it directly) and the ack settlement.
const ldapExecutionStoppedReason = "ldap_execution_stopped"

func (h *Handler) LDAPTaskAuthorization(w http.ResponseWriter, r *http.Request) {
	if h.LDAP == nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if _, ok := r.Context().Value(ldapControlKey{}).(ldapControlClaims); !ok {
		ldapError(w, ldapauth.ErrRevoked)
		return
	}
	task, ok := h.requireDaemonTaskAccess(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	if task.Status != "dispatched" && task.Status != "running" && task.Status != "waiting_local_directory" {
		// A non-live status means the server already finalized this task
		// (user cancel, issue teardown, terminal flip). Persist the precise
		// reason NOW with the same CAS semantics as the claim-time refusal,
		// so the daemon's later cancel-ack settles onto the true story
		// instead of the generic "execution stopped" label. ErrNoRows from
		// the CAS is the expected race with that other writer — the row is
		// already telling its story.
		if task.Status == "cancelled" {
			_, _ = h.Queries.RecordLDAPTaskCancellation(r.Context(), db.RecordLDAPTaskCancellationParams{
				ID:            task.ID,
				Error:         pgtype.Text{String: "LDAP execution stopped by the server", Valid: true},
				FailureReason: pgtype.Text{String: ldapExecutionStoppedReason, Valid: true},
			})
		}
		ldapError(w, ldapauth.ErrRevoked)
		return
	}
	// A valid task keeps its shared runtime alive even when the employee
	// who enrolled the daemon has been revoked. This is liveness only.
	count, err := h.Queries.TouchAgentRuntimeLastSeen(r.Context(), task.RuntimeID)
	if err == nil && count == 0 {
		_, err = h.Queries.MarkAgentRuntimeOnline(r.Context(), task.RuntimeID)
	}
	if err != nil {
		ldapError(w, err)
		return
	}
	c := r.Context().Value(ldapControlKey{}).(ldapControlClaims)
	var epoch pgtype.UUID
	if err := epoch.Scan(c.Epoch); err != nil {
		ldapError(w, ldapauth.ErrRevoked)
		return
	}
	// seeyon: persist per-dispatch liveness before promising a renewed lease.
	if err := executionlease.Renew(r.Context(), h.Queries, task, epoch); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ldapauth.ErrRevoked
		}
		ldapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": c.TaskID, "epoch": c.Epoch, "ttl_ms": ldapauth.ExecutionTTL.Milliseconds()})
}

func (h *Handler) ldapClaimAllowed(w http.ResponseWriter, r *http.Request) bool {
	if !ldapauth.Only() {
		return true
	}
	if h.LDAP == nil {
		ldapError(w, ldapauth.ErrUnavailable)
		return false
	}
	if !requestHasCapability(r, ldapExecutionCapability) {
		writeError(w, http.StatusUpgradeRequired, "daemon requires ldap-execution-lease-v1")
		return false
	}
	// WS RPC bypasses HTTP middleware. It must recheck its employee identity.
	if requestUserID(r) == "" {
		ldapError(w, ldapauth.ErrRevoked)
		return false
	}
	if uid := requestUserID(r); uid != "" {
		id, ok := parseUUIDOrBadRequest(w, uid, "user_id")
		if !ok {
			return false
		}
		if _, err := h.LDAP.Check(r.Context(), id); err != nil {
			ldapError(w, err)
			return false
		}
	}
	return true
}

func requestHasCapability(r *http.Request, name string) bool {
	for _, v := range requestClientCapabilities(r) {
		if v == name {
			return true
		}
	}
	return false
}
