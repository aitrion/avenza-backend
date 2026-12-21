// Package khata owns the khata_entries collection: each shop's
// append-only credit ledger per shop customer (decision D11). Debits come
// from bill dues (billing posts them inside the bill transaction) or
// manual credit sales; payments are allocated to a bill or to the oldest
// unpaid bills first; mistakes are corrected with reversal entries, never
// by editing or deleting. The running balance lives on the shop customer
// (internal/customer) and changes in the same transaction as each entry.
package khata

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "khata_entries"

// EntryType is the kind of ledger entry. Never rename one.
type EntryType string

// Entry types.
const (
	TypeDebit    EntryType = "debit"    // customer owes more (bill due or manual credit sale)
	TypePayment  EntryType = "payment"  // customer paid
	TypeReversal EntryType = "reversal" // undoes a debit or a payment
)

// Payment methods (the same set as bill payments).
const (
	MethodCash  = "cash"
	MethodUPI   = "upi"
	MethodCard  = "card"
	MethodOther = "other"
)

// ValidMethod reports whether m is a payment method.
func ValidMethod(m string) bool {
	switch m {
	case MethodCash, MethodUPI, MethodCard, MethodOther:
		return true
	}
	return false
}

// Actor is who recorded an entry (snapshot).
type Actor struct {
	UserID bson.ObjectID `bson:"userId"`
	Name   string        `bson:"name"`
}

// Allocation is the part of a payment applied to one bill's due.
type Allocation struct {
	BillID        bson.ObjectID `bson:"billId"`
	InvoiceNumber string        `bson:"invoiceNumber"`
	AmountPaise   int64         `bson:"amountPaise"`
}

// Entry is the khata_entries document. Entries are never updated or deleted.
type Entry struct {
	ID             bson.ObjectID `bson:"_id"`
	ShopID         bson.ObjectID `bson:"shopId"`
	ShopCustomerID bson.ObjectID `bson:"shopCustomerId"`
	Type           EntryType     `bson:"type"`
	AmountPaise    int64         `bson:"amountPaise"` // always > 0; the type gives the direction
	Method         string        `bson:"method,omitempty"`
	// BillID is the bill a debit came from, the single bill a payment was
	// allocated to, or the cancelled bill a reversal belongs to.
	BillID        *bson.ObjectID `bson:"billId,omitempty"`
	InvoiceNumber string         `bson:"invoiceNumber,omitempty"`
	Allocations   []Allocation   `bson:"allocations,omitempty"`
	Note          string         `bson:"note,omitempty"`
	EntryDate     string         `bson:"entryDate"` // YYYY-MM-DD, Asia/Kolkata
	CreatedBy     Actor          `bson:"createdBy"`
	// BalanceAfterPaise is the customer's balance after this entry.
	BalanceAfterPaise int64 `bson:"balanceAfterPaise"`
	// ReversedEntryID and ReversedType identify what a reversal undoes.
	ReversedEntryID *bson.ObjectID `bson:"reversedEntryId,omitempty"`
	ReversedType    EntryType      `bson:"reversedType,omitempty"`
	RequestID       string         `bson:"requestId,omitempty"`
	CreatedAt       time.Time      `bson:"createdAt"`
}

// IsBillDebit reports whether e is the debit a bill's due created (it is
// reversed only by cancelling the bill).
func (e Entry) IsBillDebit() bool { return e.Type == TypeDebit && e.BillID != nil }

// Due is an unpaid bill as the allocation logic sees it.
type Due struct {
	BillID        bson.ObjectID
	InvoiceNumber string
	DuePaise      int64
}

// Errors returned by this module.
var (
	ErrEntryNotFound = errors.New("khata: entry not found")
	// ErrNotReversible: only manual debits and payments can be reversed,
	// each once, and a payment allocated to a cancelled bill cannot be.
	ErrNotReversible = errors.New("khata: entry cannot be reversed")
	// ErrAlreadyReversed: the entry already has a reversal.
	ErrAlreadyReversed = errors.New("khata: entry already reversed")
	// ErrExceedsBalance: a payment is larger than what the customer owes
	// (or than the due of the bill it is allocated to).
	ErrExceedsBalance = errors.New("khata: amount exceeds balance")
	// ErrBillNotFound: the bill to allocate to is not one of this customer's bills.
	ErrBillNotFound = errors.New("khata: bill not found")
	// ErrBillNotOpen: the bill is cancelled or has nothing due.
	ErrBillNotOpen = errors.New("khata: bill not open")
)

// MaxAmountPaise bounds a single entry (₹1 crore).
const MaxAmountPaise int64 = 1_000_000_000
