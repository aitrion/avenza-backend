package khata

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
)

// Customers changes shop customers' khata accounts (implemented by the
// customer service).
type Customers interface {
	Get(ctx context.Context, shopID, id bson.ObjectID) (customer.Customer, error)
	ApplyKhata(ctx context.Context, shopID, id bson.ObjectID, ch customer.KhataChange) (customer.Customer, error)
}

// Ledger posts entries: it changes the customer's balance and appends the
// entry with the resulting balanceAfter. Call Post inside a transaction
// (billing's bill and cancel transactions, the khata service's own), so
// the balance and the entry commit together.
type Ledger struct {
	repo      *Repository
	customers Customers
	now       func() time.Time
}

// NewLedger creates the ledger.
func NewLedger(repo *Repository, customers Customers) *Ledger {
	return &Ledger{repo: repo, customers: customers, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// Change returns the khata account change an entry makes.
func Change(e Entry) (customer.KhataChange, error) {
	a := e.AmountPaise
	switch {
	case e.Type == TypeDebit:
		return customer.KhataChange{BalanceDelta: a, DebitDelta: a}, nil
	case e.Type == TypePayment:
		return customer.KhataChange{BalanceDelta: -a, PaidDelta: a}, nil
	case e.Type == TypeReversal && e.ReversedType == TypeDebit:
		return customer.KhataChange{BalanceDelta: -a, DebitDelta: -a}, nil
	case e.Type == TypeReversal && e.ReversedType == TypePayment:
		return customer.KhataChange{BalanceDelta: a, PaidDelta: -a}, nil
	}
	return customer.KhataChange{}, fmt.Errorf("khata: cannot post %s entry (reverses %q)", e.Type, e.ReversedType)
}

// Post applies e to the customer's account and appends it. ID, CreatedAt,
// RequestID and BalanceAfterPaise are filled in. With requireBalance set,
// the change applies only while the balance is at least that much
// (customer.ErrInsufficientBalance otherwise). ErrAlreadyReversed when e
// reverses an entry that already has a reversal.
func (l *Ledger) Post(ctx context.Context, e Entry, requireBalance *int64) (Entry, error) {
	if e.AmountPaise <= 0 {
		return Entry{}, fmt.Errorf("khata: entry amount must be positive, got %d", e.AmountPaise)
	}
	ch, err := Change(e)
	if err != nil {
		return Entry{}, err
	}
	now := l.now()
	ch.RequireBalance = requireBalance
	ch.At = now
	c, err := l.customers.ApplyKhata(ctx, e.ShopID, e.ShopCustomerID, ch)
	if err != nil {
		return Entry{}, err
	}
	if e.ID.IsZero() {
		e.ID = bson.NewObjectID()
	}
	e.CreatedAt = now
	e.RequestID = reqctx.From(ctx).RequestID
	e.BalanceAfterPaise = c.Khata.BalancePaise
	if err := l.repo.Insert(ctx, e); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// NetAllocated sums, per bill, the khata payments allocated to it net of
// reversals (billing's paidAtBillPaise backfill uses it).
func (l *Ledger) NetAllocated(ctx context.Context, shopID bson.ObjectID, billIDs []bson.ObjectID) (map[bson.ObjectID]int64, error) {
	return l.repo.NetAllocated(ctx, shopID, billIDs)
}
