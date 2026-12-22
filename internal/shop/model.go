// Package shop owns the shops collection (the shop profile, validity,
// status, tax, invoice, marketplace and payment settings) and the
// shop_assets collection (the payment QR image). Other modules read shop
// facts through Directory.Summaries; shop onboarding, editing and the
// shop-scoped settings routes go through Service.
package shop

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "shops"

// Status is the shop lifecycle state.
type Status string

// Shop states. New shops are created active; pending_setup is a legacy
// value that is still accepted when reading.
const (
	StatusPendingSetup Status = "pending_setup"
	StatusActive       Status = "active"
	StatusSuspended    Status = "suspended"
)

// DateLayout is the format of date-only fields such as validFrom and validTo.
const DateLayout = "2006-01-02"

// Location is the shops' business timezone (India has no DST).
var Location = time.FixedZone("IST", 5*60*60+30*60)

// Errors returned by this module.
var (
	ErrNotFound          = errors.New("shop: not found")
	ErrInvalidTransition = errors.New("shop: invalid state transition")
	ErrConflict          = errors.New("shop: concurrent update")
	ErrSlugTaken         = errors.New("shop: slug taken")
)

// Address is the shop's postal address.
type Address struct {
	Line1    string `bson:"line1,omitempty"`
	Line2    string `bson:"line2,omitempty"`
	City     string `bson:"city,omitempty"`
	District string `bson:"district,omitempty"`
	State    string `bson:"state,omitempty"`
	PinCode  string `bson:"pinCode"`
	Country  string `bson:"country,omitempty"`
}

// GeoPoint is a GeoJSON point ([lng, lat]) so a 2dsphere index can be added later.
type GeoPoint struct {
	Type        string    `bson:"type"`
	Coordinates []float64 `bson:"coordinates"`
}

// NewGeoPoint builds a point from latitude and longitude.
func NewGeoPoint(lat, lng float64) *GeoPoint {
	return &GeoPoint{Type: "Point", Coordinates: []float64{lng, lat}}
}

// LatLng returns the point's latitude and longitude.
func (g GeoPoint) LatLng() (lat, lng float64, ok bool) {
	if len(g.Coordinates) != 2 {
		return 0, 0, false
	}
	return g.Coordinates[1], g.Coordinates[0], true
}

// Owner is the owner's contact as entered at onboarding. The owner's
// account and invitation state live in memberships and invitations.
type Owner struct {
	Email string `bson:"email,omitempty"`
	Phone string `bson:"phone,omitempty"` // E.164
}

// Contact is the shop's public contact details.
type Contact struct {
	Phone string `bson:"phone,omitempty"` // E.164
	Email string `bson:"email,omitempty"`
}

// TaxSettings configure GST on bills.
type TaxSettings struct {
	GSTRegistered     bool `bson:"gstRegistered"`
	PricesIncludeTax  bool `bson:"pricesIncludeTax"`
	DefaultTaxRateBps int  `bson:"defaultTaxRateBps"`
}

// InvoiceSettings configure printed invoices.
type InvoiceSettings struct {
	Prefix         string `bson:"prefix"`
	FooterNote     string `bson:"footerNote,omitempty"`
	TermsText      string `bson:"termsText,omitempty"`
	ShowGSTBreakup bool   `bson:"showGstBreakup"`
}

// BankAccount is where customers can pay the shop by bank transfer.
type BankAccount struct {
	AccountName   string `bson:"accountName"`
	AccountNumber string `bson:"accountNumber"`
	IFSC          string `bson:"ifsc"`
	BankName      string `bson:"bankName"`
	Branch        string `bson:"branch,omitempty"`
}

// PaymentSettings are the direct-payment options the shop offers (no gateway).
type PaymentSettings struct {
	AcceptCash         bool         `bson:"acceptCash"`
	AcceptUPI          bool         `bson:"acceptUpi"`
	AcceptBankTransfer bool         `bson:"acceptBankTransfer"`
	UPIID              string       `bson:"upiId,omitempty"`
	UPIName            string       `bson:"upiName,omitempty"`
	HasQRImage         bool         `bson:"hasQrImage"`
	Bank               *BankAccount `bson:"bank,omitempty"`
}

// Settings groups the shop's configurable behaviour.
type Settings struct {
	Tax     TaxSettings     `bson:"tax"`
	Invoice InvoiceSettings `bson:"invoice"`
	Payment PaymentSettings `bson:"payment"`
}

// Marketplace controls how the shop appears to customers.
type Marketplace struct {
	Visible         bool `bson:"visible"`
	AcceptsOrders   bool `bson:"acceptsOrders"`
	AcceptsRequests bool `bson:"acceptsRequests"`
	OffersDelivery  bool `bson:"offersDelivery"`
}

// Shop is the shops document.
type Shop struct {
	ID              bson.ObjectID  `bson:"_id"`
	Name            string         `bson:"name"`
	Slug            string         `bson:"slug,omitempty"`
	OwnerName       string         `bson:"ownerName,omitempty"`
	Owner           Owner          `bson:"owner"`
	Contact         Contact        `bson:"contact"`
	GSTIN           string         `bson:"gstin,omitempty"`
	BusinessType    string         `bson:"businessType,omitempty"`
	Address         Address        `bson:"address"`
	Location        *GeoPoint      `bson:"location,omitempty"`
	ValidFrom       string         `bson:"validFrom,omitempty"` // YYYY-MM-DD, inclusive
	ValidTo         string         `bson:"validTo,omitempty"`   // YYYY-MM-DD, inclusive
	Status          Status         `bson:"status"`
	SuspendedReason string         `bson:"suspendedReason,omitempty"`
	SuspendedAt     *time.Time     `bson:"suspendedAt,omitempty"`
	Settings        Settings       `bson:"settings"`
	Marketplace     Marketplace    `bson:"marketplace"`
	CreatedBy       *bson.ObjectID `bson:"createdBy,omitempty"`
	// Version increases on every write; updates are conditional on it.
	Version   int64     `bson:"version"`
	CreatedAt time.Time `bson:"createdAt"`
	UpdatedAt time.Time `bson:"updatedAt"`
}

// DefaultSettings are a new shop's settings (gstRegistered follows the GSTIN).
func DefaultSettings(gstin string) Settings {
	return Settings{
		Tax:     TaxSettings{GSTRegistered: gstin != "", PricesIncludeTax: true, DefaultTaxRateBps: 0},
		Invoice: InvoiceSettings{Prefix: "INV", ShowGSTBreakup: true},
		Payment: PaymentSettings{AcceptCash: true},
	}
}

// Access is whether a shop's staff may use it right now.
type Access string

// Access results.
const (
	AccessOK       Access = "ok"
	AccessInactive Access = "inactive" // suspended, unknown status, or before validFrom
	AccessExpired  Access = "expired"  // after validTo
)

// Summary is what other modules need to know about a shop.
type Summary struct {
	ID     bson.ObjectID
	Name   string
	Status Status
	// Valid reports whether today is within validFrom..validTo (missing bounds are open).
	Valid  bool
	Access Access
}

// Today returns today's date in the shops' timezone as YYYY-MM-DD.
func Today(now time.Time) string {
	return now.In(Location).Format(DateLayout)
}

// AddDays adds n days to a YYYY-MM-DD date.
func AddDays(date string, n int) (string, error) {
	t, err := time.ParseInLocation(DateLayout, date, Location)
	if err != nil {
		return "", err
	}
	return t.AddDate(0, 0, n).Format(DateLayout), nil
}

// Evaluate computes a summary for s on the given day (YYYY-MM-DD).
// Date strings compare correctly as text.
func Evaluate(s Shop, today string) Summary {
	notStarted := s.ValidFrom != "" && today < s.ValidFrom
	expired := IsExpired(s, today)

	sum := Summary{ID: s.ID, Name: s.Name, Status: s.Status, Valid: !notStarted && !expired, Access: AccessOK}
	switch {
	case s.Status != StatusActive && s.Status != StatusPendingSetup:
		sum.Access = AccessInactive
	case notStarted:
		sum.Access = AccessInactive
	case expired:
		sum.Access = AccessExpired
	}
	return sum
}

// IsExpired reports whether the shop's validity ended before today (D8).
func IsExpired(s Shop, today string) bool {
	return s.ValidTo != "" && today > s.ValidTo
}
