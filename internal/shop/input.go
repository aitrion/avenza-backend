package shop

import (
	"net/mail"
	"strconv"
	"strings"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/patch"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// The input types below are bound directly from JSON request bodies. All
// business validation happens in the service, which reports field errors
// with these JSON paths.

// AddressInput is a full address (POST /admin/shops).
type AddressInput struct {
	Line1    string `json:"line1"`
	Line2    string `json:"line2"`
	City     string `json:"city"`
	District string `json:"district"`
	State    string `json:"state"`
	PinCode  string `json:"pinCode"`
}

// AddressPatch changes some address fields; null or "" clears an optional one.
type AddressPatch struct {
	Line1    patch.Field[string] `json:"line1"`
	Line2    patch.Field[string] `json:"line2"`
	City     patch.Field[string] `json:"city"`
	District patch.Field[string] `json:"district"`
	State    patch.Field[string] `json:"state"`
	PinCode  patch.Field[string] `json:"pinCode"`
}

// LocationInput is a map position.
type LocationInput struct {
	Lat *float64 `json:"lat"`
	Lng *float64 `json:"lng"`
}

// ContactInput is the shop's contact details.
type ContactInput struct {
	Phone string `json:"phone"`
	Email string `json:"email"`
}

// ContactPatch changes contact fields; null or "" clears one.
type ContactPatch struct {
	Phone patch.Field[string] `json:"phone"`
	Email patch.Field[string] `json:"email"`
}

// OwnerInput is the owner's contact (the invitation goes to Email).
type OwnerInput struct {
	Email string `json:"email"`
	Phone string `json:"phone"`
}

// CreateInput is POST /admin/shops.
type CreateInput struct {
	Name         string         `json:"name"`
	OwnerName    string         `json:"ownerName"`
	Owner        OwnerInput     `json:"owner"`
	Contact      *ContactInput  `json:"contact"`
	GSTIN        string         `json:"gstin"`
	BusinessType string         `json:"businessType"`
	Address      *AddressInput  `json:"address"`
	Location     *LocationInput `json:"location"`
	ValidFrom    string         `json:"validFrom"`
	ValidTo      string         `json:"validTo"`
}

// AdminPatch is PATCH /admin/shops/{shopId}: any creation field except owner.
type AdminPatch struct {
	Name         patch.Field[string]        `json:"name"`
	OwnerName    patch.Field[string]        `json:"ownerName"`
	Contact      patch.Field[ContactPatch]  `json:"contact"`
	GSTIN        patch.Field[string]        `json:"gstin"`
	BusinessType patch.Field[string]        `json:"businessType"`
	Address      patch.Field[AddressPatch]  `json:"address"`
	Location     patch.Field[LocationInput] `json:"location"`
	ValidFrom    patch.Field[string]        `json:"validFrom"`
	ValidTo      patch.Field[string]        `json:"validTo"`
}

// ProfilePatch is PATCH /shops/{shopId} (the owner's profile edit).
type ProfilePatch struct {
	Name         patch.Field[string]        `json:"name"`
	Contact      patch.Field[ContactPatch]  `json:"contact"`
	Address      patch.Field[AddressPatch]  `json:"address"`
	Location     patch.Field[LocationInput] `json:"location"`
	BusinessType patch.Field[string]        `json:"businessType"`
}

// TaxPatch is PATCH /shops/{shopId}/settings/tax.
type TaxPatch struct {
	GSTIN             patch.Field[string] `json:"gstin"`
	GSTRegistered     *bool               `json:"gstRegistered"`
	PricesIncludeTax  *bool               `json:"pricesIncludeTax"`
	DefaultTaxRateBps *int                `json:"defaultTaxRateBps"`
}

// InvoicePatch is PATCH /shops/{shopId}/settings/invoice.
type InvoicePatch struct {
	Prefix         *string             `json:"prefix"`
	FooterNote     patch.Field[string] `json:"footerNote"`
	TermsText      patch.Field[string] `json:"termsText"`
	ShowGSTBreakup *bool               `json:"showGstBreakup"`
}

// MarketplacePatch is PATCH /shops/{shopId}/settings/marketplace.
type MarketplacePatch struct {
	Visible         *bool `json:"visible"`
	AcceptsOrders   *bool `json:"acceptsOrders"`
	AcceptsRequests *bool `json:"acceptsRequests"`
	OffersDelivery  *bool `json:"offersDelivery"`
}

// BankInput is a bank account for transfers.
type BankInput struct {
	AccountName   string `json:"accountName"`
	AccountNumber string `json:"accountNumber"`
	IFSC          string `json:"ifsc"`
	BankName      string `json:"bankName"`
	Branch        string `json:"branch"`
}

// PaymentPatch is PATCH /shops/{shopId}/settings/payment.
type PaymentPatch struct {
	AcceptCash         *bool                  `json:"acceptCash"`
	AcceptUPI          *bool                  `json:"acceptUpi"`
	AcceptBankTransfer *bool                  `json:"acceptBankTransfer"`
	UPIID              patch.Field[string]    `json:"upiId"`
	UPIName            patch.Field[string]    `json:"upiName"`
	Bank               patch.Field[BankInput] `json:"bank"`
}

// ---- field normalisation shared by create and patch ----

// Length limits for free-text fields.
const (
	maxNameLen         = 120
	maxPersonNameLen   = 100
	maxBusinessTypeLen = 60
	maxAddressLineLen  = 200
	maxPlaceLen        = 100
	maxFooterLen       = 500
	maxTermsLen        = 2000
	maxReasonLen       = 500
	maxBankTextLen     = 100
)

func requiredText(verr *validation.Error, field, v string, minLen, maxLen int) string {
	v = cleanText(v)
	switch n := runeLen(v); {
	case n == 0:
		verr.Add(field, "required", "This field is required.")
	case n < minLen:
		verr.Add(field, "min", "Must be at least "+strconv.Itoa(minLen)+" characters.")
	case n > maxLen:
		verr.Add(field, "max", "Must be at most "+strconv.Itoa(maxLen)+" characters.")
	}
	return v
}

func optionalText(verr *validation.Error, field, v string, maxLen int) string {
	v = cleanText(v)
	if runeLen(v) > maxLen {
		verr.Add(field, "max", "Must be at most "+strconv.Itoa(maxLen)+" characters.")
	}
	return v
}

// optionalLongText keeps line breaks (footer notes, terms) but trims the ends.
func optionalLongText(verr *validation.Error, field, v string, maxLen int) string {
	v = strings.TrimSpace(v)
	if runeLen(v) > maxLen {
		verr.Add(field, "max", "Must be at most "+strconv.Itoa(maxLen)+" characters.")
	}
	return v
}

func optionalEmail(verr *validation.Error, field, v string) string {
	v = user.NormalizeEmail(v)
	if v == "" {
		return ""
	}
	if addr, err := mail.ParseAddress(v); err != nil || addr.Address != v || len(v) > 254 {
		verr.Add(field, "email", "Must be a valid email address.")
	}
	return v
}

func optionalPhone(verr *validation.Error, field, v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	p, err := user.NormalizePhone(v)
	if err != nil {
		verr.Add(field, "phone", "Enter a 10-digit mobile number or a number in +country format.")
		return ""
	}
	return p
}

func optionalGSTIN(verr *validation.Error, field, v string) string {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v != "" && !ValidGSTIN(v) {
		verr.Add(field, "gstin", "Enter a valid 15-character GSTIN, for example 27AAPFU0939F1ZV.")
	}
	return v
}

func pinCode(verr *validation.Error, field, v string) string {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		verr.Add(field, "required", "This field is required.")
	case !ValidPinCode(v):
		verr.Add(field, "pincode", "Must be a 6-digit PIN code.")
	}
	return v
}

func location(verr *validation.Error, in LocationInput) *GeoPoint {
	ok := true
	if in.Lat == nil {
		verr.Add("location.lat", "required", "This field is required.")
		ok = false
	} else if *in.Lat < -90 || *in.Lat > 90 {
		verr.Add("location.lat", "range", "Must be between -90 and 90.")
		ok = false
	}
	if in.Lng == nil {
		verr.Add("location.lng", "required", "This field is required.")
		ok = false
	} else if *in.Lng < -180 || *in.Lng > 180 {
		verr.Add("location.lng", "range", "Must be between -180 and 180.")
		ok = false
	}
	if !ok {
		return nil
	}
	return NewGeoPoint(*in.Lat, *in.Lng)
}
