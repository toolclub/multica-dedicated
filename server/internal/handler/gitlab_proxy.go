// GitLab MR proxy: the agent's `multica mr` commands call this endpoint and
// the server performs the GitLab API action with the INVOKER's credential
// from the task's runtime credential overlay. The token never enters the
// agent process; every action is whitelisted and naturally audited server
// side. by AI.Coding
package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// GitLabProxyRequest is the body of POST /api/daemon/tasks/{taskId}/gitlab/mr.
// Action selects the whitelisted GitLab operation; the rest of the fields
// parameterize it. Project uses GitLab's "ID | path | path_with_namespace"
// convention.
type GitLabProxyRequest struct {
	Action       string `json:"action"` // create | comment | view
	Project      string `json:"project"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
	MRIID        int    `json:"mr_iid,omitempty"`
	Body         string `json:"body,omitempty"` // comment body
}

// GitLabProxyResponse mirrors the fields the CLI needs; it is deliberately
// narrow — no raw GitLab payloads pass through unfiltered.
type GitLabProxyResponse struct {
	Action    string `json:"action"`
	MRIID     int    `json:"mr_iid,omitempty"`
	URL       string `json:"url,omitempty"`
	State     string `json:"state,omitempty"`
	Commented bool   `json:"commented,omitempty"`
}

// gitlabAPIBaseFromEnv builds the https base URL from the deployment setting
// MULTICA_GITLAB_HOST, accepting either a bare host[:port] or a full URL. The
// host is operator-configured, but it is still checked as a real DNS name —
// IP literals, IPv6, and localhost variants are rejected — and the dial gate
// below independently refuses private-range targets unless explicitly
// allowed, so a misconfiguration cannot turn the proxy into an SSRF probe.
// by AI.Coding
func gitlabAPIBaseFromEnv() (string, bool) {
	host := strings.TrimSpace(os.Getenv("MULTICA_GITLAB_HOST"))
	if host == "" {
		return "", false
	}
	// Accept a full URL and keep only the host authority.
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.TrimSuffix(host, "/")
	if host == "" {
		return "", false
	}
	// Strip an optional port before the literal checks; the port itself is
	// carried through unchanged.
	hostname := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostname = h
	} else if strings.HasPrefix(host, "[") {
		// Bracketed IPv6 without port.
		hostname = strings.Trim(host, "[]")
	}
	if hostname == "" {
		return "", false
	}
	if ip := net.ParseIP(hostname); ip != nil {
		return "", false // IP literal (v4/v6): refused
	}
	lower := strings.ToLower(strings.TrimSuffix(hostname, "."))
	if lower == "" {
		return "", false
	}
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") ||
		lower == "metadata.google.internal" || strings.HasSuffix(lower, ".internal") {
		return "", false
	}
	// Single-label names (compose service names like "postgres", "redis")
	// resolve inside the deployment network; a real GitLab host has a domain.
	if !strings.Contains(lower, ".") {
		return "", false
	}
	return "https://" + host, true
}

// gitlabAllowPrivateHosts: when the deployment targets an on-premise
// GitLab on a private network (the LDAP instance does), admins set
// MULTICA_GITLAB_ALLOW_PRIVATE_HOSTS=1 to permit private-range targets.
// Default 0 keeps the SSRF boundary closed to public hosts only.
var gitlabAllowPrivateHosts = strings.TrimSpace(os.Getenv("MULTICA_GITLAB_ALLOW_PRIVATE_HOSTS")) == "1" ||
	strings.TrimSpace(os.Getenv("MULTICA_GITLAB_ALLOW_PRIVATE_HOSTS")) == "true"

// gitlabDialContext enforces the resolved-address boundary the hostname
// checks cannot: a public DNS name can still resolve to a private/loopback/
// link-local address (DNS rebinding or split-horizon DNS inside the
// deployment network). The connect happens only after the address passed
// this gate, and IPv4-mapped IPv6 forms are normalized.
func gitlabDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("gitlab proxy: bad address %q", addr)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("gitlab proxy: resolve %s: %w", host, err)
	}
	for _, ip := range ips {
		if !gitlabAllowedTargetIP(ip.IP) {
			return nil, fmt.Errorf("gitlab proxy: %s resolves to a forbidden address %s", host, ip.IP)
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("gitlab proxy: %s has no addresses", host)
	}
	// Dial by the FIRST allowed address, not the hostname: the resolver ran
	// here and the check must bind to the same answer the connect uses.
	dialAddr := net.JoinHostPort(ips[0].IP.String(), port)
	var d net.Dialer
	return d.DialContext(ctx, network, dialAddr)
}

// gitlabAllowedTargetIP reports whether the proxy may connect to the IP.
func gitlabAllowedTargetIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10"} {
			if _, network, err := net.ParseCIDR(cidr); err == nil && network.Contains(ip4) {
				return gitlabAllowPrivateHosts
			}
		}
		return true
	}
	// IPv6: unique-local (fc00::/7) counts as private.
	if ip.IsPrivate() {
		return gitlabAllowPrivateHosts
	}
	return true
}

// gitlabProxyClient is the singleton the MR proxy uses for upstream GitLab
// calls (review ⚠ fix: per-call clients leaked idle connections). The
// custom dialer is the SSRF boundary at the resolved-address layer; it is
// stateless and safe for concurrent use.
var gitlabProxyClient = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{
		DialContext: gitlabDialContext,
		// The dial gate IS the egress policy; a proxy from HTTP(S)_PROXY
		// env would bypass the resolved-address checks entirely.
		Proxy: nil,
	},
}

// ProxyGitLabMR — POST /api/daemon/tasks/{taskId}/gitlab/mr
func (h *Handler) ProxyGitLabMR(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	task, ok := h.requireDaemonTaskAccess(w, r, taskID)
	if !ok {
		return
	}
	if h.Variables == nil {
		writeError(w, http.StatusServiceUnavailable, "personal variables not configured")
		return
	}
	// The overlay exists only between enqueue and terminal state; a claim
	// implies dispatch, and the DB trigger clears it on completion.
	creds, err := h.Variables.OpenOverlay(task.RuntimeCredentialOverlay)
	if err != nil || len(creds) == 0 {
		writeError(w, http.StatusConflict, "task has no active variable overlay")
		return
	}
	// The token is the reserved GITLAB_TOKEN variable; the host is a
	// deployment setting, so neither the agent author nor the member picks a
	// host (spec C-13).
	token := creds[variables.GitLabTokenName]
	if token == "" {
		writeError(w, http.StatusConflict, "task overlay has no "+variables.GitLabTokenName)
		return
	}
	base, ok := gitlabAPIBaseFromEnv()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "gitlab host is not configured")
		return
	}

	var req GitLabProxyRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	client := gitlabProxyClient
	switch req.Action {
	case "create":
		h.gitlabCreateMR(w, r, task.ID, client, base, token, req)
	case "comment":
		h.gitlabCommentMR(w, r, task.ID, client, base, token, req)
	case "view":
		h.gitlabViewMR(w, r, task.ID, client, base, token, req)
	default:
		writeError(w, http.StatusBadRequest, "unsupported action; want create|comment|view")
	}
}

// recordGitlabMrAudit appends one row per proxied action, success or failure
// (by AI.Coding): the spec's per-action audit requirement. Best-effort — an
// audit write failure must not sink the proxied response.
func (h *Handler) recordGitlabMrAudit(r *http.Request, taskID pgtype.UUID, action, project string, mrIID int, statusCode int, ok bool) {
	if h == nil || h.Queries == nil {
		return // unit tests without a DB; production always wires Queries
	}
	var iid pgtype.Int4
	if mrIID > 0 {
		iid = pgtype.Int4{Int32: int32(mrIID), Valid: true}
	}
	if err := h.Queries.RecordGitlabMrAudit(r.Context(), db.RecordGitlabMrAuditParams{
		TaskID: taskID, Action: action, Project: project, MrIid: iid,
		StatusCode: int32(statusCode), Ok: ok,
	}); err != nil {
		slog.Warn("gitlab mr audit: record failed", "action", action, "project", project, "error", err)
	}
}

// gitlabCall performs one GitLab API v4 call with the invoker's token.
func gitlabCall(client *http.Client, method, url, token string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	httpReq, err := http.NewRequest(method, url, body)
	if err != nil {
		return 0, nil, err
	}
	httpReq.Header.Set("PRIVATE-TOKEN", token)
	if payload != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		slog.Warn("gitlab proxy: call failed", "url", url, "error", err)
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, data, err
}

func (h *Handler) gitlabCreateMR(w http.ResponseWriter, r *http.Request, taskID pgtype.UUID, client *http.Client, base, token string, req GitLabProxyRequest) {
	if req.Project == "" || req.SourceBranch == "" || req.TargetBranch == "" || req.Title == "" {
		writeError(w, http.StatusBadRequest, "project, source_branch, target_branch and title are required")
		return
	}
	status, data, err := gitlabCall(client, http.MethodPost,
		fmt.Sprintf("%s/api/v4/projects/%s/merge_requests", base, url.PathEscape(req.Project)), token,
		map[string]string{
			"source_branch": req.SourceBranch,
			"target_branch": req.TargetBranch,
			"title":         req.Title,
			"description":   req.Description,
		})
	if err != nil {
		h.recordGitlabMrAudit(r, taskID, "create", req.Project, 0, http.StatusBadGateway, false)
		writeError(w, http.StatusBadGateway, "gitlab unreachable")
		return
	}
	if status >= 300 {
		h.recordGitlabMrAudit(r, taskID, "create", req.Project, 0, status, false)
		writeGitLabUpstreamError(w, status, data)
		return
	}
	var mr struct {
		IID    int    `json:"iid"`
		WebURL string `json:"web_url"`
	}
	if err := json.Unmarshal(data, &mr); err != nil {
		h.recordGitlabMrAudit(r, taskID, "create", req.Project, 0, status, false)
		writeError(w, http.StatusBadGateway, "gitlab returned an unreadable merge request")
		return
	}
	h.recordGitlabMrAudit(r, taskID, "create", req.Project, mr.IID, status, true)
	writeJSON(w, http.StatusCreated, GitLabProxyResponse{Action: "create", MRIID: mr.IID, URL: mr.WebURL})
}

func (h *Handler) gitlabCommentMR(w http.ResponseWriter, r *http.Request, taskID pgtype.UUID, client *http.Client, base, token string, req GitLabProxyRequest) {
	if req.Project == "" || req.MRIID == 0 || req.Body == "" {
		writeError(w, http.StatusBadRequest, "project, mr_iid and body are required")
		return
	}
	status, data, err := gitlabCall(client, http.MethodPost,
		fmt.Sprintf("%s/api/v4/projects/%s/merge_requests/%d/notes", base, url.PathEscape(req.Project), req.MRIID), token,
		map[string]string{"body": req.Body})
	if err != nil {
		h.recordGitlabMrAudit(r, taskID, "comment", req.Project, req.MRIID, http.StatusBadGateway, false)
		writeError(w, http.StatusBadGateway, "gitlab unreachable")
		return
	}
	if status >= 300 {
		h.recordGitlabMrAudit(r, taskID, "comment", req.Project, req.MRIID, status, false)
		writeGitLabUpstreamError(w, status, data)
		return
	}
	h.recordGitlabMrAudit(r, taskID, "comment", req.Project, req.MRIID, status, true)
	writeJSON(w, http.StatusCreated, GitLabProxyResponse{Action: "comment", MRIID: req.MRIID, Commented: true})
}

func (h *Handler) gitlabViewMR(w http.ResponseWriter, r *http.Request, taskID pgtype.UUID, client *http.Client, base, token string, req GitLabProxyRequest) {
	if req.Project == "" || req.MRIID == 0 {
		writeError(w, http.StatusBadRequest, "project and mr_iid are required")
		return
	}
	status, data, err := gitlabCall(client, http.MethodGet,
		fmt.Sprintf("%s/api/v4/projects/%s/merge_requests/%d", base, url.PathEscape(req.Project), req.MRIID), token, nil)
	if err != nil {
		h.recordGitlabMrAudit(r, taskID, "view", req.Project, req.MRIID, http.StatusBadGateway, false)
		writeError(w, http.StatusBadGateway, "gitlab unreachable")
		return
	}
	if status >= 300 {
		h.recordGitlabMrAudit(r, taskID, "view", req.Project, req.MRIID, status, false)
		writeGitLabUpstreamError(w, status, data)
		return
	}
	var mr struct {
		IID    int    `json:"iid"`
		WebURL string `json:"web_url"`
		State  string `json:"state"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(data, &mr); err != nil {
		h.recordGitlabMrAudit(r, taskID, "view", req.Project, req.MRIID, status, false)
		writeError(w, http.StatusBadGateway, "gitlab returned an unreadable merge request")
		return
	}
	h.recordGitlabMrAudit(r, taskID, "view", req.Project, mr.IID, status, true)
	writeJSON(w, http.StatusOK, GitLabProxyResponse{Action: "view", MRIID: mr.IID, URL: mr.WebURL, State: mr.State})
}

// writeGitLabUpstreamError maps a GitLab failure to a client-facing error
// without leaking the token or the upstream body verbatim.
func writeGitLabUpstreamError(w http.ResponseWriter, status int, data []byte) {
	msg := "gitlab rejected the request"
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		msg = "invoker credential was rejected by gitlab (revoked or insufficient scope?)"
	case http.StatusNotFound:
		msg = "gitlab project or merge request not found"
	}
	writeError(w, http.StatusBadGateway, msg)
	_ = data
}
