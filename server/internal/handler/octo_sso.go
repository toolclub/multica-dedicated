package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

const octoSSOMaxRedirectBytes = 2048

var (
	errOctoSSONotConfigured = errors.New("octo sso is not configured")
	errOctoSSOBadRedirect   = errors.New("invalid redirect")
	errOctoSSOBadTicket     = errors.New("invalid ticket")
)

type octoSSOConsumeRequest struct {
	Ticket string `json:"ticket"`
}

type octoSSOConsumeResponse struct {
	UID              string                     `json:"uid"`
	Name             string                     `json:"name"`
	Role             string                     `json:"role"`
	ContextIncluded  bool                       `json:"context_included"`
	Spaces           []string                   `json:"spaces"`
	OwnedBotsBySpace map[string][]string        `json:"owned_bots_by_space"`
	SpaceInfo        []middleware.OctoSpaceInfo `json:"space_info"`
	PreferredSpaceID string                     `json:"preferred_space_id"`
	Redirect         string                     `json:"redirect"`
	IssuedAt         int64                      `json:"issued_at"`
	ExpiresAt        int64                      `json:"expires_at"`
}

// OctoSSO consumes an Octo one-time ticket, projects the Octo identity into
// Multica rows, and creates a normal Multica browser session.
func (h *Handler) OctoSSO(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	if !validOctoSSOTicket(ticket) {
		writeError(w, http.StatusBadRequest, errOctoSSOBadTicket.Error())
		return
	}

	payload, status, err := consumeOctoSSOTicket(r.Context(), ticket)
	if err != nil {
		slog.Warn("octo sso: consume ticket failed", "status", status, "error", err)
		writeError(w, status, err.Error())
		return
	}
	if !payload.ContextIncluded || strings.TrimSpace(payload.UID) == "" || len(payload.Spaces) == 0 {
		writeError(w, http.StatusUnauthorized, "invalid octo sso payload")
		return
	}

	spaceInfo := make(map[string]middleware.OctoSpaceInfo, len(payload.SpaceInfo))
	for _, item := range payload.SpaceInfo {
		spaceID := strings.TrimSpace(item.SpaceID)
		if spaceID != "" {
			spaceInfo[spaceID] = item
		}
	}
	projected, err := middleware.ProjectOctoIdentity(r.Context(), h.Queries, middleware.OctoIdentity{
		UID:              payload.UID,
		Name:             payload.Name,
		Spaces:           payload.Spaces,
		PreferredSpaceID: payload.PreferredSpaceID,
		SpaceInfo:        spaceInfo,
	})
	if err != nil {
		slog.Warn("octo sso: project identity failed", "uid", payload.UID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to prepare octo identity")
		return
	}

	tokenString, err := h.issueJWT(projected.User)
	if err != nil {
		slog.Warn("octo sso: issue jwt failed", "uid", payload.UID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	if err := auth.SetAuthCookies(w, tokenString); err != nil {
		slog.Warn("octo sso: failed to set auth cookies", "error", err)
	}
	if h.CFSigner != nil {
		for _, cookie := range h.CFSigner.SignedCookies(time.Now().Add(auth.AuthTokenTTL())) {
			http.SetCookie(w, cookie)
		}
	}

	setOctoSSOReadableCookie(w, "multica_logged_in", "1", 365*24*time.Hour)
	if projected.DefaultWorkspaceSlug != "" {
		setOctoSSOReadableCookie(w, "last_workspace_slug", projected.DefaultWorkspaceSlug, 365*24*time.Hour)
	}
	http.Redirect(w, r, octoSSORedirectTarget(payload.Redirect, projected.DefaultWorkspaceSlug), http.StatusFound)
}

func consumeOctoSSOTicket(ctx context.Context, ticket string) (octoSSOConsumeResponse, int, error) {
	endpoint := octoSSOConsumeURLFromEnv()
	secret := octoSSOSecretFromEnv()
	if endpoint == "" || secret == "" {
		return octoSSOConsumeResponse{}, http.StatusServiceUnavailable, errOctoSSONotConfigured
	}
	body, _ := json.Marshal(octoSSOConsumeRequest{Ticket: ticket})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return octoSSOConsumeResponse{}, http.StatusServiceUnavailable, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Octo-Multica-SSO-Secret", secret)

	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return octoSSOConsumeResponse{}, http.StatusServiceUnavailable, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusBadRequest {
			return octoSSOConsumeResponse{}, http.StatusUnauthorized, errors.New("invalid or expired ticket")
		}
		return octoSSOConsumeResponse{}, http.StatusServiceUnavailable, fmt.Errorf("octo sso consume returned %d", resp.StatusCode)
	}
	var out octoSSOConsumeResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return octoSSOConsumeResponse{}, http.StatusServiceUnavailable, err
	}
	return out, http.StatusOK, nil
}

func octoSSOConsumeURLFromEnv() string {
	if raw := strings.TrimSpace(os.Getenv("MULTICA_OCTO_SSO_CONSUME_URL")); raw != "" {
		return raw
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_OCTO_API_URL")), "/")
	if base == "" {
		return ""
	}
	return base + "/v1/integrations/multica/sso/consume"
}

func octoSSOSecretFromEnv() string {
	return strings.TrimSpace(firstNonBlank(
		os.Getenv("MULTICA_OCTO_SSO_SECRET"),
		os.Getenv("OCTO_MULTICA_SSO_SECRET"),
	))
}

func octoSSORedirectTarget(raw, defaultWorkspaceSlug string) string {
	redirect, err := sanitizeOctoSSORedirect(raw)
	if err != nil || redirect == "/" || redirect == "" {
		if defaultWorkspaceSlug != "" {
			return "/" + defaultWorkspaceSlug + "/issues"
		}
		return "/"
	}
	return redirect
}

func sanitizeOctoSSORedirect(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "/", nil
	}
	if len(raw) > octoSSOMaxRedirectBytes || !utf8.ValidString(raw) {
		return "", errOctoSSOBadRedirect
	}
	if strings.ContainsAny(raw, "\r\n\t") || strings.HasPrefix(raw, "//") {
		return "", errOctoSSOBadRedirect
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || !strings.HasPrefix(parsed.Path, "/") {
		return "", errOctoSSOBadRedirect
	}
	out := parsed.RequestURI()
	if out == "" {
		return "/", nil
	}
	return out, nil
}

func validOctoSSOTicket(ticket string) bool {
	if len(ticket) < 32 || len(ticket) > 128 {
		return false
	}
	for _, r := range ticket {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func setOctoSSOReadableCookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    url.QueryEscape(value),
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
		HttpOnly: false,
		SameSite: http.SameSiteLaxMode,
	})
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
