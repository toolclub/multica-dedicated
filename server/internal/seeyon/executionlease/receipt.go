package executionlease

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

var ErrReceiptDispatch = errors.New("execution receipt no longer matches the dispatch")

const (
	ReceiptRuntimeHeader  = "X-Multica-Receipt-Runtime"
	ReceiptDispatchHeader = "X-Multica-Receipt-Dispatch"
	ReceiptEpochHeader    = "X-Multica-Receipt-Epoch"
)

// Receipt identifies an already-authorized dispatch; it never grants access.
// Only the HTTP boundary may attach one after authenticating the owning daemon.
type Receipt struct {
	RuntimeID     pgtype.UUID
	DispatchedAt  time.Time
	Epoch         pgtype.UUID
	StopConfirmed bool
}

type receiptKey struct{}

func WithReceipt(ctx context.Context, receipt Receipt) context.Context {
	return context.WithValue(ctx, receiptKey{}, receipt)
}

func ReceiptFromContext(ctx context.Context) (Receipt, bool) {
	r, ok := ctx.Value(receiptKey{}).(Receipt)
	return r, ok
}
