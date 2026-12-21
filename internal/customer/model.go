// Package customer owns the shop_customers collection: a shop's own
// customer records (name, phone, contact, purchase stats and khata
// balance). Bills (internal/billing) and the khata ledger
// (internal/khata) update stats and balances through Service, inside
// their transactions. A record is linked to a registered user whose
// verified account has the same E.164 phone (decision D12).
package customer

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "shop_customers"

// Stats are a customer's purchase totals (completed bills only).
type Stats struct {
	BillCount        int64      `bson:"billCount"`
	TotalBilledPaise int64      `bson:"totalBilledPaise"`
	LastPurchaseAt   *time.Time `bson:"lastPurchaseAt,omitempty"`
}

// Khata is a customer's running khata account. BalancePaise =
// TotalDebitPaise - TotalPaidPaise; > 0 means the customer owes the shop.
type Khata struct {
	BalancePaise    int64      `bson:"balancePaise"`
	TotalDebitPaise int64      `bson:"totalDebitPaise"`
	TotalPaidPaise  int64      `bson:"totalPaidPaise"`
	LastEntryAt     *time.Time `bson:"lastEntryAt,omitempty"`
}

// Customer is the shop_customers document.
type Customer struct {
	ID        bson.ObjectID  `bson:"_id"`
	ShopID    bson.ObjectID  `bson:"shopId"`
	UserID    *bson.ObjectID `bson:"userId,omitempty"`
	Name      string         `bson:"name"`
	Phone     string         `bson:"phone,omitempty"` // E.164
	Email     string         `bson:"email,omitempty"`
	Address   string         `bson:"address,omitempty"`
	GSTIN     string         `bson:"gstin,omitempty"`
	Notes     string         `bson:"notes,omitempty"`
	Stats     Stats          `bson:"stats"`
	Khata     Khata          `bson:"khata"`
	CreatedBy *bson.ObjectID `bson:"createdBy,omitempty"`
	CreatedAt time.Time      `bson:"createdAt"`
	UpdatedAt time.Time      `bson:"updatedAt"`
}

// Errors returned by this module.
var (
	ErrNotFound   = errors.New("customer: not found")
	ErrPhoneTaken = errors.New("customer: phone already used in this shop")
	// ErrInsufficientBalance: a khata change would take the balance below
	// the required minimum (a payment larger than what is owed).
	ErrInsufficientBalance = errors.New("customer: khata balance too low")
)

// KhataChange is one change to a customer's khata account, applied
// atomically with the entry that causes it.
type KhataChange struct {
	BalanceDelta int64
	DebitDelta   int64
	PaidDelta    int64
	// RequireBalance, when set, makes the change apply only while the
	// current balance is at least this much (ErrInsufficientBalance).
	RequireBalance *int64
	At             time.Time
}
