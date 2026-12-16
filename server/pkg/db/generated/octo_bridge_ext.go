package db

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

// UpsertOctoBridgeUserParams carries the Octo SSO identity projected into a
// Multica user row. Email is synthetic when Octo does not expose one, so
// repeated SSO logins resolve the same local user.
type UpsertOctoBridgeUserParams struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

const upsertOctoBridgeUser = `-- name: UpsertOctoBridgeUser :one
INSERT INTO "user" (name, email, onboarded_at)
VALUES ($1, $2, now())
ON CONFLICT (email) DO UPDATE SET
    name = EXCLUDED.name,
    onboarded_at = COALESCE("user".onboarded_at, now()),
    updated_at = now()
RETURNING id, name, email, avatar_url, created_at, updated_at,
          onboarded_at, onboarding_questionnaire, cloud_waitlist_email,
          cloud_waitlist_reason, starter_content_state, language,
          profile_description, timezone
`

// UpsertOctoBridgeUser creates or refreshes the Multica user for an Octo uid.
func (q *Queries) UpsertOctoBridgeUser(ctx context.Context, arg UpsertOctoBridgeUserParams) (User, error) {
	row := q.db.QueryRow(ctx, upsertOctoBridgeUser, arg.Name, arg.Email)
	var i User
	err := row.Scan(
		&i.ID,
		&i.Name,
		&i.Email,
		&i.AvatarUrl,
		&i.CreatedAt,
		&i.UpdatedAt,
		&i.OnboardedAt,
		&i.OnboardingQuestionnaire,
		&i.CloudWaitlistEmail,
		&i.CloudWaitlistReason,
		&i.StarterContentState,
		&i.Language,
		&i.ProfileDescription,
		&i.Timezone,
	)
	return i, err
}

// UpsertOctoBridgeWorkspaceParams carries one Octo Space projected into a
// Multica workspace. OctoSpaceID is stored in settings for later repair/audit
// without depending on the slug format.
type UpsertOctoBridgeWorkspaceParams struct {
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Description string `json:"description"`
	IssuePrefix string `json:"issue_prefix"`
	OctoSpaceID string `json:"octo_space_id"`
}

const upsertOctoBridgeWorkspace = `-- name: UpsertOctoBridgeWorkspace :one
INSERT INTO workspace (name, slug, description, settings, issue_prefix)
VALUES (
    $1, $2, $3,
    jsonb_build_object('octo_bridge', true, 'octo_space_id', $5::text),
    $4
)
ON CONFLICT (slug) DO UPDATE SET
    name = EXCLUDED.name,
    description = EXCLUDED.description,
    -- jsonb_build_object is polymorphic, so the Octo Space parameter must be cast to text.
    settings = workspace.settings || jsonb_build_object('octo_bridge', true, 'octo_space_id', $5::text),
    updated_at = now()
RETURNING id, name, slug, description, settings, created_at, updated_at,
          context, repos, issue_prefix, issue_counter, avatar_url
`

// UpsertOctoBridgeWorkspace creates or refreshes the workspace for an Octo Space.
func (q *Queries) UpsertOctoBridgeWorkspace(ctx context.Context, arg UpsertOctoBridgeWorkspaceParams) (Workspace, error) {
	row := q.db.QueryRow(ctx, upsertOctoBridgeWorkspace, arg.Name, arg.Slug, arg.Description, arg.IssuePrefix, arg.OctoSpaceID)
	var i Workspace
	err := row.Scan(
		&i.ID,
		&i.Name,
		&i.Slug,
		&i.Description,
		&i.Settings,
		&i.CreatedAt,
		&i.UpdatedAt,
		&i.Context,
		&i.Repos,
		&i.IssuePrefix,
		&i.IssueCounter,
		&i.AvatarUrl,
	)
	return i, err
}

// UpsertOctoBridgeMemberParams links the projected Octo user to the projected
// workspace. Octo-bridged workspaces use Octo as the authority, so role is
// refreshed on every verified login.
type UpsertOctoBridgeMemberParams struct {
	WorkspaceID pgtype.UUID `json:"workspace_id"`
	UserID      pgtype.UUID `json:"user_id"`
	Role        string      `json:"role"`
}

const upsertOctoBridgeMember = `-- name: UpsertOctoBridgeMember :one
INSERT INTO member (workspace_id, user_id, role)
VALUES ($1, $2, $3)
ON CONFLICT (workspace_id, user_id) DO UPDATE SET
    role = EXCLUDED.role
RETURNING id, workspace_id, user_id, role, created_at
`

// UpsertOctoBridgeMember creates or refreshes the Multica membership.
func (q *Queries) UpsertOctoBridgeMember(ctx context.Context, arg UpsertOctoBridgeMemberParams) (Member, error) {
	row := q.db.QueryRow(ctx, upsertOctoBridgeMember, arg.WorkspaceID, arg.UserID, arg.Role)
	var i Member
	err := row.Scan(
		&i.ID,
		&i.WorkspaceID,
		&i.UserID,
		&i.Role,
		&i.CreatedAt,
	)
	return i, err
}

// UpsertOctoSSOUserBindingParams stores the Octo uid that belongs to a Multica
// member in a workspace. This is SSO identity, not a Bot channel installation
// binding.
type UpsertOctoSSOUserBindingParams struct {
	WorkspaceID   pgtype.UUID `json:"workspace_id"`
	MulticaUserID pgtype.UUID `json:"multica_user_id"`
	OctoUID       string      `json:"octo_uid"`
	OctoSpaceID   string      `json:"octo_space_id"`
}

const upsertOctoSSOUserBinding = `-- name: UpsertOctoSSOUserBinding :exec
INSERT INTO octo_sso_user_binding (
    workspace_id, multica_user_id, octo_uid, octo_space_id
) VALUES (
    $1, $2, $3, $4
)
ON CONFLICT (workspace_id, multica_user_id) DO UPDATE SET
    octo_uid = EXCLUDED.octo_uid,
    octo_space_id = EXCLUDED.octo_space_id,
    updated_at = now()
`

// UpsertOctoSSOUserBinding records the Octo uid for member-list rendering.
func (q *Queries) UpsertOctoSSOUserBinding(ctx context.Context, arg UpsertOctoSSOUserBindingParams) error {
	_, err := q.db.Exec(ctx, upsertOctoSSOUserBinding, arg.WorkspaceID, arg.MulticaUserID, arg.OctoUID, arg.OctoSpaceID)
	return err
}

const listMembersWithUserAndOctoUID = `-- name: ListMembersWithUserAndOctoUID :many
SELECT m.id, m.workspace_id, m.user_id, m.role, m.created_at,
       u.name AS user_name, u.email AS user_email, u.avatar_url AS user_avatar_url,
       b.octo_uid AS octo_uid
FROM member m
JOIN "user" u ON u.id = m.user_id
LEFT JOIN octo_sso_user_binding b
       ON b.workspace_id = m.workspace_id
      AND b.multica_user_id = m.user_id
WHERE m.workspace_id = $1
ORDER BY m.created_at ASC
`

// ListMembersWithUserAndOctoUIDRow is the member list shape with SSO identity.
type ListMembersWithUserAndOctoUIDRow struct {
	ID            pgtype.UUID        `json:"id"`
	WorkspaceID   pgtype.UUID        `json:"workspace_id"`
	UserID        pgtype.UUID        `json:"user_id"`
	Role          string             `json:"role"`
	CreatedAt     pgtype.Timestamptz `json:"created_at"`
	UserName      string             `json:"user_name"`
	UserEmail     string             `json:"user_email"`
	UserAvatarUrl pgtype.Text        `json:"user_avatar_url"`
	OctoUID       pgtype.Text        `json:"octo_uid"`
}

// ListMembersWithUserAndOctoUID returns members plus their Octo uid when the
// workspace is entered through Octo SSO.
func (q *Queries) ListMembersWithUserAndOctoUID(ctx context.Context, workspaceID pgtype.UUID) ([]ListMembersWithUserAndOctoUIDRow, error) {
	rows, err := q.db.Query(ctx, listMembersWithUserAndOctoUID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ListMembersWithUserAndOctoUIDRow{}
	for rows.Next() {
		var i ListMembersWithUserAndOctoUIDRow
		if err := rows.Scan(
			&i.ID,
			&i.WorkspaceID,
			&i.UserID,
			&i.Role,
			&i.CreatedAt,
			&i.UserName,
			&i.UserEmail,
			&i.UserAvatarUrl,
			&i.OctoUID,
		); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
