package agents

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

// Custom roles have their own namespace so their names can include legacy role IDs.
const customRolePrefix = "tag:"

func normalizeRole(role string) string {
	switch role {
	case "general", "architecture", "frontend", "backend", "":
		return "development"
	default:
		return role
	}
}

func validatePlazaRole(role string) (string, error) {
	switch role {
	case "general", "architecture", "frontend", "backend", "development", "testing", "product":
		return normalizeRole(role), nil
	}
	if label, custom := strings.CutPrefix(role, customRolePrefix); custom && len(label) <= 256 {
		name, _, err := NormalizeName(label)
		if err == nil && utf8.RuneCountInString(name) <= 24 && ScanText(name) == "" {
			return customRolePrefix + name, nil
		}
	}
	return "", problem(http.StatusBadRequest, "invalid_role")
}

func (s *Service) listRoles(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	roles, err := s.Store.ListRoles(r.Context(), actor)
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"roles": roles})
}

func (s *Service) updateRole(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	id := chi.URLParam(r, "listingID")
	if !validID(id) {
		failHTTP(w, problem(http.StatusBadRequest, "invalid_id"))
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	role, err := validatePlazaRole(req.Role)
	if err == nil {
		err = s.Store.UpdateRole(r.Context(), actor, id, role)
	}
	if err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]string{"role": role})
}
