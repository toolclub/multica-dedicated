package agents

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// authorizeUpdate binds an explicit capability upgrade to the recipient's
// existing installation. Publisher permissions and machine paths are not copied.
func (p *PlatformHost) authorizeUpdate(ctx context.Context, a Actor, s Selection) (Operation, error) {
	row, err := p.Queries.SeeyonPlazaUpdateGetInstallation(ctx, s.TargetAgentID)
	if err != nil {
		return Operation{}, translateStoreError(err)
	}
	if row.IOwnerID != a.UserID || row.IWorkspaceID != s.WorkspaceID || row.IRuntimeID != s.RuntimeID || row.LocalRoot != s.Root || row.RListingID != s.ListingID || s.InstallMode == "new" {
		return Operation{}, problem(409, "installation_binding_mismatch")
	}
	old, err := p.Store.Operation(ctx, row.IOperationID)
	if err != nil {
		return old, err
	}
	id, err := parseID(s.TargetAgentID)
	if err != nil {
		return old, err
	}
	agent, err := p.Queries.GetAgent(ctx, id)
	if err != nil {
		return old, translateStoreError(err)
	}
	if agent.ArchivedAt.Valid || util.UUIDToString(agent.RuntimeID) != row.IRuntimeID || util.UUIDToString(agent.OwnerID) != row.IOwnerID {
		return old, problem(409, "installation_binding_mismatch")
	}
	pack, err := p.previousPackage(ctx, s.WorkspaceID, row.RListingID, row.IReleaseID)
	if err != nil {
		return old, err
	}
	if !unchangedAgentCapability(agent, old, pack) {
		return old, problem(409, "agent_customization_conflict")
	}
	return old, nil
}

func (p *PlatformHost) previousPackage(ctx context.Context, workspace, listing, release string) (Package, error) {
	var pack Package
	raw, _, _, err := p.Store.Release(ctx, workspace, listing, release)
	if err != nil {
		return pack, err
	}
	err = json.Unmarshal(raw, &pack)
	return pack, err
}

func unchangedAgentCapability(agent db.Agent, op Operation, pack Package) bool {
	var starters []Starter
	if err := json.Unmarshal(agent.ConversationStarters, &starters); err != nil {
		return false
	}
	if len(starters) == 0 && len(pack.Agent.ConversationStarters) == 0 {
		starters = nil
		pack.Agent.ConversationStarters = nil
	}
	return agent.Instructions == InstalledInstructions(op, pack) && agent.Description == pack.Agent.Description && reflect.DeepEqual(starters, pack.Agent.ConversationStarters)
}

func (p *PlatformHost) updateInstalledAgent(ctx context.Context, tx pgx.Tx, op Operation, pack Package, starters []byte) (db.Agent, error) {
	id, err := parseID(op.Selection.TargetAgentID)
	if err != nil {
		return db.Agent{}, err
	}
	q := p.Queries.WithTx(tx)
	previous, err := q.SeeyonPlazaUpdateLockInstallation(ctx, db.SeeyonPlazaUpdateLockInstallationParams{AgentID: op.Selection.TargetAgentID, OwnerID: op.OwnerID})
	if err != nil {
		return db.Agent{}, translateStoreError(err)
	}
	if previous != op.Context.PreviousOperationID {
		return db.Agent{}, problem(409, "installation_changed")
	}
	if _, err = q.SeeyonPlazaUpdateLockAgent(ctx, db.SeeyonPlazaUpdateLockAgentParams{ID: op.Selection.TargetAgentID, OwnerID: op.OwnerID}); err != nil {
		return db.Agent{}, translateStoreError(err)
	}
	current, err := q.GetAgent(ctx, id)
	if err != nil {
		return current, err
	}
	old, err := p.Store.Operation(ctx, previous)
	if err != nil {
		return current, err
	}
	oldPack, err := p.previousPackage(ctx, op.WorkspaceID, op.Selection.ListingID, op.Context.PreviousReleaseID)
	if err != nil {
		return current, err
	}
	if current.ArchivedAt.Valid || util.UUIDToString(current.RuntimeID) != op.Selection.RuntimeID || util.UUIDToString(current.WorkspaceID) != op.WorkspaceID || util.UUIDToString(current.OwnerID) != op.OwnerID {
		return current, problem(409, "installation_binding_mismatch")
	}
	if !unchangedAgentCapability(current, old, oldPack) {
		return current, problem(409, "agent_customization_conflict")
	}
	err = q.SeeyonPlazaUpdateAgentCapability(ctx, db.SeeyonPlazaUpdateAgentCapabilityParams{ID: op.Selection.TargetAgentID, Description: pack.Agent.Description, Instructions: InstalledInstructions(op, pack), ConversationStarters: starters})
	if err != nil {
		return current, translateStoreError(err)
	}
	return q.GetAgent(ctx, id)
}
