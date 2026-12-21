package shop

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// InvitationStatus is the owner's (or an employee's) invitation state.
type InvitationStatus string

// Invitation states shown to clients.
const (
	InvitationPending  InvitationStatus = "pending"
	InvitationAccepted InvitationStatus = "accepted"
	InvitationExpired  InvitationStatus = "expired"
)

// OwnerState is the owner's account and invitation state, derived from
// memberships and invitations by the staff module.
type OwnerState struct {
	UserID           *bson.ObjectID
	InvitationStatus InvitationStatus
}

// QRImagePath is the public URL path of a shop's payment QR image.
func QRImagePath(shopID bson.ObjectID) string {
	return "/api/v1/marketplace/shops/" + shopID.Hex() + "/payment-qr"
}

// AddressView is the API's Address schema.
type AddressView struct {
	Line1    string  `json:"line1"`
	Line2    *string `json:"line2"`
	City     string  `json:"city"`
	District string  `json:"district"`
	State    string  `json:"state"`
	PinCode  string  `json:"pinCode"`
}

// LocationView is the API's Location schema.
type LocationView struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// ContactView is the API's shop contact.
type ContactView struct {
	Phone *string `json:"phone"`
	Email *string `json:"email"`
}

// OwnerView is the API's ShopOwner schema.
type OwnerView struct {
	UserID           *string          `json:"userId"`
	Name             string           `json:"name"`
	Email            string           `json:"email"`
	Phone            *string          `json:"phone"`
	InvitationStatus InvitationStatus `json:"invitationStatus"`
}

// TaxView is the API's tax settings.
type TaxView struct {
	GSTRegistered     bool `json:"gstRegistered"`
	PricesIncludeTax  bool `json:"pricesIncludeTax"`
	DefaultTaxRateBps int  `json:"defaultTaxRateBps"`
}

// InvoiceView is the API's invoice settings.
type InvoiceView struct {
	Prefix         string  `json:"prefix"`
	FooterNote     *string `json:"footerNote"`
	TermsText      *string `json:"termsText"`
	ShowGSTBreakup bool    `json:"showGstBreakup"`
}

// BankView is the API's bank account details.
type BankView struct {
	AccountName   string  `json:"accountName"`
	AccountNumber string  `json:"accountNumber"`
	IFSC          string  `json:"ifsc"`
	BankName      string  `json:"bankName"`
	Branch        *string `json:"branch"`
}

// PaymentView is the API's PaymentSettings schema.
type PaymentView struct {
	AcceptCash         bool      `json:"acceptCash"`
	AcceptUPI          bool      `json:"acceptUpi"`
	AcceptBankTransfer bool      `json:"acceptBankTransfer"`
	UPIID              *string   `json:"upiId"`
	UPIName            *string   `json:"upiName"`
	HasQRImage         bool      `json:"hasQrImage"`
	QRImageURL         *string   `json:"qrImageUrl"`
	Bank               *BankView `json:"bank"`
}

// SettingsView is the API's shop settings.
type SettingsView struct {
	Tax     TaxView     `json:"tax"`
	Invoice InvoiceView `json:"invoice"`
	Payment PaymentView `json:"payment"`
}

// MarketplaceView is the API's marketplace options.
type MarketplaceView struct {
	Visible         bool `json:"visible"`
	AcceptsOrders   bool `json:"acceptsOrders"`
	AcceptsRequests bool `json:"acceptsRequests"`
	OffersDelivery  bool `json:"offersDelivery"`
}

// View is the API's Shop schema.
type View struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Slug            string          `json:"slug"`
	OwnerName       string          `json:"ownerName"`
	Contact         ContactView     `json:"contact"`
	GSTIN           *string         `json:"gstin"`
	BusinessType    *string         `json:"businessType"`
	Address         AddressView     `json:"address"`
	Location        *LocationView   `json:"location"`
	ValidFrom       string          `json:"validFrom"`
	ValidTo         string          `json:"validTo"`
	Status          Status          `json:"status"`
	IsExpired       bool            `json:"isExpired"`
	IsAccessible    bool            `json:"isAccessible"`
	Owner           OwnerView       `json:"owner"`
	Settings        SettingsView    `json:"settings"`
	Marketplace     MarketplaceView `json:"marketplace"`
	SuspendedReason *string         `json:"suspendedReason"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

// SummaryAddressView is the address subset in ShopSummary.
type SummaryAddressView struct {
	City     string `json:"city"`
	District string `json:"district"`
	State    string `json:"state"`
	PinCode  string `json:"pinCode"`
}

// SummaryOwnerView is the owner subset in ShopSummary.
type SummaryOwnerView struct {
	Name             string           `json:"name"`
	Email            string           `json:"email"`
	InvitationStatus InvitationStatus `json:"invitationStatus"`
}

// SummaryView is the API's ShopSummary schema (admin lists).
type SummaryView struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	OwnerName string             `json:"ownerName"`
	Address   SummaryAddressView `json:"address"`
	Contact   ContactView        `json:"contact"`
	Status    Status             `json:"status"`
	IsExpired bool               `json:"isExpired"`
	ValidFrom string             `json:"validFrom"`
	ValidTo   string             `json:"validTo"`
	Owner     SummaryOwnerView   `json:"owner"`
	CreatedAt time.Time          `json:"createdAt"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// publicStatus maps the legacy pending_setup state to active for clients.
func publicStatus(s Status) Status {
	if s == StatusPendingSetup {
		return StatusActive
	}
	return s
}

func ownerStatusOrDefault(o OwnerState) InvitationStatus {
	if o.InvitationStatus == "" {
		return InvitationExpired
	}
	return o.InvitationStatus
}

// ToView renders the API's Shop schema for the given day.
func ToView(s Shop, owner OwnerState, today string) View {
	v := View{
		ID:           s.ID.Hex(),
		Name:         s.Name,
		Slug:         s.Slug,
		OwnerName:    s.OwnerName,
		Contact:      ContactView{Phone: strPtr(s.Contact.Phone), Email: strPtr(s.Contact.Email)},
		GSTIN:        strPtr(s.GSTIN),
		BusinessType: strPtr(s.BusinessType),
		Address: AddressView{
			Line1: s.Address.Line1, Line2: strPtr(s.Address.Line2), City: s.Address.City,
			District: s.Address.District, State: s.Address.State, PinCode: s.Address.PinCode,
		},
		ValidFrom:    s.ValidFrom,
		ValidTo:      s.ValidTo,
		Status:       publicStatus(s.Status),
		IsExpired:    IsExpired(s, today),
		IsAccessible: Evaluate(s, today).Access == AccessOK,
		Owner: OwnerView{
			Name: s.OwnerName, Email: s.Owner.Email, Phone: strPtr(s.Owner.Phone),
			InvitationStatus: ownerStatusOrDefault(owner),
		},
		Settings: SettingsView{
			Tax: TaxView(s.Settings.Tax),
			Invoice: InvoiceView{
				Prefix: s.Settings.Invoice.Prefix, FooterNote: strPtr(s.Settings.Invoice.FooterNote),
				TermsText: strPtr(s.Settings.Invoice.TermsText), ShowGSTBreakup: s.Settings.Invoice.ShowGSTBreakup,
			},
			Payment: paymentView(s.ID, s.Settings.Payment),
		},
		Marketplace:     MarketplaceView(s.Marketplace),
		SuspendedReason: strPtr(s.SuspendedReason),
		CreatedAt:       s.CreatedAt.UTC(),
		UpdatedAt:       s.UpdatedAt.UTC(),
	}
	if v.Settings.Invoice.Prefix == "" {
		v.Settings.Invoice.Prefix = DefaultSettings("").Invoice.Prefix
	}
	if s.Location != nil {
		if lat, lng, ok := s.Location.LatLng(); ok {
			v.Location = &LocationView{Lat: lat, Lng: lng}
		}
	}
	if owner.UserID != nil {
		id := owner.UserID.Hex()
		v.Owner.UserID = &id
	}
	return v
}

func paymentView(shopID bson.ObjectID, p PaymentSettings) PaymentView {
	v := PaymentView{
		AcceptCash: p.AcceptCash, AcceptUPI: p.AcceptUPI, AcceptBankTransfer: p.AcceptBankTransfer,
		UPIID: strPtr(p.UPIID), UPIName: strPtr(p.UPIName), HasQRImage: p.HasQRImage,
	}
	if p.HasQRImage {
		u := QRImagePath(shopID)
		v.QRImageURL = &u
	}
	if p.Bank != nil {
		v.Bank = &BankView{
			AccountName: p.Bank.AccountName, AccountNumber: p.Bank.AccountNumber, IFSC: p.Bank.IFSC,
			BankName: p.Bank.BankName, Branch: strPtr(p.Bank.Branch),
		}
	}
	return v
}

// ToSummaryView renders the API's ShopSummary schema for the given day.
func ToSummaryView(s Shop, owner OwnerState, today string) SummaryView {
	return SummaryView{
		ID:        s.ID.Hex(),
		Name:      s.Name,
		OwnerName: s.OwnerName,
		Address:   SummaryAddressView{City: s.Address.City, District: s.Address.District, State: s.Address.State, PinCode: s.Address.PinCode},
		Contact:   ContactView{Phone: strPtr(s.Contact.Phone), Email: strPtr(s.Contact.Email)},
		Status:    publicStatus(s.Status),
		IsExpired: IsExpired(s, today),
		ValidFrom: s.ValidFrom,
		ValidTo:   s.ValidTo,
		Owner:     SummaryOwnerView{Name: s.OwnerName, Email: s.Owner.Email, InvitationStatus: ownerStatusOrDefault(owner)},
		CreatedAt: s.CreatedAt.UTC(),
	}
}
