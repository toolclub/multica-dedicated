package agents

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

//go:embed assets/worker.mjs assets/workspace-compose.bootstrap.json
var workerFiles embed.FS

type Service struct {
	// seeyon: bounded file commands recheck the initiating user's LDAP epoch.
	AuthorizeWorkspaceFiles func(context.Context, string) (string, error)
	WakeWorkspaceFiles      func(string)
	WakeUploadExtractions   func(string)
	RuntimeBuiltins         []RuntimeBuiltinSkill
	Registry                *BootstrapRegistry
	Store                   Repository
	Host                    Host
	Sealer                  Sealer
	Bootstrap               *Bootstrap
}

func (s *Service) Router() chi.Router {
	r := chi.NewRouter()
	s.registerBootstrapRoutes(r)
	s.registerMemoryRoutes(r)
	s.registerWorkspaceFileRoutes(r)
	s.registerBoundWorkdirRoutes(r)
	r.Get("/", s.list)
	r.Get("/roles", s.listRoles)
	r.Patch("/{listingID}/role", s.updateRole)
	r.Get("/options", s.options)
	r.Get("/{listingID}/capabilities", s.capabilities)
	r.Get("/worker.mjs", s.worker)
	r.Get("/bootstrap/workspace-compose.skill", s.bootstrap)
	r.Get("/operations", s.operations)
	r.Get("/installations", s.installations)
	r.Post("/prepare", s.prepare)
	r.Get("/operations/{operationID}", s.operation)
	r.Get("/operations/{operationID}/conversations", s.conversations)
	r.Post("/operations/{operationID}/conversations/{sessionID}/messages", s.conversationMessage)
	r.Get("/operations/{operationID}/payload", s.payload)
	r.Get("/operations/{operationID}/credentials", s.credentials)
	r.Post("/operations/{operationID}/credentials/consumed", s.credentialsConsumed)
	r.Post("/operations/{operationID}/retry", s.retry)
	r.Post("/operations/{operationID}/report", s.report)
	r.Post("/operations/{operationID}/publish", s.publish)
	r.Post("/operations/{operationID}/register", s.register)
	r.Post("/operations/{operationID}/cancel", s.cancel)
	r.Post("/{listingID}/install", s.install)
	r.Post("/{listingID}/withdraw", s.withdraw)
	return r
}

func respond(w http.ResponseWriter, status int, value any) {
	// Owner responses do not duplicate source skills or their original instructions.
	// The task-only payload wraps Operation in a map and intentionally retains them.
	if op, ok := value.(Operation); ok {
		op.Context.PlatformFiles = nil
		op.Context.Blueprint = Blueprint{}
		value = op
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func failHTTP(w http.ResponseWriter, err error) {
	var api *APIError
	if errors.As(err, &api) {
		respond(w, api.Status, map[string]string{"error": api.Code, "code": api.Code})
		return
	}
	if errors.Is(err, ErrInvalidPackage) {
		respond(w, 400, map[string]string{"error": "invalid_package", "code": "invalid_package"})
		return
	}
	respond(w, 500, map[string]string{"error": "operation_failed", "code": "operation_failed"})
}
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxPackageBytes+(64<<10))
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		failHTTP(w, problem(400, "invalid_request"))
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		failHTTP(w, problem(400, "invalid_request"))
		return false
	}
	return true
}
func validID(value string) bool { id, err := uuid.Parse(value); return err == nil && id != uuid.Nil }
func (s *Service) actor(w http.ResponseWriter, r *http.Request, human bool) (Actor, bool) {
	a, err := s.Host.Actor(r)
	if err == nil && !validID(a.WorkspaceID) {
		err = problem(400, "workspace_required")
	}
	if err == nil && human && !a.Human {
		err = problem(403, "human_action_required")
	}
	if err != nil {
		failHTTP(w, err)
		return Actor{}, false
	}
	return a, true
}
func (s *Service) ownOperation(w http.ResponseWriter, r *http.Request, worker bool) (Actor, Operation, bool) {
	a, ok := s.actor(w, r, !worker)
	if !ok {
		return a, Operation{}, false
	}
	id := chi.URLParam(r, "operationID")
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return a, Operation{}, false
	}
	op, err := s.Store.Operation(r.Context(), id)
	if err == nil {
		if worker {
			if a.Human {
				err = problem(403, "task_identity_required")
			} else {
				err = s.Host.AuthorizeWorker(r.Context(), a, op)
			}
		} else if op.OwnerID != a.UserID || op.WorkspaceID != a.WorkspaceID {
			err = problem(404, "not_found")
		}
	}
	if err != nil {
		failHTTP(w, err)
		return a, Operation{}, false
	}
	return a, op, true
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(search) > 200 {
		failHTTP(w, problem(400, "search_too_long"))
		return
	}
	filter := CatalogFilter{Search: search, Role: r.URL.Query().Get("role"), Author: r.URL.Query().Get("author"), Mine: r.URL.Query().Get("mine") == "true"}
	if filter.Author != "" && !validID(filter.Author) {
		failHTTP(w, problem(400, "invalid_author"))
		return
	}
	if filter.Role != "" {
		role, err := validatePlazaRole(filter.Role)
		if err != nil {
			failHTTP(w, err)
			return
		}
		filter.Role = role
	}
	if cursor := r.URL.Query().Get("cursor"); cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		parts := strings.SplitN(string(raw), "|", 2)
		if err != nil || len(raw) > 160 || len(parts) != 2 || !validID(parts[1]) {
			failHTTP(w, problem(400, "invalid_cursor"))
			return
		}
		if _, err := time.Parse(time.RFC3339Nano, parts[0]); err != nil {
			failHTTP(w, problem(400, "invalid_cursor"))
			return
		}
		filter.BeforeTime, filter.BeforeID = parts[0], parts[1]
	}
	items, err := s.Store.List(r.Context(), a, filter)
	if err != nil {
		failHTTP(w, err)
		return
	}
	next := ""
	if len(items) > 50 {
		items = items[:50]
		last := items[49]
		next = base64.RawURLEncoding.EncodeToString([]byte(last.UpdatedAt.Format(time.RFC3339Nano) + "|" + last.ID))
	}
	respond(w, 200, map[string]any{"items": items, "next_cursor": next})
}
func (s *Service) options(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	id := r.URL.Query().Get("workspace_id")
	if !validID(id) || id != a.WorkspaceID {
		failHTTP(w, problem(400, "workspace_required"))
		return
	}
	value, err := s.Host.Options(r.Context(), a, id)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, value)
}
func (s *Service) worker(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.actor(w, r, false); !ok {
		return
	}
	body, err := workerFiles.ReadFile("assets/worker.mjs")
	if err != nil {
		failHTTP(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-SHA256", Digest(body))
	_, _ = w.Write(body)
}

func validateSelection(input *Selection, kind string) error {
	if input.MemoryEntries != nil {
		if kind != "export" {
			return problem(400, "invalid_memory_selection")
		}
		if err := validatePublicationRefs(*input.MemoryEntries); err != nil {
			return err
		}
	}
	if input.TargetAgentID != "" {
		if kind != "install" || !validID(input.TargetAgentID) {
			return problem(400, "invalid_target_agent")
		}
		if input.InstallMode == "new" {
			return problem(400, "invalid_install_mode")
		}
	}
	if input.ProjectID != "" && !validID(input.ProjectID) {
		return problem(400, "invalid_project")
	}
	if input.ProductLine != "" && !skillName.MatchString(input.ProductLine) {
		return problem(400, "invalid_product")
	}
	if input.InstallMode == "" {
		input.InstallMode = "auto"
	}
	switch input.InstallMode {
	case "auto", "new", "existing":
	default:
		return problem(400, "invalid_install_mode")
	}
	if kind == "install" && !input.FullAccess {
		return problem(400, "full_access_required")
	}
	if kind == "install" && input.InstallMode == "new" && input.ProductLine == "" {
		return problem(400, "product_required")
	}
	if input.Model != "" && !modelID.MatchString(input.Model) {
		return problem(400, "invalid_model")
	}
	if !validID(input.WorkspaceID) || !validID(input.RuntimeID) || !validID(input.RequestKey) || (input.HelperID != "" && !validID(input.HelperID)) {
		return problem(400, "invalid_selection")
	}
	if kind == "export" && !validID(input.SourceID) {
		return problem(400, "source_agent_required")
	}
	if input.ListingID != "" && !validID(input.ListingID) {
		return problem(400, "invalid_listing")
	}
	input.Root = strings.TrimSpace(input.Root)
	for _, r := range input.Root {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return problem(400, "invalid_workspace_root")
		}
	}
	if len(input.Root) > 1024 || len(input.Root) < 2 || strings.ContainsAny(input.Root, "\x00\r\n") {
		return problem(400, "workspace_root_required")
	}
	if !strings.HasPrefix(input.Root, "/") && !(len(input.Root) > 2 && input.Root[1] == ':' && (input.Root[2] == '\\' || input.Root[2] == '/')) {
		return problem(400, "absolute_workspace_root_required")
	}
	name, _, err := NormalizeName(input.Name)
	if err != nil {
		return problem(400, "invalid_name")
	}
	input.Name = name
	if input.MemoryMode == "" {
		input.MemoryMode = "none"
	}
	if input.MemoryMode != "none" && input.MemoryMode != "distill" && !(kind == "export" && input.MemoryMode == "entries") {
		return problem(400, "invalid_memory_mode")
	}
	if input.Role == "" {
		if kind == "export" && input.ListingID != "" {
			return nil
		}
		input.Role = "development"
	}
	role, err := validatePlazaRole(input.Role)
	input.Role = role
	return err
}

func (s *Service) prepare(w http.ResponseWriter, r *http.Request) { s.start(w, r, "export") }
func (s *Service) install(w http.ResponseWriter, r *http.Request) { s.start(w, r, "install") }
func (s *Service) start(w http.ResponseWriter, r *http.Request, kind string) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	var request startRequest
	if !decode(w, r, &request) {
		return
	}
	input := request.Selection
	if kind == "install" {
		input.ListingID = chi.URLParam(r, "listingID")
	}
	if !validID(input.WorkspaceID) {
		failHTTP(w, problem(400, "invalid_selection"))
		return
	}
	if input.WorkspaceID != a.WorkspaceID {
		failHTTP(w, problem(404, "workspace_not_found"))
		return
	}
	selectedReleaseID := ""
	if kind == "install" {
		raw, _, releaseID, err := s.Store.Release(r.Context(), a.WorkspaceID, input.ListingID, "")
		if err != nil {
			failHTTP(w, err)
			return
		}
		var bundle Package
		if err := json.Unmarshal(raw, &bundle); err != nil {
			failHTTP(w, err)
			return
		}
		input.ProductLine = bundle.Requirements.ProductLine
		selectedReleaseID = releaseID
	}
	if err := validateSelection(&input, kind); err != nil {
		failHTTP(w, err)
		return
	}
	if request.GitLab != nil {
		if kind != "install" {
			failHTTP(w, problem(400, "credentials_not_allowed"))
			return
		}
		if err := validateCredentials(request.GitLab); err != nil {
			failHTTP(w, err)
			return
		}
		if s.Sealer == nil {
			failHTTP(w, problem(503, "credential_encryption_unavailable"))
			return
		}
	}
	selection, err := s.Host.AuthorizeSelection(r, a, input, kind)
	if err != nil {
		failHTTP(w, err)
		return
	}
	selectionBytes, _ := json.Marshal(input)
	fingerprint := Digest(selectionBytes)
	op := Operation{RequestFingerprint: fingerprint, ID: NewID(), OwnerID: a.UserID, WorkspaceID: input.WorkspaceID, Kind: kind, State: "pending", Selection: input, Context: selection, Attempt: 1}
	op.ReleaseID = selectedReleaseID
	if err := s.pinBootstrap(r.Context(), a, &op); err != nil {
		failHTTP(w, err)
		return
	}
	stored, fresh, err := s.Store.CreateOperation(r.Context(), op)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if !fresh {
		if stored.Kind != kind || stored.RequestFingerprint != fingerprint {
			failHTTP(w, problem(409, "request_key_reused"))
			return
		}
		respond(w, 200, stored)
		return
	}
	op = stored
	if err = s.saveCredentials(r, op, request.GitLab); err != nil {
		op.State = "failed"
		op.ErrorCode = "credential_storage_failed"
		_ = s.Store.UpdateOperation(r.Context(), op, "pending")
		failHTTP(w, err)
		return
	}
	op, err = s.dispatch(r, a, op)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 201, op)
}

func (s *Service) operation(w http.ResponseWriter, r *http.Request) {
	_, op, ok := s.ownOperation(w, r, false)
	if !ok {
		return
	}
	if op.State == "pending" || op.State == "running" {
		status, err := s.Host.TaskStatus(r.Context(), op)
		if err == nil && (status == "failed" || status == "cancelled" || status == "completed") {
			op.State = "failed"
			switch status {
			case "failed":
				op.ErrorCode = "execution_failed_before_receipt"
			case "cancelled":
				op.ErrorCode = "execution_cancelled_before_receipt"
			default:
				op.ErrorCode = "execution_ended_without_receipt"
			}
			op, err = s.Store.ReconcileOperation(r.Context(), op)
			if err != nil {
				failHTTP(w, err)
				return
			}
		}
		if time.Since(op.UpdatedAt) > 24*time.Hour {
			op.State = "failed"
			op.ErrorCode = "operation_timeout"
			op, err = s.Store.ReconcileOperation(r.Context(), op)
			if err != nil {
				failHTTP(w, err)
				return
			}
		}
	}
	respond(w, 200, op)
}

func (s *Service) payload(w http.ResponseWriter, r *http.Request) {
	a, op, ok := s.ownOperation(w, r, true)
	if !ok {
		return
	}
	if op.State != "pending" && op.State != "running" && op.State != "installed" {
		failHTTP(w, problem(409, "operation_not_running"))
		return
	}
	if op.TaskID == "" {
		op.TaskID = a.TaskID
	}
	if op.State != "installed" {
		op.State = "running"
		if err := s.Store.UpdateOperation(r.Context(), op, "pending", "running"); err != nil {
			failHTTP(w, err)
			return
		}
	}
	// The worker only handles files. Database selections are pinned on the
	// operation and copied by the server when the publisher approves it.
	op.Selection.MemoryEntries = nil
	result := map[string]any{"operation": op, "format": PackageFormat, "supported_formats": []string{PackageFormat, ImagePackageFormat}}
	if op.Kind == "export" {
		result["runtime_builtin_skills"] = s.RuntimeBuiltins
	}
	if op.Kind == "install" {
		if store, ok := s.Store.(*Store); ok {
			if op.Context.MemoryBundle == nil {
				bundle, err := store.installationMemory(r.Context(), op)
				if err != nil {
					failHTTP(w, err)
					return
				}
				op.Context.MemoryBundle, err = store.freezeInstallationMemory(r.Context(), op, bundle)
				if err != nil {
					failHTTP(w, err)
					return
				}
				result["operation"] = op
			}
			result["memory_files"] = InstallationMemoryFiles(op)
		}
		bootstrap, err := s.bootstrapForOperation(r.Context(), op)
		if err != nil {
			failHTTP(w, err)
			return
		}
		if bootstrap != nil {
			url := "/api/seeyon/agents/operations/" + op.ID + "/bootstrap"
			result["bootstrap"] = map[string]string{"url": url, "sha256": Digest(bootstrap.Content), "compose_version": bootstrap.Version, "format": bootstrap.Format}
		}
	}
	if op.Kind == "install" {
		data, sha, _, err := s.Store.Release(r.Context(), op.WorkspaceID, op.Selection.ListingID, op.ReleaseID)
		if err != nil {
			failHTTP(w, err)
			return
		}
		var envelope struct {
			Format string `json:"format"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			failHTTP(w, err)
			return
		}
		result["format"] = envelope.Format
		result["package_base64"] = base64.StdEncoding.EncodeToString(data)
		result["package_sha256"] = sha
		if op.Context.PreviousReleaseID != "" {
			previous, previousSHA, _, err := s.Store.Release(r.Context(), op.WorkspaceID, op.Selection.ListingID, op.Context.PreviousReleaseID)
			if err != nil {
				failHTTP(w, err)
				return
			}
			result["previous_package_base64"] = base64.StdEncoding.EncodeToString(previous)
			result["previous_package_sha256"] = previousSHA
		}
	}
	respond(w, 200, result)
}

type reportRequest struct {
	Status              string              `json:"status"`
	Stage               string              `json:"stage,omitempty"`
	Draft               *Package            `json:"draft,omitempty"`
	Receipt             *Receipt            `json:"receipt,omitempty"`
	ErrorCode           string              `json:"error_code,omitempty"`
	MissingRepositories []string            `json:"missing_repositories,omitempty"`
	WorkspaceConflicts  []WorkspaceConflict `json:"workspace_conflicts,omitempty"`
}

func (s *Service) report(w http.ResponseWriter, r *http.Request) {
	var body reportRequest
	if !decode(w, r, &body) {
		return
	}
	if body.Status == "completed" {
		_, admitted, ok := s.ownOperation(w, r, true)
		if !ok {
			return
		}
		release, err := s.Store.CompletionGuard(r.Context(), admitted.ID)
		if err != nil {
			failHTTP(w, err)
			return
		}
		defer release()
	}
	// Revalidate after waiting: a task may have ended or been superseded.

	a, op, ok := s.ownOperation(w, r, true)
	if !ok {
		return
	}
	if op.State == "completed" || op.State == "published" || op.State == "awaiting_review" {
		respondWorkerOperation(w, op)
		return
	}
	if op.State != "pending" && op.State != "running" && op.State != "installed" {
		failHTTP(w, problem(409, "operation_not_running"))
		return
	}
	if body.Status == "running" {
		if !validStage(body.Stage) {
			failHTTP(w, problem(400, "invalid_stage"))
			return
		}
		op.State = "running"
		op.Stage = body.Stage
		if err := s.Store.UpdateOperation(r.Context(), op, "pending", "running"); err != nil {
			failHTTP(w, err)
			return
		}
		respondWorkerOperation(w, op)
		return
	}
	if body.Status != "failed" && body.Status != "completed" {
		failHTTP(w, problem(400, "invalid_report_status"))
		return
	}
	if body.Status == "failed" {
		op.State = "failed"
		op.ErrorCode = safeFailure(body.ErrorCode)
		if op.Kind == "install" && (op.ErrorCode == "workspace_compose_failed" || op.ErrorCode == "workspace_doctor_failed") {
			op.MissingRepositories = safeCheckoutFailurePaths(body.MissingRepositories)
		}
		if op.Kind == "install" && op.ErrorCode == "workspace_compose_failed" {
			op.WorkspaceConflicts = safeWorkspaceConflicts(body.WorkspaceConflicts)
		}
		if err := s.Store.UpdateOperation(r.Context(), op, "pending", "running", "installed"); err != nil {
			failHTTP(w, err)
			return
		}
		respondWorkerOperation(w, op)
		return
	}
	if op.Kind == "export" {
		if body.Draft == nil {
			failHTTP(w, problem(400, "draft_required"))
			return
		}
		findings, err := ValidatePackage(body.Draft)
		if err != nil {
			failHTTP(w, err)
			return
		}
		if len(findings) > 0 {
			respond(w, 422, map[string]any{"error": "private_content_detected", "code": "private_content_detected", "findings": findings})
			return
		}
		if op.Selection.ProductLine != "" && body.Draft.Requirements.ProductLine != op.Selection.ProductLine {
			failHTTP(w, problem(409, "product_incompatible"))
			return
		}
		op.Draft = body.Draft
		op.State = "awaiting_review"
		op.Stage = "complete"
		if err = s.Store.UpdateOperation(r.Context(), op, "pending", "running"); err != nil {
			failHTTP(w, err)
			return
		}
		respondWorkerOperation(w, op)
		return
	}
	if body.Receipt == nil {
		failHTTP(w, problem(400, "receipt_required"))
		return
	}
	data, sha, _, err := s.Store.Release(r.Context(), op.WorkspaceID, op.Selection.ListingID, op.ReleaseID)
	if err != nil {
		failHTTP(w, err)
		return
	}
	var p Package
	if err = json.Unmarshal(data, &p); err != nil {
		failHTTP(w, err)
		return
	}
	if err = s.validateInstallationReceipt(r.Context(), op, p, sha, *body.Receipt); err != nil {
		failHTTP(w, err)
		return
	}
	op.Receipt, _ = json.Marshal(body.Receipt)
	op.State = "installed"
	op.Stage = "complete"
	if err = s.Store.UpdateOperation(r.Context(), op, "pending", "running", "installed"); err != nil {
		failHTTP(w, err)
		return
	}
	owner := Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID, Human: true}
	_ = a
	id, err := s.Host.Register(r.Context(), owner, op, p, *body.Receipt)
	if err != nil {
		var api *APIError
		if errors.As(err, &api) && api.Status == 409 {
			op.ErrorCode = api.Code
			_ = s.Store.UpdateOperation(r.Context(), op, "installed")
			respondWorkerOperation(w, op)
			return
		}
		failHTTP(w, err)
		return
	}
	op.State = "completed"
	op.AgentID = id
	respondWorkerOperation(w, op)
}

func safeCheckoutFailurePaths(paths []string) []string {
	var result []string
	seen := make(map[string]bool)
	for _, path := range paths {
		if seen[path] || !safeWorkspaceFailurePath(path) {
			continue
		}
		seen[path] = true
		result = append(result, path)
		if len(result) == 100 {
			break
		}
	}
	return result
}

func safeWorkspaceFailurePath(path string) bool {
	return len(path) <= 512 && validPortablePath(path) && !strings.ContainsAny(path, "<>\"|?*") && ScanText(path) == ""
}

func safeWorkspaceConflicts(conflicts []WorkspaceConflict) []WorkspaceConflict {
	var result []WorkspaceConflict
	seen := make(map[string]bool)
	for _, conflict := range conflicts {
		switch conflict.Reason {
		case "cursor-project-mcp-conflict", "tracked-project-artifact-preserved", "legacy-project-settings-need-review", "legacy-project-artifact-edited", "legacy-index-recovery-required":
			if !seen[conflict.Path] && safeWorkspaceFailurePath(conflict.Path) {
				result = append(result, conflict)
				seen[conflict.Path] = true
			}
		}
		if len(result) == 100 {
			break
		}
	}
	return result
}

func (s *Service) publish(w http.ResponseWriter, r *http.Request) {
	_, op, ok := s.ownOperation(w, r, false)
	if !ok {
		return
	}
	var req struct {
		Approved  bool     `json:"approved"`
		Draft     *Package `json:"draft"`
		Name      string   `json:"name"`
		Platforms []string `json:"platforms"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !req.Approved {
		failHTTP(w, problem(400, "review_confirmation_required"))
		return
	}
	if op.State == "published" {
		respond(w, 200, op)
		return
	}
	if op.State != "awaiting_review" || op.Draft == nil {
		failHTTP(w, problem(409, "operation_not_ready"))
		return
	}
	if req.Draft != nil {
		// Older editors omit capability metadata they cannot display.
		if req.Draft.Agent.Skills == nil {
			for _, skill := range op.Draft.Agent.Skills {
				for _, file := range req.Draft.Files {
					if file.Path == "skills/"+skill.Directory+"/SKILL.md" {
						req.Draft.Agent.Skills = append(req.Draft.Agent.Skills, skill)
						break
					}
				}
			}
		}
		if req.Draft.Agent.MCP == nil {
			req.Draft.Agent.MCP = op.Draft.Agent.MCP
		}
		for i := range req.Draft.Files {
			data, err := CapabilityFileBytes(req.Draft.Files[i])
			if err != nil {
				failHTTP(w, problem(400, "invalid_package"))
				return
			}
			req.Draft.Files[i].SHA256 = Digest(data)
		}
		op.Draft = req.Draft
	}
	if req.Name != "" {
		op.Selection.Name = req.Name
	}
	if len(req.Platforms) > 0 {
		op.Draft.Requirements.Platforms = req.Platforms
	}
	if name, _, err := NormalizeName(op.Selection.Name); err != nil {
		failHTTP(w, problem(400, "invalid_name"))
		return
	} else {
		op.Selection.Name = name
	}
	findings, err := ValidatePackage(op.Draft)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if len(findings) > 0 {
		respond(w, 422, map[string]any{"error": "private_content_detected", "code": "private_content_detected", "findings": findings})
		return
	}
	id, err := s.Store.Publish(r.Context(), op, *op.Draft)
	if err != nil {
		failHTTP(w, err)
		return
	}
	op, err = s.Store.Operation(r.Context(), op.ID)
	if err != nil {
		failHTTP(w, err)
		return
	}
	op.State = "published"
	op.ReleaseID = id
	respond(w, 200, op)
}
func (s *Service) register(w http.ResponseWriter, r *http.Request) {
	a, op, ok := s.ownOperation(w, r, false)
	if !ok {
		return
	}
	if op.State == "completed" {
		respond(w, 200, op)
		return
	}
	if op.State != "installed" {
		failHTTP(w, problem(409, "installation_receipt_required"))
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	name, _, err := NormalizeName(body.Name)
	if err != nil {
		failHTTP(w, problem(400, "invalid_name"))
		return
	}
	op.Selection.Name = name
	if err = s.Store.UpdateOperation(r.Context(), op, "installed"); err != nil {
		failHTTP(w, err)
		return
	}
	data, sha, _, err := s.Store.Release(r.Context(), op.WorkspaceID, op.Selection.ListingID, op.ReleaseID)
	if err != nil {
		failHTTP(w, err)
		return
	}
	var p Package
	var receipt Receipt
	if json.Unmarshal(data, &p) != nil || json.Unmarshal(op.Receipt, &receipt) != nil {
		failHTTP(w, problem(409, "invalid_receipt"))
		return
	}
	if err = s.validateInstallationReceipt(r.Context(), op, p, sha, receipt); err != nil {
		failHTTP(w, err)
		return
	}
	id, err := s.Host.Register(r.Context(), a, op, p, receipt)
	if err != nil {
		failHTTP(w, err)
		return
	}
	op.State = "completed"
	op.AgentID = id
	respond(w, 200, op)
}
func (s *Service) cancel(w http.ResponseWriter, r *http.Request) {
	a, op, ok := s.ownOperation(w, r, false)
	if !ok {
		return
	}
	if op.State == "completed" || op.State == "published" {
		failHTTP(w, problem(409, "operation_finished"))
		return
	}
	if err := s.Host.Cancel(r.Context(), a, op); err != nil {
		failHTTP(w, err)
		return
	}
	op.State = "cancelled"
	if err := s.Store.UpdateOperation(r.Context(), op, "pending", "running", "awaiting_review", "installed", "failed", "cancelled"); err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, op)
}
func (s *Service) withdraw(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	id := chi.URLParam(r, "listingID")
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	if err := s.Store.Withdraw(r.Context(), id, a); err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]string{"status": "withdrawn"})
}

func safeFailure(code string) string {
	switch code {
	case "source_skill_workspace_conflict", "platform_skill_conflict", "platform_mcp_conflict", "invalid_platform_capabilities":
		return code
	case "memory_export_limit", "incomplete_skill_export", "operation_connection_lost", "bootstrap_pin_missing", "bootstrap_pin_changed", "bootstrap_downgrade_not_allowed", "bootstrap_ownership_invalid", "bootstrap_incomplete", "bootstrap_unsupported", "invalid_package", "agent_description_too_long", "invalid_server_response", "disk_space_required", "filesystem_path_conflict", "source_file_missing", "previous_installation_required", "bootstrap_invalid", "execution_stop_unverified", "filesystem_permission_required", "invalid_arguments", "invalid_plan", "project_credentials_required", "server_not_configured", "task_identity_required", "unsafe_request", "unsafe_response", "workspace_compose_failed", "workspace_doctor_failed", "workspace_locked", "workspace_prepare_failed", "workspace_rules_unknown", "credentials_missing", "credential_invalid", "credential_host_mismatch", "bootstrap_unavailable", "compose_failed", "doctor_failed", "full_access_required", "workspace_missing", "workspace_not_ready", "configuration_changed", "dependency_missing", "platform_incompatible", "product_incompatible", "file_conflict", "unsafe_path", "private_content_detected", "version_incompatible", "memory_review_required":
		return code
	}
	return "local_operation_failed"
}

func operationPrompt(op Operation) string {
	return fmt.Sprintf(`Perform the user's Seeyon Agent Plaza %s operation %s on this runtime. Do not publish content or create platform agents yourself. Do not print any credentials. The platform-provided deterministic worker performs file validation, installation and completion reporting; a chat statement is not a completion receipt.

Download the fixed worker with Node using MULTICA_SERVER_URL and the task-scoped MULTICA_TOKEN from this task environment. Normalize ws/wss to http/https and fetch /api/seeyon/agents/worker.mjs from that same origin with redirect:'error' and an Authorization header built in memory. Verify the response SHA-256 against X-Content-SHA256 before writing a private temporary .mjs file. Never place the token value in shell arguments, logs or any file. Run that worker with arguments %s prepare, using Node 18 or newer.

For export, prepare creates a private review draft. If needsDistillation is true, read the listed local paths and write experience.md in the staging directory with Applicability, Procedure, Verification and Limits. Exclude raw transcripts, customer data, credentials, personal details and absolute home paths from that summary and from chat. Otherwise, leave the prepared experiences intact. Run the same worker with arguments %s finish. The publisher reviews the draft before publication.

For install, prepare performs the verified installation and reports a structured receipt. Do not run scripts from the downloaded capability package, overwrite existing custom content, invent receipt fields, force version checks, or edit public workspace AGENTS. Report any blocked requirement truthfully. Retrieve GitLab credentials only inside the worker through the operation credentials endpoint; never fetch or display them in conversation. Installation is authorized with full access, including network and dependency installation. Use the platform-provided bootstrap only; it runs workspace-compose for assembly and doctor before materializing capability files. Do not invoke a real agent CLI to test credentials.`, op.Kind, op.ID, op.ID, op.ID)
}

type startRequest struct {
	Selection
	GitLab *GitLabCredentials `json:"gitlab,omitempty"`
}

func validateCredentials(c *GitLabCredentials) error {
	u, err := url.Parse(c.Server)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return problem(400, "invalid_gitlab_server")
	}
	if len(c.Server) > 1024 || len(c.User) > 200 || len(c.Token) > 4096 || strings.TrimSpace(c.User) == "" || strings.TrimSpace(c.Token) == "" {
		return problem(400, "invalid_gitlab_credentials")
	}
	for _, v := range []string{c.Server, c.User, c.Token} {
		for _, r := range v {
			if unicode.IsControl(r) {
				return problem(400, "invalid_gitlab_credentials")
			}
		}
	}
	c.Server = strings.TrimRight(c.Server, "/")
	return nil
}

func (s *Service) saveCredentials(r *http.Request, op Operation, c *GitLabCredentials) error {
	if c == nil {
		return nil
	}
	if s.Sealer == nil {
		return problem(503, "credential_encryption_unavailable")
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	sealed, err := s.Sealer.Seal(raw)
	clear(raw)
	if err != nil {
		return problem(503, "credential_encryption_unavailable")
	}
	return s.Store.StoreSecret(r.Context(), op.ID, op.Attempt, sealed)
}

func (s *Service) credentials(w http.ResponseWriter, r *http.Request) {
	_, op, ok := s.ownOperation(w, r, true)
	if !ok {
		return
	}
	if op.Kind != "install" || (op.State != "pending" && op.State != "running") {
		failHTTP(w, problem(409, "operation_not_running"))
		return
	}
	raw, err := s.Store.LoadSecret(r.Context(), op.ID, op.Attempt)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if len(raw) == 0 {
		respond(w, 200, map[string]any{"gitlab": nil})
		return
	}
	if s.Sealer == nil {
		failHTTP(w, problem(503, "credential_encryption_unavailable"))
		return
	}
	plain, err := s.Sealer.Open(raw)
	if err != nil {
		failHTTP(w, problem(409, "credentials_expired"))
		return
	}
	defer clear(plain)
	var c GitLabCredentials
	if json.Unmarshal(plain, &c) != nil {
		failHTTP(w, problem(409, "invalid_credentials"))
		return
	}
	respond(w, 200, map[string]any{"gitlab": c})
}
func (s *Service) credentialsConsumed(w http.ResponseWriter, r *http.Request) {
	_, op, ok := s.ownOperation(w, r, true)
	if !ok {
		return
	}
	if err := s.Store.ClearSecret(r.Context(), op.ID, op.Attempt); err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]string{"status": "cleared"})
}

func (s *Service) bootstrap(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.actor(w, r, false); !ok {
		return
	}
	if s.Bootstrap == nil || len(s.Bootstrap.Content) == 0 {
		failHTTP(w, problem(503, "bootstrap_unavailable"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-SHA256", Digest(s.Bootstrap.Content))
	_, _ = w.Write(s.Bootstrap.Content)
}
func (s *Service) operations(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	items, err := s.Store.Operations(r.Context(), a)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": items})
}

func (s *Service) dispatch(r *http.Request, a Actor, op Operation) (Operation, error) {
	ref, err := s.Host.PrepareOperation(r, a, op)
	if err == nil {
		op.SessionID = ref.SessionID
		op.Context.ExecutorID = ref.AgentID
		err = s.Store.UpdateOperation(r.Context(), op, "pending")
	}
	if err == nil {
		ref, err = s.Host.StartOperation(r, a, op, operationPrompt(op))
	}
	if err != nil {
		op.State = "failed"
		op.ErrorCode = "execution_start_failed"
		_ = s.Store.UpdateOperation(r.Context(), op, "pending")
		return op, err
	}
	// A worker may already have advanced the operation before dispatch returns.
	if err = s.Store.AttachTask(r.Context(), op.ID, ref.TaskID, op.Attempt); err != nil {
		return op, err
	}
	return s.Store.Operation(r.Context(), op.ID)
}
func (s *Service) retry(w http.ResponseWriter, r *http.Request) {
	a, op, ok := s.ownOperation(w, r, false)
	if !ok {
		return
	}
	if op.State != "failed" && op.State != "cancelled" {
		failHTTP(w, problem(409, "operation_not_retryable"))
		return
	}
	var body struct {
		GitLab *GitLabCredentials `json:"gitlab,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.GitLab != nil {
		if op.Kind != "install" {
			failHTTP(w, problem(400, "credentials_not_allowed"))
			return
		}
		if err := validateCredentials(body.GitLab); err != nil {
			failHTTP(w, err)
			return
		}
		if s.Sealer == nil {
			failHTTP(w, problem(503, "credential_encryption_unavailable"))
			return
		}
	}
	if _, err := s.Host.AuthorizeSelection(r, a, op.Selection, op.Kind); err != nil {
		failHTTP(w, err)
		return
	}
	if err := s.Host.Cancel(r.Context(), a, op); err != nil {
		failHTTP(w, err)
		return
	}
	if op.TaskID != "" {
		status, err := s.Host.TaskStatus(r.Context(), op)
		if err != nil {
			failHTTP(w, err)
			return
		}
		if status != "completed" && status != "failed" && status != "cancelled" {
			failHTTP(w, problem(409, "previous_operation_still_running"))
			return
		}
	}
	op.State = "pending"
	op.ErrorCode = ""
	op.MissingRepositories = nil
	op.WorkspaceConflicts = nil
	op.Stage = "prepare"
	op.TaskID = ""
	op.SessionID = ""
	op.Context.ExecutorID = ""
	op.Attempt++
	if err := s.Store.UpdateOperation(r.Context(), op, "failed", "cancelled"); err != nil {
		failHTTP(w, err)
		return
	}
	if err := s.saveCredentials(r, op, body.GitLab); err != nil {
		op.State = "failed"
		op.ErrorCode = "credential_storage_failed"
		_ = s.Store.UpdateOperation(r.Context(), op, "pending")
		failHTTP(w, err)
		return
	}
	result, err := s.dispatch(r, a, op)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, result)
}
func validStage(stage string) bool {
	switch stage {
	case "prepare", "bootstrap", "configure", "compose", "preflight", "materialize", "doctor", "complete":
		return true
	}
	return false
}

func (s *Service) installations(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	items, err := s.Store.Installations(r.Context(), a)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": items})
}

func respondWorkerOperation(w http.ResponseWriter, op Operation) {
	op.Draft = nil
	op.Receipt = nil
	respond(w, 200, op)
}
func (s *Service) validateInstallationReceipt(ctx context.Context, op Operation, p Package, sha string, r Receipt) error {
	if err := ValidateReceipt(op, p, sha, r); err != nil {
		return err
	}
	bootstrap, err := s.bootstrapForOperation(ctx, op)
	if err != nil {
		return err
	}
	return ValidateBootstrapReceipt(bootstrap, r)
}
