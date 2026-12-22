// Package order owns the orders collection: online orders from the
// marketplace (milestone M6, decision D14). There is no payment gateway:
// the customer pays the shop directly (UPI, bank transfer or cash) and the
// shop confirms the payment by hand.
//
// Stock is reserved (available -> reserved) in the same transaction that
// inserts the order, released exactly once when the order is rejected,
// cancelled or expires, and fulfilled when it is completed, always through
// the inventory service. Every status change is a conditional update on
// the current status (and on the stock state), recorded in statusHistory
// and audited. Completing an order creates its bill through the billing
// service in the same transaction, without a second stock deduction.
package order

import (
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "orders"

// Status is an order's state.
type Status string

// Order states.
const (
	StatusPlaced    Status = "placed"
	StatusAccepted  Status = "accepted"
	StatusPreparing Status = "preparing"
	StatusReady     Status = "ready"
	StatusCompleted Status = "completed"
	StatusRejected  Status = "rejected"
	StatusCancelled Status = "cancelled"
	StatusExpired   Status = "expired"
)

// AllStatuses lists every status (list filters and counts).
var AllStatuses = []Status{
	StatusPlaced, StatusAccepted, StatusPreparing, StatusReady, StatusCompleted, StatusRejected, StatusCancelled, StatusExpired,
}

// OpenStatuses are the states in which an order still holds stock and
// its payment can change.
var OpenStatuses = []Status{StatusPlaced, StatusAccepted, StatusPreparing, StatusReady}

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	for _, x := range AllStatuses {
		if x == s {
			return true
		}
	}
	return false
}

// Fulfilment is how the customer gets the order.
const (
	FulfilmentPickup   = "pickup"
	FulfilmentDelivery = "delivery"
)

// Payment states.
const (
	// PaymentPending: cash, or UPI / bank transfer without a reference.
	PaymentPending = "pending"
	// PaymentAwaitingConfirmation: the customer entered a UPI / bank reference.
	PaymentAwaitingConfirmation = "awaiting_confirmation"
	// PaymentPaid: the shop confirmed it, or collected it on completion.
	PaymentPaid = "paid"
)

// Stock states: what the order's stock reservation currently is. Every
// stock-changing transition is conditional on StockReserved, so stock is
// released or fulfilled at most once.
const (
	StockReserved  = "reserved"
	StockReleased  = "released"
	StockFulfilled = "fulfilled"
)

// ReservationTTL is how long a placed order holds its stock before it
// expires (unless the shop accepts it).
const ReservationTTL = 24 * time.Hour

// Limits.
const (
	MaxLines        = 100
	MaxLineQuantity = 999
	maxNoteLen      = 500
	maxAddressLen   = 300
	maxReasonLen    = 500
	maxReferenceLen = 64
	maxQueryLen     = 100
	maxKeyLen       = 128
)

// Customer is the ordering user (snapshot at placement).
type Customer struct {
	UserID bson.ObjectID `bson:"userId"`
	Name   string        `bson:"name"`
	Phone  string        `bson:"phone,omitempty"` // E.164
	Email  string        `bson:"email"`
}

// Item is an immutable line snapshot priced on the server.
type Item struct {
	ProductID      bson.ObjectID `bson:"productId"`
	Name           string        `bson:"name"`
	SKU            string        `bson:"sku,omitempty"`
	Unit           string        `bson:"unit"`
	PackSize       string        `bson:"packSize,omitempty"`
	Quantity       int64         `bson:"quantity"`
	UnitPricePaise int64         `bson:"unitPricePaise"`
	TaxRateBps     int           `bson:"taxRateBps"`
	TaxablePaise   int64         `bson:"taxablePaise"`
	TaxPaise       int64         `bson:"taxPaise"`
	TotalPaise     int64         `bson:"totalPaise"`
}

// Totals are an order's totals: no discounts and no round-off, so
// grandTotal = subtotal + tax added on top (prices that include tax add none).
type Totals struct {
	SubtotalPaise   int64 `bson:"subtotalPaise"`
	TaxPaise        int64 `bson:"taxPaise"`
	GrandTotalPaise int64 `bson:"grandTotalPaise"`
}

// Actor is a user snapshot.
type Actor struct {
	UserID bson.ObjectID `bson:"userId"`
	Name   string        `bson:"name"`
}

// Payment is how the customer pays the shop.
type Payment struct {
	Mode        string     `bson:"mode"` // cash | upi | bank_transfer
	Status      string     `bson:"status"`
	Reference   string     `bson:"reference,omitempty"`
	Method      string     `bson:"method,omitempty"` // what the shop finally recorded
	ConfirmedAt *time.Time `bson:"confirmedAt,omitempty"`
	ConfirmedBy *Actor     `bson:"confirmedBy,omitempty"`
	PaidAt      *time.Time `bson:"paidAt,omitempty"`
}

// HistoryEntry is one status change.
type HistoryEntry struct {
	Status Status    `bson:"status"`
	At     time.Time `bson:"at"`
	By     *Actor    `bson:"by,omitempty"` // nil for the expiry sweeper
	Note   string    `bson:"note,omitempty"`
}

// Order is the orders document.
type Order struct {
	ID               bson.ObjectID  `bson:"_id"`
	ShopID           bson.ObjectID  `bson:"shopId"`
	OrderSeq         int64          `bson:"orderSeq"`
	OrderNumber      string         `bson:"orderNumber"`
	ShopName         string         `bson:"shopName"`
	Customer         Customer       `bson:"customer"`
	Fulfilment       string         `bson:"fulfilment"`
	DeliveryAddress  string         `bson:"deliveryAddress,omitempty"`
	Items            []Item         `bson:"items"`
	Totals           Totals         `bson:"totals"`
	GSTRegistered    bool           `bson:"gstRegistered"`
	PricesIncludeTax bool           `bson:"pricesIncludeTax"`
	Payment          Payment        `bson:"payment"`
	Status           Status         `bson:"status"`
	StatusHistory    []HistoryEntry `bson:"statusHistory"`
	StockState       string         `bson:"stockState"`
	Note             string         `bson:"note,omitempty"`
	// ReservationExpiresAt is set while the order is placed.
	ReservationExpiresAt *time.Time     `bson:"reservationExpiresAt,omitempty"`
	BillID               *bson.ObjectID `bson:"billId,omitempty"`
	IdempotencyKey       string         `bson:"idempotencyKey"`
	RequestHash          string         `bson:"requestHash"`
	RequestID            string         `bson:"requestId,omitempty"`
	CreatedAt            time.Time      `bson:"createdAt"`
	UpdatedAt            time.Time      `bson:"updatedAt"`
}

// Number formats an order number: "ORD-" and at least 6 digits.
func Number(seq int64) string { return fmt.Sprintf("ORD-%06d", seq) }

// Errors returned by this module.
var (
	ErrNotFound = errors.New("order: not found")
	// ErrIdempotencyKeyReused: the key was used for a different order.
	ErrIdempotencyKeyReused = errors.New("order: idempotency key reused")
	// ErrEmailNotVerified: ordering needs a verified email.
	ErrEmailNotVerified = errors.New("order: email not verified")
	// ErrShopNotFound: the shop does not exist or is not on the marketplace.
	ErrShopNotFound = errors.New("order: shop not on the marketplace")
	// ErrNotAcceptingOrders: the shop has switched online orders off.
	ErrNotAcceptingOrders = errors.New("order: shop is not accepting orders")
	// ErrCannotOrderOwnShop: the caller is a member of the shop.
	ErrCannotOrderOwnShop = errors.New("order: cannot order from own shop")
	// ErrPaymentModeUnavailable: the shop does not accept this payment mode.
	ErrPaymentModeUnavailable = errors.New("order: payment mode unavailable")
	// ErrDeliveryUnavailable: the shop does not deliver.
	ErrDeliveryUnavailable = errors.New("order: delivery unavailable")
	// ErrConflict: a concurrent change got in the way; retry.
	ErrConflict = errors.New("order: concurrent update")
	// errDuplicateKey: the idempotency key was inserted concurrently.
	errDuplicateKey = errors.New("order: duplicate idempotency key")
	// errNoMatch: a conditional update matched nothing.
	errNoMatch = errors.New("order: no matching order")
)

// StatusError means the order's status does not allow the action.
type StatusError struct {
	Current Status
}

func (e *StatusError) Error() string { return "order: invalid status " + string(e.Current) }

// PaymentStatusError means the order's payment does not allow the action.
type PaymentStatusError struct {
	Status  Status // the order's status
	Current string // the payment status
	Mode    string
}

func (e *PaymentStatusError) Error() string { return "order: invalid payment status " + e.Current }

// ProductUnavailableError names a product that can't be ordered (missing,
// inactive or hidden from the marketplace).
type ProductUnavailableError struct {
	ProductID bson.ObjectID
}

func (e *ProductUnavailableError) Error() string {
	return "order: product " + e.ProductID.Hex() + " unavailable"
}

// InsufficientStockError names a product without enough stock; Available
// is what can be ordered now (always less than requested).
type InsufficientStockError struct {
	ProductID bson.ObjectID
	Available int64
}

func (e *InsufficientStockError) Error() string {
	return fmt.Sprintf("order: product %s has %d available", e.ProductID.Hex(), e.Available)
}
