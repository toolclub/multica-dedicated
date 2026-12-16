package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// SkillHub is the organisation's skill registry. It is treated as one more
// import source alongside GitHub / skills.sh / ClawHub, so a skill imported
// from it lands in the workspace as an ordinary skill whose config.origin
// records where it came from, which version was installed, and how to tell
// later whether the registry has moved on.
//
// The integration is off unless both the base URL and a read-only credential
// are configured. That keeps every other deployment (and the existing import
// sources) byte-for-byte unchanged.
const (
	skillHubBaseURLEnv = "MULTICA_SKILLHUB_BASE_URL"
	skillHubTokenEnv   = "MULTICA_SKILLHUB_TOKEN"

	// maxSkillHubDownloadSize mirrors maxImportArchiveUploadSize: the registry
	// ships a zip, and the parsed bundle is still held to the per-file / total /
	// file-count caps. This outer bound stops a hostile or broken registry from
	// streaming an unbounded body into memory before those caps can apply.
	maxSkillHubDownloadSize = 16 << 20

	maxSkillHubSearchSize = 50
	maxSkillHubUpdateIDs  = 50

	skillHubCheckConcurrency = 4
	skillHubResolveCacheTTL  = 60 * time.Second
)

// Sentinel errors let the HTTP layer translate a registry failure into the
// same vocabulary the rest of the import path uses (404 / 422 / 502 / 504).
var (
	errSkillHubUnauthorized   = errors.New("SkillHub rejected the configured credential")
	errSkillHubNotFound       = errors.New("skill not found on SkillHub")
	errSkillHubUnavailable    = errors.New("SkillHub is temporarily unavailable")
	errSkillHubPackageInvalid = errors.New("the SkillHub package is not a valid skill archive")
)

// skillHubResolved is SkillHub's answer to "which exact version would a client
// download right now". The fingerprint is the immutable per-version identity:
// comparing it is how an update is detected without downloading the package.
type skillHubResolved struct {
	SkillID     int64  `json:"skillId"`
	Namespace   string `json:"namespace"`
	Slug        string `json:"slug"`
	Version     string `json:"version"`
	VersionID   int64  `json:"versionId"`
	Fingerprint string `json:"fingerprint"`
	DownloadURL string `json:"downloadUrl"`
}

type skillHubSearchItem struct {
	Namespace     string `json:"namespace"`
	Slug          string `json:"slug"`
	DisplayName   string `json:"display_name"`
	Summary       string `json:"summary"`
	Visibility    string `json:"visibility"`
	Version       string `json:"version,omitempty"`
	DownloadCount int64  `json:"download_count"`
}

type skillHubClient struct {
	baseURL string
	token   string
	http    *http.Client
}

// normalizeSkillHubBaseURL accepts only an absolute http(s) base URL and drops
// a trailing slash so path joins stay predictable. Anything else is treated as
// "not configured" rather than producing a half-broken client.
func normalizeSkillHubBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	return strings.TrimRight(raw, "/")
}

func skillHubBaseURL() string {
	return normalizeSkillHubBaseURL(os.Getenv(skillHubBaseURLEnv))
}

// skillHubConfig is the effective registry configuration: the admin-configured
// values when present, otherwise the deployment's environment.
type skillHubConfig struct {
	BaseURL string
	Token   string
}

func envSkillHubConfig() skillHubConfig {
	return skillHubConfig{
		BaseURL: skillHubBaseURL(),
		Token:   strings.TrimSpace(os.Getenv(skillHubTokenEnv)),
	}
}

// resolveSkillHubConfig applies instance_config overrides on top of the env
// defaults. A token override is decrypted with the deployment keyring; an
// unreadable ciphertext degrades to "no token" rather than failing every
// SkillHub call.
func (h *Handler) resolveSkillHubConfig(ctx context.Context) skillHubConfig {
	cfg := envSkillHubConfig()
	if h == nil || h.DB == nil {
		return cfg
	}
	overrides := h.loadInstanceConfigOverrides(ctx)
	if overrides.SkillHubBaseURL != nil {
		cfg.BaseURL = normalizeSkillHubBaseURL(*overrides.SkillHubBaseURL)
	}
	if overrides.SkillHubTokenCipher != nil && h.Secrets != nil {
		if sealed, err := base64.StdEncoding.DecodeString(*overrides.SkillHubTokenCipher); err == nil {
			if plaintext, err := h.Secrets.Open(sealed); err == nil {
				cfg.Token = strings.TrimSpace(string(plaintext))
			}
		}
	}
	return cfg
}

// skillHubConfigured reports whether the source is usable. The base URL is the
// only requirement: without a credential the registry is read anonymously,
// which is exactly enough for PUBLIC skills. Supplying a credential adds
// PRIVATE/NAMESPACE_ONLY visibility and a higher rate limit, but its absence
// must not hide the registry from the UI.
func skillHubConfigured() bool {
	return skillHubBaseURL() != ""
}

// newSkillHubClient builds a client from the env defaults. Handler code uses
// newSkillHubClientFor with the request-scoped resolved config instead; the
// env-only wrapper keeps the pure fetch tests simple.
func newSkillHubClient(httpClient *http.Client) (skillHubClient, bool) {
	return newSkillHubClientFor(envSkillHubConfig(), httpClient)
}

func newSkillHubClientFor(cfg skillHubConfig, httpClient *http.Client) (skillHubClient, bool) {
	if cfg.BaseURL == "" {
		return skillHubClient{}, false
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return skillHubClient{baseURL: cfg.BaseURL, token: cfg.Token, http: httpClient}, true
}

// getJSON performs an authenticated GET and unwraps SkillHub's
// {code,msg,data} envelope. SkillHub reports "not found" as HTTP 400 rather
// than 404, so the body message is part of the classification.
// authorize adds the bearer credential when one is configured. Anonymous
// access stays a first-class mode: no header is sent, and the registry decides
// what PUBLIC means for the caller.
func (c skillHubClient) authorize(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
}

func (c skillHubClient) getJSON(ctx context.Context, requestPath string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+requestPath, nil)
	if err != nil {
		return err
	}
	c.authorize(req)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", errSkillHubUnavailable, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%w: %v", errSkillHubUnavailable, err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w: HTTP %d", errSkillHubUnauthorized, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return classifySkillHubFailure(resp.StatusCode, body)
	}

	var envelope struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("%w: unreadable response", errSkillHubUnavailable)
	}
	if envelope.Code != 0 {
		return classifySkillHubFailure(envelope.Code, body)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("%w: unexpected response shape", errSkillHubUnavailable)
	}
	return nil
}

func classifySkillHubFailure(status int, body []byte) error {
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	_ = json.Unmarshal(body, &envelope)
	message := strings.TrimSpace(envelope.Msg)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("%w: %s", errSkillHubUnauthorized, message)
	case status == http.StatusNotFound:
		return fmt.Errorf("%w: %s", errSkillHubNotFound, message)
	case status == http.StatusBadRequest && strings.Contains(strings.ToLower(message), "not found"):
		// SkillHub answers a missing skill or version with 400 + "Skill not found".
		return fmt.Errorf("%w: %s", errSkillHubNotFound, message)
	case status >= 300 && status < 500:
		return fmt.Errorf("%w: HTTP %d %s", errSkillHubUnavailable, status, message)
	default:
		return fmt.Errorf("%w: HTTP %d %s", errSkillHubUnavailable, status, message)
	}
}

// resolve asks the registry which version a client would install. An empty
// version means "the current published version"; SkillHub rejects the literal
// string "latest" here, so callers must not send it.
func (c skillHubClient) resolve(ctx context.Context, namespace, slug, version string) (skillHubResolved, error) {
	requestPath := "/api/v1/skills/" + url.PathEscape(namespace) + "/" + url.PathEscape(slug) + "/resolve"
	if strings.TrimSpace(version) != "" {
		requestPath += "?version=" + url.QueryEscape(strings.TrimSpace(version))
	}
	var resolved skillHubResolved
	if err := c.getJSON(ctx, requestPath, &resolved); err != nil {
		return skillHubResolved{}, err
	}
	if resolved.Version == "" {
		return skillHubResolved{}, fmt.Errorf("%w: the registry returned no published version", errSkillHubNotFound)
	}
	return resolved, nil
}

// absoluteDownloadURL pins the package URL to the configured registry. The
// native API returns a relative path; an absolute URL is accepted only when it
// still points at the same host, so a tampered origin or a malicious resolve
// response cannot turn the server into an SSRF proxy. Redirects (S3/MinIO
// presigning) are followed by the HTTP client, not by this check.
func (c skillHubClient) absoluteDownloadURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: the registry returned no download url", errSkillHubNotFound)
	}
	if strings.HasPrefix(raw, "/") {
		return c.baseURL + raw, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("%w: unsupported download url", errSkillHubUnavailable)
	}
	base, _ := url.Parse(c.baseURL)
	if base == nil || !strings.EqualFold(parsed.Host, base.Host) {
		return "", fmt.Errorf("%w: download url host %q does not match the configured registry", errSkillHubUnavailable, parsed.Host)
	}
	return parsed.String(), nil
}

func (c skillHubClient) download(ctx context.Context, rawURL string) ([]byte, error) {
	target, err := c.absoluteDownloadURL(rawURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	req.Header.Set("Accept", "application/zip")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSkillHubUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, classifySkillHubFailure(resp.StatusCode, body)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSkillHubDownloadSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSkillHubUnavailable, err)
	}
	if len(body) > maxSkillHubDownloadSize {
		return nil, fmt.Errorf("%w: package exceeds %d bytes", errImportCapExceeded, maxSkillHubDownloadSize)
	}
	return body, nil
}

func (c skillHubClient) search(ctx context.Context, query, namespace string, page, size int) ([]skillHubSearchItem, int, error) {
	params := url.Values{}
	params.Set("page", strconv.Itoa(page))
	params.Set("size", strconv.Itoa(size))
	if q := strings.TrimSpace(query); q != "" {
		params.Set("q", q)
	}
	if ns := strings.TrimSpace(namespace); ns != "" {
		params.Set("namespace", ns)
	}
	var payload struct {
		Items []struct {
			Namespace        string `json:"namespace"`
			Slug             string `json:"slug"`
			DisplayName      string `json:"displayName"`
			Summary          string `json:"summary"`
			Visibility       string `json:"visibility"`
			DownloadCount    int64  `json:"downloadCount"`
			PublishedVersion *struct {
				Version string `json:"version"`
			} `json:"publishedVersion"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := c.getJSON(ctx, "/api/web/skills?"+params.Encode(), &payload); err != nil {
		return nil, 0, err
	}
	items := make([]skillHubSearchItem, 0, len(payload.Items))
	for _, item := range payload.Items {
		version := ""
		if item.PublishedVersion != nil {
			version = item.PublishedVersion.Version
		}
		items = append(items, skillHubSearchItem{
			Namespace:     item.Namespace,
			Slug:          item.Slug,
			DisplayName:   item.DisplayName,
			Summary:       item.Summary,
			Visibility:    item.Visibility,
			Version:       version,
			DownloadCount: item.DownloadCount,
		})
	}
	return items, payload.Total, nil
}

// parseSkillHubRef turns a SkillHub URL or an @namespace/slug[@version]
// coordinate into its parts. It deliberately accepts no bare namespace/slug
// pair: that shape already means a ClawHub slug to older clients.
func parseSkillHubRef(raw string) (namespace, slug, version string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", false
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		parsed, err := url.Parse(raw)
		if err != nil {
			return "", "", "", false
		}
		// The public page for a skill is /space/{namespace}/{slug}.
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) >= 3 && parts[0] == "space" && parts[1] != "" && parts[2] != "" {
			return parts[1], parts[2], strings.TrimSpace(parsed.Query().Get("version")), true
		}
		return "", "", "", false
	}
	if strings.HasPrefix(raw, "@") {
		body := strings.TrimPrefix(raw, "@")
		if idx := strings.LastIndex(body, "@"); idx > 0 {
			version = strings.TrimSpace(body[idx+1:])
			body = body[:idx]
		}
		parts := strings.SplitN(body, "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return "", "", "", false
		}
		return parts[0], parts[1], version, true
	}
	return "", "", "", false
}

// fetchFromSkillHub resolves, downloads, and parses one registry package. The
// archive parser is the same one the upload path uses, so zip-slip guards,
// per-file caps, and frontmatter parsing stay in one place.
func fetchFromSkillHub(ctx context.Context, httpClient *http.Client, raw, versionOverride string) (*importedSkill, error) {
	return fetchFromSkillHubWithConfig(ctx, envSkillHubConfig(), httpClient, raw, versionOverride)
}

// fetchFromSkillHubWithConfig is the handler path: the registry configuration
// is resolved per request so an admin-console change applies immediately.
func fetchFromSkillHubWithConfig(ctx context.Context, cfg skillHubConfig, httpClient *http.Client, raw, versionOverride string) (*importedSkill, error) {
	client, ok := newSkillHubClientFor(cfg, httpClient)
	if !ok {
		return nil, fmt.Errorf("%w: SkillHub is not configured on this instance", errSkillHubUnavailable)
	}
	namespace, slug, version, ok := parseSkillHubRef(raw)
	if !ok {
		return nil, fmt.Errorf("could not parse a SkillHub skill reference from %q", raw)
	}
	if strings.TrimSpace(versionOverride) != "" {
		version = strings.TrimSpace(versionOverride)
	}
	return fetchFromSkillHubWithClient(ctx, client, namespace, slug, version)
}

// fetchFromSkillHubWithClient is the shared tail of import and refresh: it
// resolves one version and downloads it from the already-validated registry.
func fetchFromSkillHubWithClient(ctx context.Context, client skillHubClient, namespace, slug, version string) (*importedSkill, error) {
	resolved, err := client.resolve(ctx, namespace, slug, version)
	if err != nil {
		return nil, err
	}
	body, err := client.download(ctx, resolved.DownloadURL)
	if err != nil {
		return nil, err
	}
	imported, err := parseSkillArchive(body, slug+"-"+resolved.Version+".zip")
	if err != nil {
		// A cap violation is a property of the package, not a registry outage;
		// keep the sentinel so the HTTP layer answers 413 instead of a
		// misleading "temporarily unavailable". Any other parse failure is a
		// bad package (422), again not an outage.
		if isCapError(err) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", errSkillHubPackageInvalid, err)
	}
	imported.origin = map[string]any{
		"type":        "skillhub",
		"registry":    client.baseURL,
		"namespace":   resolved.Namespace,
		"slug":        resolved.Slug,
		"version":     resolved.Version,
		"version_id":  strconv.FormatInt(resolved.VersionID, 10),
		"fingerprint": resolved.Fingerprint,
		"source_url":  client.baseURL + "/space/" + url.PathEscape(resolved.Namespace) + "/" + url.PathEscape(resolved.Slug),
	}
	return imported, nil
}

// skillHubOriginVersion reads the installed version out of config.origin for
// display and export filenames. Absent/malformed config yields "".
func skillHubOriginVersion(config []byte) string {
	var decoded struct {
		Origin struct {
			Type    string `json:"type"`
			Version string `json:"version"`
		} `json:"origin"`
	}
	if len(config) == 0 || json.Unmarshal(config, &decoded) != nil {
		return ""
	}
	if decoded.Origin.Type != "skillhub" {
		return ""
	}
	return strings.TrimSpace(decoded.Origin.Version)
}

// --- update checking ---

type skillHubResolveCacheEntry struct {
	resolved  skillHubResolved
	fetchedAt time.Time
}

var (
	skillHubResolveCacheMu sync.Mutex
	skillHubResolveCache   = map[string]skillHubResolveCacheEntry{}
)

func resetSkillHubResolveCache() {
	skillHubResolveCacheMu.Lock()
	skillHubResolveCache = map[string]skillHubResolveCacheEntry{}
	skillHubResolveCacheMu.Unlock()
}

// cachedSkillHubResolve keeps a list of skills from hammering the registry. The
// cache is per-process (this deployment runs a single backend); a miss on
// another process simply costs one extra upstream call.
func cachedSkillHubResolve(ctx context.Context, client skillHubClient, namespace, slug string) (skillHubResolved, error) {
	key := client.baseURL + "|" + namespace + "|" + slug
	now := time.Now()

	skillHubResolveCacheMu.Lock()
	entry, hit := skillHubResolveCache[key]
	skillHubResolveCacheMu.Unlock()
	if hit && now.Sub(entry.fetchedAt) < skillHubResolveCacheTTL {
		return entry.resolved, nil
	}

	resolved, err := client.resolve(ctx, namespace, slug, "")
	if err != nil {
		return skillHubResolved{}, err
	}
	skillHubResolveCacheMu.Lock()
	skillHubResolveCache[key] = skillHubResolveCacheEntry{resolved: resolved, fetchedAt: now}
	skillHubResolveCacheMu.Unlock()
	return resolved, nil
}

// skillHubUpdateAvailable compares the installed version with the registry's
// current one. The fingerprint is authoritative when both sides have it; the
// version id and string are fallbacks for origins recorded before fingerprints
// were stored.
func skillHubUpdateAvailable(originVersion, originVersionID, originFingerprint string, latest skillHubResolved) bool {
	if originFingerprint != "" && latest.Fingerprint != "" {
		return originFingerprint != latest.Fingerprint
	}
	if originVersionID != "" && latest.VersionID != 0 {
		return originVersionID != strconv.FormatInt(latest.VersionID, 10)
	}
	if originVersion != "" && latest.Version != "" {
		return originVersion != latest.Version
	}
	return false
}

type skillUpdateCheckRequest struct {
	IDs []string `json:"ids"`
}

type skillUpdateCheckResult struct {
	SkillID         string `json:"skill_id"`
	Status          string `json:"status"`
	CurrentVersion  string `json:"current_version,omitempty"`
	LatestVersion   string `json:"latest_version,omitempty"`
	Fingerprint     string `json:"fingerprint,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	CheckedAt       string `json:"checked_at,omitempty"`
	Error           string `json:"error,omitempty"`
}

// CheckSkillUpdates reports, per skill, whether the registry has a newer
// version. Only skillhub-origin skills are contacted; anything else answers
// "unsupported" so a batch never fails because one row is a hand-written skill.
func (h *Handler) CheckSkillUpdates(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id is required")
		return
	}
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	client, ok := newSkillHubClientFor(h.resolveSkillHubConfig(r.Context()), nil)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "SkillHub is not configured on this instance")
		return
	}

	var req skillUpdateCheckRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ids := make([]string, 0, len(req.IDs))
	seen := map[string]bool{}
	for _, id := range req.IDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 || len(ids) > maxSkillHubUpdateIDs {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("ids must contain between 1 and %d skill ids", maxSkillHubUpdateIDs))
		return
	}

	results := make([]skillUpdateCheckResult, len(ids))
	sem := make(chan struct{}, skillHubCheckConcurrency)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = h.checkOneSkillUpdate(r.Context(), client, workspaceID, id)
		}(i, id)
	}
	wg.Wait()

	writeJSON(w, http.StatusOK, map[string]any{"items": results})
}

func (h *Handler) checkOneSkillUpdate(ctx context.Context, client skillHubClient, workspaceID, id string) skillUpdateCheckResult {
	result := skillUpdateCheckResult{SkillID: id, Status: "error"}
	skillUUID, err := util.ParseUUID(id)
	if err != nil {
		result.Error = "invalid_skill_id"
		return result
	}
	skill, err := h.Queries.GetSkillInWorkspace(ctx, db.GetSkillInWorkspaceParams{
		ID:          skillUUID,
		WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil {
		result.Error = "not_found"
		return result
	}
	origin, ok := parseSkillOrigin(skill.Config)
	if !ok || origin.Type != "skillhub" {
		result.Status = "unsupported"
		return result
	}
	result.CurrentVersion = origin.Version
	resolved, err := cachedSkillHubResolve(ctx, client, origin.Namespace, origin.Slug)
	if err != nil {
		switch {
		case errors.Is(err, errSkillHubUnauthorized):
			result.Error = "unauthorized"
		case errors.Is(err, errSkillHubNotFound):
			result.Error = "not_found"
		default:
			result.Error = "unavailable"
		}
		return result
	}
	result.Status = "ok"
	result.LatestVersion = resolved.Version
	result.Fingerprint = resolved.Fingerprint
	result.UpdateAvailable = skillHubUpdateAvailable(origin.Version, origin.VersionID, origin.Fingerprint, resolved)
	result.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	return result
}

type adminSkillHubTestRequest struct {
	BaseURL string `json:"base_url"`
	Token   string `json:"token"`
}

// TestAdminSkillHub probes the registry with the saved (or draft) settings and
// reports what the server actually resolved, so an operator can verify a
// rotation without waiting for a real import.
func (h *Handler) TestAdminSkillHub(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}
	var req adminSkillHubTestRequest
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req)
	}
	cfg := h.resolveSkillHubConfig(r.Context())
	if base := strings.TrimSpace(req.BaseURL); base != "" {
		normalized := normalizeSkillHubBaseURL(base)
		if normalized == "" {
			writeError(w, http.StatusBadRequest, "skillhub_base_url must be an absolute http(s) URL")
			return
		}
		cfg.BaseURL = normalized
	}
	if token := strings.TrimSpace(req.Token); token != "" {
		cfg.Token = token
	}
	if cfg.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "SkillHub is not configured on this instance")
		return
	}
	client, ok := newSkillHubClientFor(cfg, nil)
	if !ok {
		writeError(w, http.StatusBadRequest, "SkillHub is not configured on this instance")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	if cfg.Token == "" {
		var page struct {
			Total int `json:"total"`
		}
		if err := client.getJSON(ctx, "/api/web/skills?size=1", &page); err != nil {
			writeSkillHubTestFailure(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"anonymous": true,
			"total":     page.Total,
		})
		return
	}

	// The native endpoint returns the principal directly under `data`
	// (userId/displayName), unlike the ClawHub-compatible /whoami which wraps
	// it in `user`. Decode the native shape and fall back to the id so a
	// nameless bot account still reports something useful.
	var me struct {
		UserID      string `json:"userId"`
		DisplayName string `json:"displayName"`
	}
	if err := client.getJSON(ctx, "/api/v1/auth/me", &me); err != nil {
		writeSkillHubTestFailure(w, err)
		return
	}
	identity := strings.TrimSpace(me.DisplayName)
	if identity == "" {
		identity = strings.TrimSpace(me.UserID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"anonymous": false,
		"identity":  identity,
	})
}

func writeSkillHubTestFailure(w http.ResponseWriter, err error) {
	message := "registry unreachable"
	switch {
	case errors.Is(err, errSkillHubUnauthorized):
		message = "credential rejected"
	case errors.Is(err, errSkillHubNotFound):
		message = "registry path not found"
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": message})
}

// SearchSkillHub proxies the registry's own search so the web client never
// holds the credential and never needs direct network access to SkillHub.
func (h *Handler) SearchSkillHub(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id is required")
		return
	}
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	client, ok := newSkillHubClientFor(h.resolveSkillHubConfig(r.Context()), nil)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "SkillHub is not configured on this instance")
		return
	}

	page := queryInt(r, "page", 0)
	if page < 0 {
		page = 0
	}
	size := queryInt(r, "size", 20)
	if size < 1 {
		size = 20
	}
	if size > maxSkillHubSearchSize {
		size = maxSkillHubSearchSize
	}

	items, total, err := client.search(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("namespace"), page, size)
	if err != nil {
		status, message := importFetchErrorResponse(r.Context(), err)
		writeError(w, status, message)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
		"page":  page,
		"size":  size,
	})
}

func queryInt(r *http.Request, key string, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

// --- export ---

// buildSkillArchive mirrors the package layout SkillHub accepts: SKILL.md at
// the root plus the supporting files at their stored paths. Path validation is
// repeated here because paths are read back from the database, not from the
// request that wrote them.
func buildSkillArchive(name, version, content string, files []db.SkillFile) ([]byte, error) {
	buf := &bytes.Buffer{}
	writer := zip.NewWriter(buf)

	entry, err := writer.Create("SKILL.md")
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(entry, content); err != nil {
		return nil, err
	}

	contents := make(map[string]string, len(files))
	paths := make([]string, 0, len(files))
	for _, file := range files {
		if !validateFilePath(file.Path) || strings.EqualFold(path.Base(file.Path), "SKILL.md") {
			continue
		}
		if _, exists := contents[file.Path]; exists {
			continue
		}
		contents[file.Path] = file.Content
		paths = append(paths, file.Path)
	}
	sort.Strings(paths)
	for _, filePath := range paths {
		fileEntry, err := writer.Create(filePath)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(fileEntry, contents[filePath]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportSkillArchive serves the workspace copy of a skill as a .zip. This is
// the inverse of the import path and deliberately independent of SkillHub: any
// skill can be downloaded, whatever its origin.
func (h *Handler) ExportSkillArchive(w http.ResponseWriter, r *http.Request) {
	skill, ok := h.loadSkillForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	files, err := h.Queries.ListSkillFiles(r.Context(), skill.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list skill files")
		return
	}
	version := skillHubOriginVersion(skill.Config)
	body, err := buildSkillArchive(skill.Name, version, skill.Content, files)
	if err != nil {
		slog.Error("skill export: failed to build archive", "skill_id", uuidToString(skill.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to build skill archive")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, archiveFilename(skill.Name, version)))
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// archiveFilename keeps the download name safe for a Content-Disposition header
// while staying recognisable: <name>-<version>.zip.
func archiveFilename(name, version string) string {
	base := strings.TrimSpace(name)
	base = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', '"', '\r', '\n', '\x00':
			return '-'
		}
		return r
	}, base)
	base = strings.Trim(base, ". -")
	if base == "" {
		base = "skill"
	}
	if version = strings.TrimSpace(version); version != "" {
		return base + "-" + version + ".zip"
	}
	return base + ".zip"
}
