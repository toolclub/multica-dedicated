package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
)

// TestSvcStatsRoutes_MountedOutsideSessionAuth pins the wiring of the
// service-token statistics routes (task T-03): GET /api/svc/usage and
// /api/svc/stats exist on the router, sit OUTSIDE the session middleware (the
// shared service token is the credential — there is no user to authenticate),
// and refuse callers without it. The router is built with a nil pool exactly
// like cors_headers_test.go: a request that wrongly entered the auth path
// would still answer 401 here, while a request that passed the svc gate on a
// nil DB would panic — so the 200 case is covered by the handler-package
// tests against a real database instead.
func TestSvcStatsRoutes_MountedOutsideSessionAuth(t *testing.T) {
	t.Setenv("MULTICA_STATS_TOKEN", "router-test-token")
	router := NewRouter(nil, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil)

	t.Run("routes exist and reject missing token", func(t *testing.T) {
		for _, path := range []string{"/api/svc/usage", "/api/svc/stats"} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("GET %s without token: status = %d, want 401 (404 would mean the route is not mounted)", path, rec.Code)
			}
		}
	})

	t.Run("wrong token is rejected before any database access", func(t *testing.T) {
		for _, path := range []string{"/api/svc/usage", "/api/svc/stats"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer wrong-token")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("GET %s with wrong token: status = %d, want 401", path, rec.Code)
			}
		}
	})

	t.Run("svc token does not unlock the admin console", func(t *testing.T) {
		// The admin group sits behind middleware.Auth: a bearer-only request
		// has neither cookie nor PAT, so it must be rejected there and must
		// never fall through to the super-admin handlers.
		for _, path := range []string{"/api/admin/usage", "/api/admin/stats"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer router-test-token")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("GET %s with only the svc token: status = %d, want 401 (the svc token must not act as a user credential)", path, rec.Code)
			}
		}
	})
}

// TestSvcStatsRoutes_NoTokenConfigured fails closed at the router level too:
// with MULTICA_STATS_TOKEN unset the mounted routes answer 503 for every
// caller, so an unconfigured instance never serves aggregates.
func TestSvcStatsRoutes_NoTokenConfigured(t *testing.T) {
	t.Setenv("MULTICA_STATS_TOKEN", "")
	router := NewRouter(nil, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil)

	for _, path := range []string{"/api/svc/usage", "/api/svc/stats"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer anything")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s with no configured token: status = %d, want 503", path, rec.Code)
		}
	}
}
