package handler

// Runtime-editable instance settings (Seeyon customization).
//
// Operator knobs were env-only and changed on restart. This file adds a small
// DB-backed override layer: an override row wins over the boot/env value, and
// an absent row means "inherit". Product code reads the effective value through
// loadInstanceConfigOverrides rather than h.cfg directly, so a change made in
// the console applies immediately and consistently across every node that
// shares the database.
//
// Scope of this file (kept out of the shared sqlc surface and product files):
//   - the override store + resolution
//   - GET/PUT /api/admin/config
// The only edits to product code are the three read sites that must consult the
// override (checkSignupAllowed, GetConfig, CreateWorkspace).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/util"
)

const (
	instanceConfigKeyAllowSignup               = "allow_signup"
	instanceConfigKeyAllowedEmails             = "allowed_emails"
	instanceConfigKeyAllowedEmailDomains       = "allowed_email_domains"
	instanceConfigKeyWorkspaceCreationDisabled = "workspace_creation_disabled"
	// instanceConfigKeyUsageMonthlyBudgetUSD is a numeric override (US dollars)
	// for the platform-usage cost budget shown in the admin console. Zero or an
	// absent row means "no budget configured" and disables the overage report.
	instanceConfigKeyUsageMonthlyBudgetUSD = "usage_monthly_budget_usd"
	// SkillHub registry overrides. The base URL is stored as plain JSON text;
	// the token is stored as a base64 ciphertext sealed by the deployment
	// keyring (MULTICA_CREDENTIAL_SECRET_KEY) and never returned to clients.
	instanceConfigKeySkillHubBaseURL = "skillhub_base_url"
	instanceConfigKeySkillHubToken   = "skillhub_token"
)

// instanceConfigOverrides holds only the keys that have an explicit override
// row. A nil field means "inherit the env/boot default" — never a zero value,
// so an instance that never touched the console keeps its exact prior behavior.
type instanceConfigOverrides struct {
	AllowSignup               *bool
	AllowedEmails             *[]string
	AllowedEmailDomains       *[]string
	WorkspaceCreationDisabled *bool
	UsageMonthlyBudgetUSD     *float64
	SkillHubBaseURL           *string
	SkillHubTokenCipher       *string
}

// loadInstanceConfigOverrides reads every override row. It is deliberately
// uncached: the table is tiny, every key is a primary-key lookup, and an
// uncached read means a console change is visible on the next request instead
// of after a TTL that would be wrong on multi-node deployments. A read error
// degrades to "no overrides" (env behavior) rather than failing the caller.
//
// Nil-safe on h.DB so handlers constructed without a database (unit tests)
// still work.
func (h *Handler) loadInstanceConfigOverrides(ctx context.Context) instanceConfigOverrides {
	var overrides instanceConfigOverrides
	if h.DB == nil {
		return overrides
	}

	rows, err := h.DB.Query(ctx, `SELECT key, value FROM instance_config`)
	if err != nil {
		return overrides
	}
	defer rows.Close()

	for rows.Next() {
		var (
			key string
			raw []byte
		)
		if err := rows.Scan(&key, &raw); err != nil {
			continue
		}
		switch key {
		case instanceConfigKeyAllowSignup:
			var v bool
			if json.Unmarshal(raw, &v) == nil {
				overrides.AllowSignup = &v
			}
		case instanceConfigKeyAllowedEmails:
			var v []string
			if json.Unmarshal(raw, &v) == nil {
				overrides.AllowedEmails = &v
			}
		case instanceConfigKeyAllowedEmailDomains:
			var v []string
			if json.Unmarshal(raw, &v) == nil {
				overrides.AllowedEmailDomains = &v
			}
		case instanceConfigKeyWorkspaceCreationDisabled:
			var v bool
			if json.Unmarshal(raw, &v) == nil {
				overrides.WorkspaceCreationDisabled = &v
			}
		case instanceConfigKeyUsageMonthlyBudgetUSD:
			var v float64
			if json.Unmarshal(raw, &v) == nil {
				overrides.UsageMonthlyBudgetUSD = &v
			}
		case instanceConfigKeySkillHubBaseURL:
			var v string
			if json.Unmarshal(raw, &v) == nil {
				overrides.SkillHubBaseURL = &v
			}
		case instanceConfigKeySkillHubToken:
			var v string
			if json.Unmarshal(raw, &v) == nil {
				overrides.SkillHubTokenCipher = &v
			}
		}
	}
	return overrides
}

// effectiveValues returns the four settings after applying overrides on top of
// the supplied boot defaults.
type instanceConfigValues struct {
	AllowSignup               bool     `json:"allow_signup"`
	AllowedEmails             []string `json:"allowed_emails"`
	AllowedEmailDomains       []string `json:"allowed_email_domains"`
	WorkspaceCreationDisabled bool     `json:"workspace_creation_disabled"`
	UsageMonthlyBudgetUSD     float64  `json:"usage_monthly_budget_usd"`
	// SkillHub registry: the effective base URL plus whether a token is
	// configured and a last-four hint. The token itself is write-only.
	SkillHubBaseURL   string `json:"skillhub_base_url"`
	SkillHubTokenSet  bool   `json:"skillhub_token_set"`
	SkillHubTokenHint string `json:"skillhub_token_hint,omitempty"`
}

type adminInstanceConfigResponse struct {
	// Values is what the server currently enforces.
	Values instanceConfigValues `json:"values"`
	// Env is the boot/env default, so the UI can show what "reset" restores.
	Env instanceConfigValues `json:"env"`
	// Overridden lists the keys with an explicit override row.
	Overridden []string `json:"overridden"`
}

func (h *Handler) instanceConfigEnvDefaults() instanceConfigValues {
	skillHub := envSkillHubConfig()
	return instanceConfigValues{
		AllowSignup:               h.cfg.AllowSignup,
		AllowedEmails:             emptyIfNil(h.cfg.AllowedEmails),
		AllowedEmailDomains:       emptyIfNil(h.cfg.AllowedEmailDomains),
		WorkspaceCreationDisabled: h.cfg.DisableWorkspaceCreation,
		SkillHubBaseURL:           skillHub.BaseURL,
		SkillHubTokenSet:          skillHub.Token != "",
		SkillHubTokenHint:         tokenHint(skillHub.Token),
	}
}

// tokenHint is the only token-derived value the admin API returns.
func tokenHint(token string) string {
	token = strings.TrimSpace(token)
	if len(token) < 4 {
		return ""
	}
	return "****" + token[len(token)-4:]
}

func (h *Handler) instanceConfigResponse(ctx context.Context) adminInstanceConfigResponse {
	o := h.loadInstanceConfigOverrides(ctx)
	env := h.instanceConfigEnvDefaults()
	values := env
	overridden := []string{}

	if o.AllowSignup != nil {
		values.AllowSignup = *o.AllowSignup
		overridden = append(overridden, instanceConfigKeyAllowSignup)
	}
	if o.AllowedEmails != nil {
		values.AllowedEmails = emptyIfNil(*o.AllowedEmails)
		overridden = append(overridden, instanceConfigKeyAllowedEmails)
	}
	if o.AllowedEmailDomains != nil {
		values.AllowedEmailDomains = emptyIfNil(*o.AllowedEmailDomains)
		overridden = append(overridden, instanceConfigKeyAllowedEmailDomains)
	}
	if o.WorkspaceCreationDisabled != nil {
		values.WorkspaceCreationDisabled = *o.WorkspaceCreationDisabled
		overridden = append(overridden, instanceConfigKeyWorkspaceCreationDisabled)
	}
	if o.UsageMonthlyBudgetUSD != nil {
		values.UsageMonthlyBudgetUSD = *o.UsageMonthlyBudgetUSD
		overridden = append(overridden, instanceConfigKeyUsageMonthlyBudgetUSD)
	}
	if o.SkillHubBaseURL != nil {
		values.SkillHubBaseURL = normalizeSkillHubBaseURL(*o.SkillHubBaseURL)
		overridden = append(overridden, instanceConfigKeySkillHubBaseURL)
	}
	if o.SkillHubTokenCipher != nil {
		// The override row wins over the env token even if it cannot be
		// decrypted (e.g. a rotated key): reporting the env token here would
		// claim a credential the server is not actually using.
		values.SkillHubTokenSet = false
		values.SkillHubTokenHint = ""
		if h.Secrets != nil {
			if sealed, err := base64.StdEncoding.DecodeString(*o.SkillHubTokenCipher); err == nil {
				if plaintext, err := h.Secrets.Open(sealed); err == nil {
					token := strings.TrimSpace(string(plaintext))
					values.SkillHubTokenSet = token != ""
					values.SkillHubTokenHint = tokenHint(token)
				}
			}
		}
		overridden = append(overridden, instanceConfigKeySkillHubToken)
	}

	return adminInstanceConfigResponse{Values: values, Env: env, Overridden: overridden}
}

func emptyIfNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// GetAdminInstanceConfig returns the effective values, the env defaults, and
// which keys are overridden. Super-admin only.
func (h *Handler) GetAdminInstanceConfig(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.instanceConfigResponse(r.Context()))
}

type updateAdminInstanceConfigRequest struct {
	AllowSignup               *bool     `json:"allow_signup"`
	AllowedEmails             *[]string `json:"allowed_emails"`
	AllowedEmailDomains       *[]string `json:"allowed_email_domains"`
	WorkspaceCreationDisabled *bool     `json:"workspace_creation_disabled"`
	UsageMonthlyBudgetUSD     *float64  `json:"usage_monthly_budget_usd"`
	// SkillHub: a nil base URL clears the override; a nil or empty token keeps
	// the stored token (the UI never receives it back to resend).
	SkillHubBaseURL    *string `json:"skillhub_base_url"`
	SkillHubToken      *string `json:"skillhub_token"`
	ClearSkillHubToken bool    `json:"clear_skillhub_token"`
}

// UpdateAdminInstanceConfig writes the override set.
//
//   - a field present and non-null sets an override
//   - a field null or omitted deletes that override, restoring the env default
//
// The whole set is replaced in one request so the UI can offer a single
// "reset to defaults" action that sends all four as null. Super-admin only.
func (h *Handler) UpdateAdminInstanceConfig(w http.ResponseWriter, r *http.Request) {
	actorID, ok := h.requireSuperAdmin(w, r)
	if !ok {
		return
	}

	var req updateAdminInstanceConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var updatedBy any
	if parsed, err := util.ParseUUID(actorID); err == nil {
		updatedBy = parsed
	}

	// Each setting is independent, so the four writes need no transaction: the
	// UI always sends the full set, and re-sending after a partial failure
	// converges on the same state.
	type fieldUpdate struct {
		key     string
		value   any
		present bool
	}
	boolUpdate := func(key string, v *bool) fieldUpdate {
		if v == nil {
			return fieldUpdate{key: key}
		}
		return fieldUpdate{key: key, value: *v, present: true}
	}
	listUpdate := func(key string, v *[]string, isDomain bool) fieldUpdate {
		if v == nil {
			return fieldUpdate{key: key}
		}
		return fieldUpdate{key: key, value: normalizeConfigList(*v, isDomain), present: true}
	}
	// A numeric override is cleared (not stored as 0) when omitted or
	// non-positive, so "no budget" and "inherit env default" converge.
	numberUpdate := func(key string, v *float64) fieldUpdate {
		if v == nil || *v <= 0 {
			return fieldUpdate{key: key}
		}
		return fieldUpdate{key: key, value: *v, present: true}
	}

	// Validate the registry URL before touching any row so a bad value cannot
	// leave the rest of the settings half-saved.
	var skillHubBaseUpdate *fieldUpdate
	if req.SkillHubBaseURL != nil {
		raw := strings.TrimSpace(*req.SkillHubBaseURL)
		if raw == "" {
			skillHubBaseUpdate = &fieldUpdate{key: instanceConfigKeySkillHubBaseURL}
		} else {
			normalized := normalizeSkillHubBaseURL(raw)
			if normalized == "" {
				writeError(w, http.StatusBadRequest, "skillhub_base_url must be an absolute http(s) URL")
				return
			}
			skillHubBaseUpdate = &fieldUpdate{key: instanceConfigKeySkillHubBaseURL, value: normalized, present: true}
		}
	}

	updates := []fieldUpdate{
		boolUpdate(instanceConfigKeyAllowSignup, req.AllowSignup),
		listUpdate(instanceConfigKeyAllowedEmails, req.AllowedEmails, false),
		listUpdate(instanceConfigKeyAllowedEmailDomains, req.AllowedEmailDomains, true),
		boolUpdate(instanceConfigKeyWorkspaceCreationDisabled, req.WorkspaceCreationDisabled),
		numberUpdate(instanceConfigKeyUsageMonthlyBudgetUSD, req.UsageMonthlyBudgetUSD),
	}
	if skillHubBaseUpdate != nil {
		updates = append(updates, *skillHubBaseUpdate)
	}

	// The token is write-only: an empty/absent field keeps the stored value, so
	// saving the base URL never silently wipes the credential. Clearing it is an
	// explicit flag.
	var skillHubTokenUpdate *fieldUpdate
	if req.SkillHubToken != nil && strings.TrimSpace(*req.SkillHubToken) != "" {
		if h.Secrets == nil {
			writeError(w, http.StatusUnprocessableEntity, "cannot store a SkillHub token: MULTICA_CREDENTIAL_SECRET_KEY is not configured on this instance")
			return
		}
		sealed, err := h.Secrets.Seal([]byte(strings.TrimSpace(*req.SkillHubToken)))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt the SkillHub token")
			return
		}
		skillHubTokenUpdate = &fieldUpdate{
			key:     instanceConfigKeySkillHubToken,
			value:   base64.StdEncoding.EncodeToString(sealed),
			present: true,
		}
	} else if req.ClearSkillHubToken {
		skillHubTokenUpdate = &fieldUpdate{key: instanceConfigKeySkillHubToken}
	}
	if skillHubTokenUpdate != nil {
		updates = append(updates, *skillHubTokenUpdate)
	}

	const upsertSQL = `INSERT INTO instance_config (key, value, updated_by, updated_at)
		 VALUES ($1, $2, $3, now())
		 ON CONFLICT (key) DO UPDATE
		 SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`

	fail := func() {
		writeError(w, http.StatusInternalServerError, "failed to update instance config")
	}
	for _, update := range updates {
		if !update.present {
			if _, err := h.DB.Exec(r.Context(), `DELETE FROM instance_config WHERE key = $1`, update.key); err != nil {
				fail()
				return
			}
			continue
		}
		raw, err := json.Marshal(update.value)
		if err != nil {
			fail()
			return
		}
		if _, err := h.DB.Exec(r.Context(), upsertSQL, update.key, raw, updatedBy); err != nil {
			fail()
			return
		}
	}

	writeJSON(w, http.StatusOK, h.instanceConfigResponse(r.Context()))
}

// normalizeConfigList trims, lowercases, drops empties, and de-duplicates while
// preserving order. For domains it also strips a leading "@" so "company.com"
// and "@company.com" cannot become two different allow-list entries.
func normalizeConfigList(values []string, isDomain bool) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		value := strings.ToLower(strings.TrimSpace(raw))
		if isDomain {
			value = strings.TrimPrefix(value, "@")
		}
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
