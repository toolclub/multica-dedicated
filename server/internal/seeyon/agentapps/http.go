package agentapps

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/callbackurl"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
)

func (s *Service) Router() chi.Router {
	r := chi.NewRouter()
	r.Get("/catalog", func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]any{"items": s.registry().List()})
	})
	r.Get("/catalog/{appID}/skills/{skillName}", func(w http.ResponseWriter, r *http.Request) {
		skills, err := s.GetSkills(r.Context(), chi.URLParam(r, "appID"))
		if err != nil {
			respondError(w, err)
			return
		}
		for _, skill := range skills {
			if skill.Name == chi.URLParam(r, "skillName") {
				respond(w, 200, map[string]string{"name": skill.Name, "description": skill.Description, "content": skill.Content})
				return
			}
		}
		respondError(w, problem(404, "skill_not_found"))
	})
	r.Get("/agents/{agentID}/apps", s.list)
	r.Get("/agents/{agentID}/apps/{appID}", s.detail)
	r.Post("/agents/{agentID}/apps/{appID}/connect", s.connect)
	r.Post("/agents/{agentID}/apps/{appID}/refresh", s.refresh)
	r.Put("/agents/{agentID}/apps/{appID}/enabled", s.update)
	r.Put("/agents/{agentID}/apps/{appID}/tools", s.update)
	r.Put("/agents/{agentID}/apps/{appID}/account", s.update)
	r.Delete("/agents/{agentID}/apps/{appID}", s.remove)
	r.Delete("/agents/{agentID}/apps/{appID}/accounts/{accountID}", s.remove)
	r.Get("/operations/{operationID}", s.operation)
	r.Post("/operations/{operationID}/callback", s.operation)
	return r
}
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}
func respondError(w http.ResponseWriter, err error) {
	status, code := errorStatus(err)
	respond(w, status, map[string]string{"error": code, "code": code})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		respondError(w, problem(400, "invalid_request"))
		return false
	}
	return true
}
func (s *Service) actor(w http.ResponseWriter, r *http.Request, write bool) (AgentContext, bool) {
	if id := chi.URLParam(r, "appID"); id != "" && !s.known(id) {
		respondError(w, problem(404, "app_not_found"))
		return AgentContext{}, false
	}
	a, err := s.Host.Agent(r.Context(), r, chi.URLParam(r, "agentID"), write)
	if err != nil {
		respondError(w, err)
		return a, false
	}
	if write {
		if err = s.writable(a); err != nil {
			respondError(w, err)
			return a, false
		}
	}
	return a, true
}
func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, false)
	if !ok {
		return
	}
	views, err := s.Views(r.Context(), a)
	if err != nil {
		respondError(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": views})
}
func (s *Service) detail(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, false)
	if !ok {
		return
	}
	b, err := s.binding(r.Context(), a, chi.URLParam(r, "appID"))
	if err != nil {
		respondError(w, err)
		return
	}
	respond(w, 200, s.view(a, b, func() appcatalog.Definition { d, _ := s.registry().Lookup(b.AppID); return d }()))
}
func (s *Service) connect(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	var input struct {
		Label     string `json:"label"`
		AccountID string `json:"account_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	input.Label = strings.TrimSpace(input.Label)
	if len(input.Label) > 120 {
		respondError(w, problem(400, "invalid_label"))
		return
	}
	op, err := s.StartAsync(r.Context(), a, chi.URLParam(r, "appID"), input.Label, input.AccountID)
	if err != nil {
		respondError(w, err)
		return
	}
	respond(w, 202, op)
}
func (s *Service) operation(w http.ResponseWriter, r *http.Request) {
	var callback string
	if r.Method == http.MethodPost {
		var input struct {
			URL string `json:"callback_url"`
		}
		if !decode(w, r, &input) {
			return
		}
		callback = input.URL
		if callback == "" || len(callback) > 8192 {
			respondError(w, problem(400, "invalid_callback"))
			return
		}
	}
	var op Operation
	var err error
	if callback == "" {
		op, err = s.PollSnapshot(r.Context(), r, chi.URLParam(r, "operationID"))
	} else {
		op, err = s.Poll(r.Context(), r, chi.URLParam(r, "operationID"), callback)
	}
	if err != nil {
		respondError(w, err)
		return
	}
	respond(w, 200, op)
}
func (s *Service) update(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	kind := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var input struct {
		Enabled   *bool    `json:"enabled"`
		Tools     []string `json:"enabled_tools"`
		AccountID string   `json:"account_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	if kind == "enabled" && input.Enabled == nil {
		respondError(w, problem(400, "enabled_required"))
		return
	}
	enabled := input.Enabled != nil && *input.Enabled
	view, err := s.Update(r.Context(), a, chi.URLParam(r, "appID"), kind, enabled, input.Tools, input.AccountID)
	if err != nil {
		respondError(w, err)
		return
	}
	respond(w, 200, view)
}
func (s *Service) remove(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	remove := s.Remove
	if r.URL.Query().Get("scope") == "server" {
		remove = s.Forget
	}
	if err := remove(r.Context(), a, chi.URLParam(r, "appID"), chi.URLParam(r, "accountID")); err != nil {
		respondError(w, err)
		return
	}
	respond(w, 204, nil)
}

func NewError(status int, code string) error { return problem(status, code) }

func (s *Service) known(id string) bool { _, ok := s.registry().Lookup(id); return ok }

// PublicCallback accepts only the state issued by the selected native CLI.
// It forwards the result but defers binding persistence to authenticated Poll.
func (s *Service) PublicCallback(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	if len(values["state"]) != 1 || values.Get("state") == "" {
		respondError(w, problem(400, "invalid_authorization_state"))
		return
	}
	key := sha256.Sum256([]byte(values.Get("state")))
	s.mu.Lock()
	var state *operationState
	for _, candidate := range s.operations {
		if candidate.callbackKey == key {
			state = candidate
			break
		}
	}
	s.mu.Unlock()
	ok := state != nil
	if !ok {
		respondError(w, problem(410, "authorization_expired"))
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	defer s.finish(state)
	op := &state.op
	if s.cancelled(state) || time.Now().After(op.ExpiresAt) || terminal(op.Status) || state.callbackUsed {
		respondError(w, problem(410, "authorization_expired"))
		return
	}
	authorization, err := url.Parse(op.AuthorizationURL)
	if err != nil {
		respondError(w, problem(400, "invalid_authorization_state"))
		return
	}
	expected := authorization.Query().Get("state")
	if err != nil || expected == "" || len(values["state"]) != 1 || subtle.ConstantTimeCompare([]byte(values.Get("state")), []byte(expected)) != 1 {
		respondError(w, problem(400, "invalid_authorization_state"))
		return
	}
	redirect, err := url.Parse(authorization.Query().Get("redirect_uri"))
	if err != nil || !callbackurl.Matches(redirect.String(), strings.TrimRight(s.CallbackBaseURL, "/")+"/callback") || r.URL.Path != redirect.Path || r.URL.RawPath != "" {
		respondError(w, problem(400, "invalid_authorization_redirect"))
		return
	}
	if err = s.Host.ValidateTarget(r.Context(), op.Target); err != nil {
		cancelOperation(op)
		respondError(w, problem(403, "authorization_unavailable"))
		return
	}
	if values.Get("error") != "" {
		op.Status = "failed"
		op.ErrorCode = "authorization_denied"
		op.AuthorizationURL = ""
		s.cleanupAsync(op)
		respondError(w, problem(400, "authorization_denied"))
		return
	}
	if len(values["code"]) != 1 || values.Get("code") == "" || len(values.Get("code")) > 4096 {
		respondError(w, problem(400, "invalid_authorization_callback"))
		return
	}
	query := url.Values{"state": {expected}, "code": {values.Get("code")}}
	if issuer := values.Get("iss"); issuer != "" {
		query.Set("iss", issuer)
	}
	redirect.RawQuery = query.Encode()
	state.callbackUsed = true
	cmd := operationCommand(op, "connect_callback")
	cmd.CallbackURL = redirect.String()
	result, err := s.Host.Command(r.Context(), op.Target, cmd)
	if err != nil {
		respondError(w, problem(503, "runtime_unavailable"))
		return
	}
	if err = s.Host.ValidateTarget(r.Context(), op.Target); err != nil || s.cancelled(state) {
		cancelOperation(op)
		s.cleanupAsync(op)
		respondError(w, problem(409, "runtime_changed"))
		return
	}
	state.callbackResult = &result
	op.Status = "pending"
	op.AuthorizationURL = ""
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write([]byte("Authorization received. Return to the Agent application window to finish connecting."))
}

func (s *Service) refresh(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	view, err := s.Refresh(r.Context(), a, chi.URLParam(r, "appID"))
	if err != nil {
		respondError(w, err)
		return
	}
	respond(w, 200, view)
}
