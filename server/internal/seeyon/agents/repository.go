package agents

import "context"

// Repository keeps HTTP validation testable without a live database or runtime.
type Repository interface {
	CreateOperation(context.Context, Operation) (Operation, bool, error)
	Operation(context.Context, string) (Operation, error)
	Operations(context.Context, Actor) ([]Operation, error)
	UpdateOperation(context.Context, Operation, ...string) error
	CompletionGuard(context.Context, string) (func(), error)
	ReconcileOperation(context.Context, Operation) (Operation, error)
	AttachTask(context.Context, string, string, int) error
	StoreSecret(context.Context, string, int, []byte) error
	LoadSecret(context.Context, string, int) ([]byte, error)
	ClearSecret(context.Context, string, int) error
	Installations(context.Context, Actor) ([]Installation, error)
	List(context.Context, Actor, CatalogFilter) ([]Listing, error)
	ListRoles(context.Context, Actor) ([]string, error)
	UpdateRole(context.Context, Actor, string, string) error
	Release(context.Context, string, string, string) ([]byte, string, string, error)
	Publish(context.Context, Operation, Package) (string, error)
	Withdraw(context.Context, string, Actor) error
}

type Sealer interface {
	Seal([]byte) ([]byte, error)
	Open([]byte) ([]byte, error)
}

type CatalogFilter struct {
	Search, Role, Author, BeforeTime, BeforeID string
	Mine                                       bool
}
