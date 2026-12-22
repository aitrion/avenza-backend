// Package billing owns the bills collection: POS bills that are final on
// creation (decision D10). Creating a bill is one MongoDB transaction:
// invoice counter, stock decrement (through internal/inventory), the bill,
// the khata debit for any due (internal/khata) and the customer's stats
// (internal/customer). Cancelling is another: status change, stock
// reversal and a khata reversal of the remaining due. All amounts are
// integer paise computed on the server (calc.go).
package billing

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "bills"

// Status is a bill's state.
type Status string

// Bill states. completed -> cancelled is the only transition.
const (
	StatusCompleted Status = "completed"
	StatusCancelled Status = "cancelled"
)

// Payment methods.
const (
	MethodCash  = "cash"
	MethodUPI   = "upi"
	MethodCard  = "card"
	MethodOther = "other"
)

// ValidMethod reports whether m is a bill payment method.
func ValidMethod(m string) bool {
	switch m {
	case MethodCash, MethodUPI, MethodCard, MethodOther:
		return true
	}
	return false
}

// WalkInName is the customer name on a bill without a customer.
const WalkInName = "Walk-in customer"

// Actor is a user snapshot (who created or cancelled a bill).
type Actor struct {
	UserID bson.ObjectID `bson:"userId"`
	Name   string        `bson:"name"`
}

// Customer is the bill's customer snapshot.
type Customer struct {
	ShopCustomerID *bson.ObjectID `bson:"shopCustomerId,omitempty"`
	Name           string         `bson:"name"`
	Phone          string         `bson:"phone,omitempty"`
	Address        string         `bson:"address,omitempty"`
	GSTIN          string         `bson:"gstin,omitempty"`
}

// Item is an immutable line snapshot.
type Item struct {
	ProductID      bson.ObjectID `bson:"productId"`
	Name           string        `bson:"name"`
	SKU            string        `bson:"sku"`
	Barcode        string        `bson:"barcode,omitempty"`
	HSNCode        string        `bson:"hsnCode,omitempty"`
	Unit           string        `bson:"unit"`
	PackSize       string        `bson:"packSize,omitempty"`
	BatchNo        string        `bson:"batchNo,omitempty"`
	ExpiryDate     string        `bson:"expiryDate,omitempty"`
	Quantity       int64         `bson:"quantity"`
	FreeQuantity   int64         `bson:"freeQuantity"`
	UnitPricePaise int64         `bson:"unitPricePaise"`
	MRPPaise       *int64        `bson:"mrpPaise,omitempty"`
	// ListPricePaise is the product's selling price when the bill was made
	// (differs from UnitPricePaise when the price was overridden).
	ListPricePaise int64 `bson:"listPricePaise"`
	DiscountPaise  int64 `bson:"discountPaise"`
	TaxRateBps     int   `bson:"taxRateBps"`
	TaxablePaise   int64 `bson:"taxablePaise"`
	TaxPaise       int64 `bson:"taxPaise"`
	CGSTPaise      int64 `bson:"cgstPaise"`
	SGSTPaise      int64 `bson:"sgstPaise"`
	TotalPaise     int64 `bson:"totalPaise"`
	// PurchasePricePaise is the product's purchase price when the bill was
	// made (cost of goods for the products report). Never in the API: bills
	// are visible to employees, cost is not (catalog.cost.view).
	PurchasePricePaise *int64 `bson:"purchasePricePaise,omitempty"`
}

// Payment is how the bill was paid. PaidPaise and DuePaise change when
// khata payments are allocated to the bill (or such a payment is reversed).
type Payment struct {
	Method    string `bson:"method"`
	PaidPaise int64  `bson:"paidPaise"`
	DuePaise  int64  `bson:"duePaise"`
	Status    string `bson:"status"`
	Reference string `bson:"reference,omitempty"`
	// PaidAtBillPaise is what was paid when the bill was made (never changes).
	PaidAtBillPaise int64 `bson:"paidAtBillPaise"`
}

// SellerAddress is the shop's address snapshot.
type SellerAddress struct {
	Line1    string `bson:"line1,omitempty"`
	Line2    string `bson:"line2,omitempty"`
	City     string `bson:"city,omitempty"`
	District string `bson:"district,omitempty"`
	State    string `bson:"state,omitempty"`
	PinCode  string `bson:"pinCode,omitempty"`
}

// SellerInvoice is the shop's invoice settings snapshot.
type SellerInvoice struct {
	FooterNote     string `bson:"footerNote,omitempty"`
	TermsText      string `bson:"termsText,omitempty"`
	ShowGSTBreakup bool   `bson:"showGstBreakup"`
}

// SellerBank is the shop's bank account snapshot.
type SellerBank struct {
	AccountName   string `bson:"accountName"`
	AccountNumber string `bson:"accountNumber"`
	IFSC          string `bson:"ifsc"`
	BankName      string `bson:"bankName"`
	Branch        string `bson:"branch,omitempty"`
}

// SellerPayment is how customers can pay the shop (printed on the invoice).
type SellerPayment struct {
	UPIID      string      `bson:"upiId,omitempty"`
	UPIName    string      `bson:"upiName,omitempty"`
	HasQRImage bool        `bson:"hasQrImage"`
	Bank       *SellerBank `bson:"bank,omitempty"`
}

// Seller is the shop snapshot at bill time.
type Seller struct {
	Name    string        `bson:"name"`
	Address SellerAddress `bson:"address"`
	Phone   string        `bson:"phone,omitempty"`
	Email   string        `bson:"email,omitempty"`
	GSTIN   string        `bson:"gstin,omitempty"`
	Invoice SellerInvoice `bson:"invoice"`
	Payment SellerPayment `bson:"payment"`
}

// Bill is the bills document.
type Bill struct {
	ID            bson.ObjectID `bson:"_id"`
	ShopID        bson.ObjectID `bson:"shopId"`
	InvoiceNumber string        `bson:"invoiceNumber"`
	InvoiceSeq    int64         `bson:"invoiceSeq"`
	FinancialYear string        `bson:"financialYear"`
	BillDate      string        `bson:"billDate"` // YYYY-MM-DD, Asia/Kolkata
	Status        Status        `bson:"status"`
	Customer      Customer      `bson:"customer"`
	Items         []Item        `bson:"items"`
	Totals        Totals        `bson:"totals"`
	TaxBreakdown  []TaxRow      `bson:"taxBreakdown"`
	Discount      *Discount     `bson:"discount,omitempty"`
	Payment       Payment       `bson:"payment"`
	Seller        Seller        `bson:"seller"`
	// GSTRegistered and PricesIncludeTax are the tax mode used.
	GSTRegistered    bool           `bson:"gstRegistered"`
	PricesIncludeTax bool           `bson:"pricesIncludeTax"`
	CreatedBy        Actor          `bson:"createdBy"`
	Notes            string         `bson:"notes,omitempty"`
	CancelledBy      *Actor         `bson:"cancelledBy,omitempty"`
	CancelReason     string         `bson:"cancelReason,omitempty"`
	CancelledAt      *time.Time     `bson:"cancelledAt,omitempty"`
	OrderID          *bson.ObjectID `bson:"orderId,omitempty"`
	// KhataEntryID is the debit written for the due at bill time.
	KhataEntryID   *bson.ObjectID `bson:"khataEntryId,omitempty"`
	IdempotencyKey string         `bson:"idempotencyKey"`
	// RequestHash is the SHA-256 of the create request, to tell a retry
	// from a different request reusing the key.
	RequestHash string    `bson:"requestHash"`
	RequestID   string    `bson:"requestId,omitempty"`
	CreatedAt   time.Time `bson:"createdAt"`
	UpdatedAt   time.Time `bson:"updatedAt"`
}

// Errors returned by this module.
var (
	ErrNotFound = errors.New("billing: bill not found")
	// ErrIdempotencyKeyReused: the key was used for a different request.
	ErrIdempotencyKeyReused = errors.New("billing: idempotency key reused")
	// ErrInvalidTransition: the bill is not completed (already cancelled).
	ErrInvalidTransition = errors.New("billing: invalid state transition")
	// ErrCustomerRequiredForDue: a bill with a due needs a shop customer.
	ErrCustomerRequiredForDue = errors.New("billing: customer required for due")
	// ErrDiscountForbidden: a discount or price override without bill.discount.
	ErrDiscountForbidden = errors.New("billing: discount not permitted")
	// ErrBillDateForbidden: another bill date without bill.view_all.
	ErrBillDateForbidden = errors.New("billing: bill date not permitted")
	// errDuplicateKey: the idempotency key was inserted concurrently.
	errDuplicateKey = errors.New("billing: duplicate idempotency key")
)

// ProductInactiveError names an inactive product on a bill.
type ProductInactiveError struct {
	ProductID bson.ObjectID
}

func (e *ProductInactiveError) Error() string {
	return "billing: product " + e.ProductID.Hex() + " is inactive"
}

// ProductMissingError names a product that is not in the shop.
type ProductMissingError struct {
	ProductID bson.ObjectID
}

func (e *ProductMissingError) Error() string {
	return "billing: product " + e.ProductID.Hex() + " not found"
}
