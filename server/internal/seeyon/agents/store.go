package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type Store struct{ Pool *pgxpool.Pool }

func NewID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

func translateStoreError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(http.StatusNotFound, "not_found")
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return problem(http.StatusConflict, "name_conflict")
	}
	return err
}

func (s *Store) CreateOperation(ctx context.Context, op Operation) (Operation, bool, error) {
	data, err := json.Marshal(op)
	if err != nil {
		return Operation{}, false, err
	}
	row, err := db.New(s.Pool).SeeyonPlazaStoreCreateOperation(ctx, db.SeeyonPlazaStoreCreateOperationParams{
		ID: op.ID, OwnerID: op.OwnerID, WorkspaceID: op.WorkspaceID, RequestKey: op.Selection.RequestKey,
		Kind: op.Kind, State: op.State, Data: data,
	})
	if err != nil {
		return Operation{}, false, translateStoreError(err)
	}
	var result Operation
	if err = json.Unmarshal(row.Data, &result); err != nil {
		return Operation{}, false, err
	}
	result.ID = row.ID
	result.State = row.State
	result.CreatedAt = row.CreatedAt.Time
	result.UpdatedAt = row.UpdatedAt.Time
	if err = recordConversation(ctx, s.Pool, result); err != nil {
		return Operation{}, false, err
	}
	return result, row.ID == op.ID, nil
}

func (s *Store) Operation(ctx context.Context, id string) (Operation, error) {
	row, err := db.New(s.Pool).SeeyonPlazaStoreGetOperation(ctx, id)
	if err != nil {
		return Operation{}, translateStoreError(err)
	}
	var op Operation
	if err = json.Unmarshal(row.Data, &op); err != nil {
		return op, err
	}
	op.State = row.State
	op.CreatedAt = row.CreatedAt.Time
	op.UpdatedAt = row.UpdatedAt.Time
	return op, nil
}

// UpdateOperation is a compare-and-set transition; delayed task callbacks never
// overwrite an already published or installed operation.
func (s *Store) UpdateOperation(ctx context.Context, op Operation, allowed ...string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = updateOperationTx(ctx, tx, op, allowed...); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func updateOperationTx(ctx context.Context, tx pgx.Tx, op Operation, allowed ...string) error {
	data, err := json.Marshal(op)
	if err != nil {
		return err
	}
	retryTransition := false
	expectedAttempt := op.Attempt
	if op.State == "pending" {
		for _, state := range allowed {
			if state == "failed" || state == "cancelled" {
				retryTransition = true
				expectedAttempt = op.Attempt - 1
				break
			}
		}
	}
	result, err := db.New(tx).SeeyonPlazaStoreUpdateOperation(ctx, db.SeeyonPlazaStoreUpdateOperationParams{
		ID: op.ID, State: op.State, Data: data, AllowedStates: allowed, ExpectedAttempt: int64(expectedAttempt),
		TaskID: op.TaskID, RetryTransition: retryTransition, SessionID: op.SessionID,
	})
	if err != nil {
		return err
	}
	if result != 1 {
		return problem(http.StatusConflict, "operation_state_changed")
	}
	if err = recordConversation(ctx, tx, op); err != nil {
		return err
	}
	return nil
}

// CompletionGuard protects an admitted completion from observation-driven failure.
// A dedicated short-lived connection avoids nested pool acquisition deadlocks;
// running heartbeats do not acquire this guard.
func (s *Store) CompletionGuard(ctx context.Context, id string) (func(), error) {
	conn, err := pgx.ConnectConfig(ctx, s.Pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, err
	}
	release := func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}
	tx, err := conn.Begin(ctx)
	if err == nil {
		err = db.New(tx).SeeyonPlazaStoreLockCompletion(ctx, id)
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *Store) ReconcileOperation(ctx context.Context, op Operation) (Operation, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Operation{}, err
	}
	defer tx.Rollback(ctx)
	acquired, err := db.New(tx).SeeyonPlazaStoreTryLockCompletion(ctx, op.ID)
	if err != nil {
		return Operation{}, err
	}
	if acquired {
		err = updateOperationTx(ctx, tx, op, "pending", "running")
		var api *APIError
		if err != nil && !(errors.As(err, &api) && api.Code == "operation_state_changed") {
			return Operation{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return Operation{}, err
	}
	return s.Operation(ctx, op.ID)
}

func (s *Store) List(ctx context.Context, actor Actor, filter CatalogFilter) ([]Listing, error) {
	rows, err := db.New(s.Pool).SeeyonPlazaStoreListListings(ctx, db.SeeyonPlazaStoreListListingsParams{
		WorkspaceID: actor.WorkspaceID, Search: filter.Search, Role: filter.Role, Author: filter.Author, CursorTime: filter.BeforeTime, CursorID: filter.BeforeID, Mine: filter.Mine, OwnerID: actor.UserID,
	})
	if err != nil {
		return nil, err
	}
	result := make([]Listing, 0, len(rows))
	for _, row := range rows {
		item := Listing{ID: row.LID, OwnerID: row.LOwnerID, Author: row.Author, Name: row.Name,
			Description: row.Description, Role: normalizeRole(row.Role), ProductLine: row.ProductLine,
			ReleaseID: row.ReleaseID, Version: int(row.Version), SHA256: row.PackageSha256, FileCount: int(row.FileCount),
			CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time}
		if err = json.Unmarshal(row.Requirements, &item.Requirements); err != nil {
			return nil, err
		}
		item.CanManage = item.OwnerID == actor.UserID
		item.CanPublish = item.CanManage
		item.CanWithdraw = item.CanManage || actor.WorkspaceAdmin
		result = append(result, item)
	}
	return result, nil
}

func (s *Store) ListRoles(ctx context.Context, actor Actor) ([]string, error) {
	return db.New(s.Pool).SeeyonPlazaStoreListCustomRoles(ctx, actor.WorkspaceID)
}

func (s *Store) UpdateRole(ctx context.Context, actor Actor, id, role string) error {
	affected, err := db.New(s.Pool).SeeyonPlazaStoreUpdateRole(ctx, db.SeeyonPlazaStoreUpdateRoleParams{
		ID: id, WorkspaceID: actor.WorkspaceID, OwnerID: actor.UserID, Role: role,
	})
	if err != nil {
		return err
	}
	if affected != 1 {
		return problem(http.StatusNotFound, "not_found")
	}
	return nil
}

func (s *Store) Release(ctx context.Context, workspaceID, listingID, releaseID string) ([]byte, string, string, error) {
	row, err := db.New(s.Pool).SeeyonPlazaStoreGetRelease(ctx, db.SeeyonPlazaStoreGetReleaseParams{
		ListingID: listingID, ReleaseID: releaseID, WorkspaceID: workspaceID,
	})
	return row.PackageContent, row.PackageSha256, row.RID, translateStoreError(err)
}

func (s *Store) Publish(ctx context.Context, op Operation, p Package) (string, error) {
	var localEntries, portable []File
	for _, f := range p.Files {
		if localExperiencePath.MatchString(f.Path) {
			localEntries = append(localEntries, f)
		} else {
			portable = append(portable, f)
		}
	}
	if len(localEntries) > 0 {
		if op.Selection.MemoryMode != "entries" {
			return "", problem(400, "invalid_memory_mode")
		}
		// Store callers also enforce the review path and its combined package budget.
		if _, _, err := EncodePackage(p); err != nil {
			return "", err
		}
		p.Files = portable
	}
	data, sha, err := EncodePackage(p)
	if err != nil {
		return "", err
	}
	name, key, err := NormalizeName(op.Selection.Name)
	if err != nil {
		return "", err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	// Workspace -> operation -> listing, matching the host delete lock order.
	if _, err = q.SeeyonPlazaStoreLockWorkspaceForPublish(ctx, op.WorkspaceID); err != nil {
		return "", translateStoreError(err)
	}
	locked, err := q.SeeyonPlazaStoreLockPublication(ctx, db.SeeyonPlazaStoreLockPublicationParams{
		ID: op.ID, OwnerID: op.OwnerID, WorkspaceID: op.WorkspaceID,
	})
	if err != nil {
		return "", translateStoreError(err)
	}
	if locked.State == "published" {
		var previous Operation
		if err = json.Unmarshal(locked.Data, &previous); err != nil {
			return "", err
		}
		return previous.ReleaseID, nil
	}
	if locked.State != "awaiting_review" {
		return "", problem(http.StatusConflict, "operation_not_ready")
	}
	listingID := op.Selection.ListingID
	var version int32
	if listingID == "" {
		listingID = NewID()
		err = q.SeeyonPlazaStoreCreateListing(ctx, db.SeeyonPlazaStoreCreateListingParams{
			ID: listingID, OwnerID: op.OwnerID, WorkspaceID: op.WorkspaceID, SourceID: op.Selection.SourceID,
			Author: op.Context.OwnerName, Name: name, NameKey: key, Description: p.Agent.Description,
			Role: op.Selection.Role, ProductLine: p.Requirements.ProductLine,
		})
	} else {
		version, err = q.SeeyonPlazaStoreLockListingVersion(ctx, db.SeeyonPlazaStoreLockListingVersionParams{
			ID: listingID, OwnerID: op.OwnerID, WorkspaceID: op.WorkspaceID,
		})
	}
	if err != nil {
		return "", translateStoreError(err)
	}
	if op.Selection.MemoryEntries != nil {
		if err = publishSelectedMemories(ctx, q, Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID}, listingID, op.Selection.SourceID, *op.Selection.MemoryEntries, localEntries); err != nil {
			return "", err
		}
	}
	if op.Selection.MemoryMode == "entries" {
		actor := Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID}
		if op.Selection.MemoryEntries == nil {
			if err = uploadGuard(ctx, q, actor, op.Selection.SourceID); err != nil {
				return "", err
			}
		}
		if err = publishWorkspaceMemories(ctx, q, actor, listingID, localEntries); err != nil {
			return "", err
		}
	}
	if err = checkPublishedMemoryBudget(ctx, q, Actor{UserID: op.OwnerID, WorkspaceID: op.WorkspaceID}, listingID, p); err != nil {
		return "", err
	}
	releaseID := NewID()
	requirements, err := json.Marshal(p.Requirements)
	if err != nil {
		return "", err
	}
	nextVersion := int64(version) + 1
	err = q.SeeyonPlazaStoreCreateRelease(ctx, db.SeeyonPlazaStoreCreateReleaseParams{
		ID: releaseID, ListingID: listingID, Version: nextVersion, PackageSha256: sha,
		PackageContent: data, Requirements: requirements, FileCount: int32(len(p.Files)),
	})
	if err != nil {
		return "", translateStoreError(err)
	}
	err = q.SeeyonPlazaStorePublishListing(ctx, db.SeeyonPlazaStorePublishListingParams{
		ID: listingID, OwnerID: op.OwnerID, Name: name, NameKey: key, Description: p.Agent.Description,
		Role: op.Selection.Role, ProductLine: p.Requirements.ProductLine, ReleaseID: releaseID, Version: nextVersion,
	})
	if err != nil {
		return "", translateStoreError(err)
	}
	op.State = "published"
	op.ReleaseID = releaseID
	op.Selection.ListingID = listingID
	op.Draft = nil
	body, err := json.Marshal(op)
	if err != nil {
		return "", err
	}
	err = q.SeeyonPlazaStorePublishOperation(ctx, db.SeeyonPlazaStorePublishOperationParams{ID: op.ID, State: op.State, Data: body})
	if err != nil {
		return "", err
	}
	return releaseID, tx.Commit(ctx)
}

func (s *Store) Withdraw(ctx context.Context, id string, actor Actor) error {
	affected, err := db.New(s.Pool).SeeyonPlazaStoreWithdrawListing(ctx, db.SeeyonPlazaStoreWithdrawListingParams{
		ID: id, WorkspaceID: actor.WorkspaceID, OwnerID: actor.UserID, WorkspaceAdmin: actor.WorkspaceAdmin,
	})
	if err != nil {
		return err
	}
	if affected != 1 {
		return problem(http.StatusNotFound, "not_found")
	}
	return nil
}

func (s *Store) Binding(ctx context.Context, agentID string) (*Binding, error) {
	return installationBinding(ctx, db.New(s.Pool), agentID)
}
func installationBinding(ctx context.Context, q *db.Queries, agentID string) (*Binding, error) {
	row, err := q.SeeyonPlazaStoreGetBinding(ctx, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &Binding{AgentID: row.IAgentID, OwnerID: row.IOwnerID, WorkspaceID: row.IWorkspaceID,
		RuntimeID: row.IRuntimeID, DaemonID: row.DaemonID, LocalRoot: row.LocalRoot, ProjectID: row.ProjectID,
		MemoryReaderSHA256: row.MemoryReaderSha256}, err
}

func CleanupWorkspace(ctx context.Context, tx pgx.Tx, workspaceID string) error {
	q := db.New(tx)
	// The host already holds this lock. Also enforce the protocol for direct callers.
	if _, err := q.SeeyonPlazaStoreLockWorkspaceForCleanup(ctx, workspaceID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := q.SeeyonMemoryCleanupEvents(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonMemoryCleanupWorkspace(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonMemoryCleanupDeliveries(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonUploadForgetWorkspace(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonExtractionForgetWorkspace(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonDeleteWorkspaceLinks(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonWorkspaceFileDeleteWorkspace(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonPlazaStoreDeleteConversationMessages(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonPlazaStoreDeleteConversations(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonPlazaStoreDeleteInstallations(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonPlazaStoreDeleteOperations(ctx, workspaceID); err != nil {
		return err
	}
	if err := q.SeeyonPlazaStoreDeleteReleases(ctx, workspaceID); err != nil {
		return err
	}
	return q.SeeyonPlazaStoreDeleteListings(ctx, workspaceID)
}

func (s *Store) Operations(ctx context.Context, actor Actor) ([]Operation, error) {
	rows, err := db.New(s.Pool).SeeyonPlazaStoreListOperations(ctx, db.SeeyonPlazaStoreListOperationsParams{OwnerID: actor.UserID, WorkspaceID: actor.WorkspaceID})
	if err != nil {
		return nil, err
	}
	result := make([]Operation, 0, len(rows))
	for _, row := range rows {
		var stored Operation
		if err = json.Unmarshal(row.Data, &stored); err != nil {
			return nil, err
		}
		stored.State = row.State
		stored.CreatedAt = row.CreatedAt.Time
		stored.UpdatedAt = row.UpdatedAt.Time
		// Private drafts remain available through the owner-only detail endpoint.
		stored.Draft = nil
		stored.Receipt = nil
		stored.Context.PlatformFiles = nil
		stored.Context.Blueprint = Blueprint{}
		result = append(result, stored)
	}
	return result, nil
}

func (s *Store) AttachTask(ctx context.Context, id, taskID string, attempt int) error {
	affected, err := db.New(s.Pool).SeeyonPlazaStoreAttachTask(ctx, db.SeeyonPlazaStoreAttachTaskParams{ID: id, TaskID: taskID, Attempt: int64(attempt)})
	if err != nil {
		return err
	}
	if affected != 1 {
		return problem(409, "operation_state_changed")
	}
	op, err := s.Operation(ctx, id)
	if err != nil {
		return err
	}
	return recordConversation(ctx, s.Pool, op)
}

func (s *Store) StoreSecret(ctx context.Context, id string, attempt int, sealed []byte) error {
	affected, err := db.New(s.Pool).SeeyonPlazaStoreSaveSecret(ctx, db.SeeyonPlazaStoreSaveSecretParams{ID: id, Ciphertext: sealed, Attempt: int64(attempt)})
	if err != nil {
		return err
	}
	if affected != 1 {
		return problem(409, "operation_state_changed")
	}
	return nil
}
func (s *Store) LoadSecret(ctx context.Context, id string, attempt int) ([]byte, error) {
	// Expired ciphertext is discarded before access, including abandoned jobs.
	q := db.New(s.Pool)
	if err := q.SeeyonPlazaStoreExpireSecrets(ctx); err != nil {
		return nil, err
	}
	raw, err := q.SeeyonPlazaStoreLoadSecret(ctx, db.SeeyonPlazaStoreLoadSecretParams{ID: id, Attempt: int64(attempt)})
	return raw, translateStoreError(err)
}
func (s *Store) ClearSecret(ctx context.Context, id string, attempt int) error {
	affected, err := db.New(s.Pool).SeeyonPlazaStoreClearSecret(ctx, db.SeeyonPlazaStoreClearSecretParams{ID: id, Attempt: int64(attempt)})
	if err != nil {
		return err
	}
	if affected != 1 {
		return problem(409, "operation_state_changed")
	}
	return nil
}

func (s *Service) CleanupWorkspace(ctx context.Context, tx pgx.Tx, workspaceID string) error {
	if err := CleanupWorkspace(ctx, tx, workspaceID); err != nil {
		return err
	}
	return CleanupBootstrapWorkspace(ctx, tx, workspaceID)
}

func (s *Store) Installations(ctx context.Context, actor Actor) ([]Installation, error) {
	rows, err := db.New(s.Pool).SeeyonPlazaStoreListInstallations(ctx, db.SeeyonPlazaStoreListInstallationsParams{OwnerID: actor.UserID, WorkspaceID: actor.WorkspaceID})
	if err != nil {
		return nil, err
	}
	items := make([]Installation, 0, len(rows))
	for _, row := range rows {
		items = append(items, Installation{AgentID: row.IAgentID, Name: row.Name, WorkspaceID: row.IWorkspaceID, RuntimeID: row.IRuntimeID,
			LocalRoot: row.LocalRoot, ListingID: row.RListingID, ReleaseID: row.IReleaseID, OperationID: row.IOperationID,
			Version: int(row.Version), ProductLine: row.ProductLine, PackageSHA256: row.PackageSha256})
	}
	return items, nil
}
