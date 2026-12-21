// Package inventory is the only code that changes stock. It owns the
// inventory collection (one stock record per product: available, reserved,
// low-stock threshold) and the append-only stock_movements ledger. Every
// change is a conditional atomic update (stock never goes below zero) plus
// one movement, so the sum of a product's movements equals its stock.
//
// Bills (M4) and orders (M6) change stock through Service.Apply; the
// catalogue changes it through Open, StockIn and Adjust.
package inventory

import (
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Collection names owned by this module.
const (
	CollectionStock     = "inventory"
	CollectionMovements = "stock_movements"
)

// Kind is a stock movement type. Never rename one; add new kinds instead.
type Kind string

// Movement kinds.
const (
	KindOpening      Kind = "opening"       // available +q, when a product is created with stock
	KindStockIn      Kind = "stock_in"      // available +q, goods received
	KindSale         Kind = "sale"          // available -q (bill)
	KindSaleReversal Kind = "sale_reversal" // available +q (bill cancelled)
	KindReturn       Kind = "return"        // available +q (goods returned)
	KindOrderReserve Kind = "order_reserve" // available -q, reserved +q (order placed)
	KindOrderRelease Kind = "order_release" // reserved -q, available +q (order rejected, cancelled, expired)
	KindOrderFulfil  Kind = "order_fulfil"  // reserved -q (order completed)
	KindAdjustDamage Kind = "adjust_damage" // signed delta on available
	KindAdjustExpiry Kind = "adjust_expiry"
	KindAdjustCount  Kind = "adjust_count"
	KindAdjustOther  Kind = "adjust_other"
)

// AllKinds lists every movement kind (the stock-movements type filter).
var AllKinds = []Kind{
	KindOpening, KindStockIn, KindSale, KindSaleReversal, KindOrderReserve, KindOrderRelease,
	KindOrderFulfil, KindAdjustDamage, KindAdjustExpiry, KindAdjustCount, KindAdjustOther, KindReturn,
}

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	for _, x := range AllKinds {
		if x == k {
			return true
		}
	}
	return false
}

// Deltas returns the change to available and reserved for quantity q > 0
// of an Apply kind. ok is false for kinds Apply does not handle (opening,
// stock-in and adjustments have their own methods).
func (k Kind) Deltas(q int64) (available, reserved int64, ok bool) {
	switch k {
	case KindSale:
		return -q, 0, true
	case KindSaleReversal, KindReturn:
		return q, 0, true
	case KindOrderReserve:
		return -q, q, true
	case KindOrderRelease:
		return q, -q, true
	case KindOrderFulfil:
		return 0, -q, true
	}
	return 0, 0, false
}

// SourceType is what caused a movement.
type SourceType string

// Source types.
const (
	SourceBill       SourceType = "bill"
	SourceOrder      SourceType = "order"
	SourceAdjustment SourceType = "adjustment"
	SourceStockIn    SourceType = "stock_in"
	SourceProduct    SourceType = "product"
)

// Valid reports whether t is a known source type.
func (t SourceType) Valid() bool {
	switch t {
	case SourceBill, SourceOrder, SourceAdjustment, SourceStockIn, SourceProduct:
		return true
	}
	return false
}

// Source identifies the document behind a movement, e.g. {bill, billID,
// "INV/2026-27/00042"}. ID and Label are optional.
type Source struct {
	Type  SourceType     `bson:"type"`
	ID    *bson.ObjectID `bson:"id,omitempty"`
	Label string         `bson:"label,omitempty"`
}

// Actor is who caused a movement. When Name is empty the service looks it
// up from the user ID.
type Actor struct {
	UserID bson.ObjectID
	Name   string
	// Role is the membership role, for the audit log.
	Role string
}

// Line is one product quantity in an Apply call. Quantity is always > 0;
// the kind decides the direction.
type Line struct {
	ProductID bson.ObjectID
	Quantity  int64
}

// Stock is the inventory document: one per product per shop.
type Stock struct {
	ID                bson.ObjectID `bson:"_id"`
	ShopID            bson.ObjectID `bson:"shopId"`
	ProductID         bson.ObjectID `bson:"productId"`
	Available         int64         `bson:"available"`
	Reserved          int64         `bson:"reserved"`
	LowStockThreshold int64         `bson:"lowStockThreshold"`
	CreatedAt         time.Time     `bson:"createdAt"`
	UpdatedAt         time.Time     `bson:"updatedAt"`
}

// Level is a product's stock as read models see it (also the shape the
// JoinStages lookup produces).
type Level struct {
	Available         int64 `bson:"available" json:"available"`
	Reserved          int64 `bson:"reserved" json:"reserved"`
	LowStockThreshold int64 `bson:"lowStockThreshold" json:"lowStockThreshold"`
}

// IsOut reports whether nothing is available to sell.
func (l Level) IsOut() bool { return l.Available <= 0 }

// IsLow reports whether some stock is available but at or below the
// threshold. Out-of-stock products are not "low" (the two are exclusive).
func (l Level) IsLow() bool { return !l.IsOut() && l.Available <= l.LowStockThreshold }

// State is "out", "low" or "ok".
func (l Level) State() string {
	switch {
	case l.IsOut():
		return StateOut
	case l.IsLow():
		return StateLow
	}
	return StateOK
}

// Stock states (the product list's stock filter uses "in" for StateOK).
const (
	StateOK  = "ok"
	StateLow = "low"
	StateOut = "out"
)

// DefaultLowStockThreshold applies when a product is created without one.
const DefaultLowStockThreshold int64 = 5

// MaxQuantity bounds any single quantity, threshold or stock level.
const MaxQuantity int64 = 1_000_000_000

// MovementActor is the actor snapshot stored on a movement.
type MovementActor struct {
	UserID bson.ObjectID `bson:"userId"`
	Name   string        `bson:"name,omitempty"`
}

// Movement is one stock_movements document. Movements are never updated
// or deleted.
type Movement struct {
	ID          bson.ObjectID `bson:"_id"`
	ShopID      bson.ObjectID `bson:"shopId"`
	ProductID   bson.ObjectID `bson:"productId"`
	ProductName string        `bson:"productName"`
	Type        Kind          `bson:"type"`
	// AvailableDelta and ReservedDelta are the signed changes.
	AvailableDelta int64 `bson:"availableDelta"`
	ReservedDelta  int64 `bson:"reservedDelta"`
	// BalanceAfter is available after the change; ReservedAfter is reserved after it.
	BalanceAfter  int64          `bson:"balanceAfter"`
	ReservedAfter int64          `bson:"reservedAfter"`
	Source        Source         `bson:"source"`
	Reason        string         `bson:"reason,omitempty"`
	Note          string         `bson:"note,omitempty"`
	BatchNo       string         `bson:"batchNo,omitempty"`
	ExpiryDate    string         `bson:"expiryDate,omitempty"`
	PurchasePrice *int64         `bson:"purchasePricePaise,omitempty"`
	Actor         *MovementActor `bson:"actor,omitempty"`
	RequestID     string         `bson:"requestId,omitempty"`
	CreatedAt     time.Time      `bson:"createdAt"`
}

// Errors returned by this module.
var (
	// ErrInsufficientStock: a decrement would take available below zero.
	// The error is a *StockError carrying the product and what is available.
	ErrInsufficientStock = errors.New("inventory: insufficient stock")
	// ErrInsufficientReserved: a release or fulfilment exceeds what is
	// reserved (a *StockError).
	ErrInsufficientReserved = errors.New("inventory: insufficient reserved stock")
	// ErrProductNotFound: a product is not in the shop.
	ErrProductNotFound = errors.New("inventory: product not found")
	// ErrInvalidKind: Apply was called with a kind it does not handle.
	ErrInvalidKind = errors.New("inventory: invalid movement kind")
	// ErrConflict: a stock count kept racing other changes; retry.
	ErrConflict = errors.New("inventory: concurrent update")
	// ErrNoChange: an adjustment would not change stock (a count equal to
	// what is available). Nothing was written.
	ErrNoChange = errors.New("inventory: no change")
)

// StockError reports which product lacked stock.
type StockError struct {
	Err       error // ErrInsufficientStock or ErrInsufficientReserved
	ProductID bson.ObjectID
	Available int64
	Reserved  int64
	Requested int64
}

func (e *StockError) Error() string {
	return fmt.Sprintf("%v: product %s: available %d, reserved %d, requested %d",
		e.Err, e.ProductID.Hex(), e.Available, e.Reserved, e.Requested)
}

// Unwrap makes errors.Is(err, ErrInsufficientStock) work.
func (e *StockError) Unwrap() error { return e.Err }

// ProductRef is what this module needs to know about a product (the
// catalogue implements the lookup).
type ProductRef struct {
	ID   bson.ObjectID
	Name string
}
