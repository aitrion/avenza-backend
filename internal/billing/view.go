package billing

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// ActorView is a user snapshot.
type ActorView struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
}

// CustomerView is the API's BillCustomer schema.
type CustomerView struct {
	ShopCustomerID *string `json:"shopCustomerId"`
	Name           string  `json:"name"`
	Phone          *string `json:"phone"`
	Address        *string `json:"address"`
	GSTIN          *string `json:"gstin"`
}

// ItemView is the API's BillItem schema.
type ItemView struct {
	ProductID      string  `json:"productId"`
	Name           string  `json:"name"`
	SKU            string  `json:"sku"`
	HSNCode        *string `json:"hsnCode"`
	Unit           string  `json:"unit"`
	BatchNo        *string `json:"batchNo"`
	ExpiryDate     *string `json:"expiryDate"`
	Quantity       int64   `json:"quantity"`
	FreeQuantity   int64   `json:"freeQuantity"`
	UnitPricePaise int64   `json:"unitPricePaise"`
	MRPPaise       *int64  `json:"mrpPaise"`
	DiscountPaise  int64   `json:"discountPaise"`
	TaxRateBps     int     `json:"taxRateBps"`
	TaxablePaise   int64   `json:"taxablePaise"`
	TaxPaise       int64   `json:"taxPaise"`
	CGSTPaise      int64   `json:"cgstPaise"`
	SGSTPaise      int64   `json:"sgstPaise"`
	TotalPaise     int64   `json:"totalPaise"`
	// Additive: barcode, pack size and the list price at bill time.
	Barcode        *string `json:"barcode"`
	PackSize       *string `json:"packSize"`
	ListPricePaise int64   `json:"listPricePaise"`
}

// TotalsView is the API's BillTotals schema.
type TotalsView struct {
	SubtotalPaise   int64 `json:"subtotalPaise"`
	DiscountPaise   int64 `json:"discountPaise"`
	TaxablePaise    int64 `json:"taxablePaise"`
	TaxPaise        int64 `json:"taxPaise"`
	CGSTPaise       int64 `json:"cgstPaise"`
	SGSTPaise       int64 `json:"sgstPaise"`
	RoundOffPaise   int64 `json:"roundOffPaise"`
	GrandTotalPaise int64 `json:"grandTotalPaise"`
}

// TaxRowView is one taxBreakdown row.
type TaxRowView struct {
	RateBps      int   `json:"rateBps"`
	TaxablePaise int64 `json:"taxablePaise"`
	CGSTPaise    int64 `json:"cgstPaise"`
	SGSTPaise    int64 `json:"sgstPaise"`
	TaxPaise     int64 `json:"taxPaise"`
}

// DiscountView is the bill-level discount.
type DiscountView struct {
	Type  string `json:"type"`
	Value int64  `json:"value"`
}

// PaymentView is the API's BillPayment schema.
type PaymentView struct {
	Method    string  `json:"method"`
	PaidPaise int64   `json:"paidPaise"`
	DuePaise  int64   `json:"duePaise"`
	Status    string  `json:"status"`
	Reference *string `json:"reference"`
	// PaidAtBillPaise is what was paid at the counter (additive).
	PaidAtBillPaise int64 `json:"paidAtBillPaise"`
}

// SellerInvoiceView is Seller.invoice.
type SellerInvoiceView struct {
	FooterNote     *string `json:"footerNote"`
	TermsText      *string `json:"termsText"`
	ShowGSTBreakup bool    `json:"showGstBreakup"`
}

// SellerBankView is Seller.payment.bank.
type SellerBankView struct {
	AccountName   string  `json:"accountName"`
	AccountNumber string  `json:"accountNumber"`
	IFSC          string  `json:"ifsc"`
	BankName      string  `json:"bankName"`
	Branch        *string `json:"branch"`
}

// SellerPaymentView is Seller.payment (additive): how to pay the shop.
type SellerPaymentView struct {
	UPIID      *string         `json:"upiId"`
	UPIName    *string         `json:"upiName"`
	HasQRImage bool            `json:"hasQrImage"`
	QRImageURL *string         `json:"qrImageUrl"`
	Bank       *SellerBankView `json:"bank"`
}

// SellerView is the API's Seller schema.
type SellerView struct {
	Name    string            `json:"name"`
	Address shop.AddressView  `json:"address"`
	Phone   *string           `json:"phone"`
	Email   *string           `json:"email"`
	GSTIN   *string           `json:"gstin"`
	Invoice SellerInvoiceView `json:"invoice"`
	Payment SellerPaymentView `json:"payment"`
}

// View is the API's Bill schema. ID and InvoiceNumber are null in a preview.
type View struct {
	ID            *string       `json:"id"`
	InvoiceNumber *string       `json:"invoiceNumber"`
	FinancialYear string        `json:"financialYear"`
	BillDate      string        `json:"billDate"`
	Status        Status        `json:"status"`
	Customer      CustomerView  `json:"customer"`
	Items         []ItemView    `json:"items"`
	Totals        TotalsView    `json:"totals"`
	TaxBreakdown  []TaxRowView  `json:"taxBreakdown"`
	Discount      *DiscountView `json:"discount"`
	Payment       PaymentView   `json:"payment"`
	Seller        SellerView    `json:"seller"`
	CreatedBy     ActorView     `json:"createdBy"`
	Notes         *string       `json:"notes"`
	CancelledBy   *ActorView    `json:"cancelledBy"`
	CancelReason  *string       `json:"cancelReason"`
	CancelledAt   *time.Time    `json:"cancelledAt"`
	OrderID       *string       `json:"orderId"`
	CreatedAt     time.Time     `json:"createdAt"`
	// Additive: the tax mode used.
	GSTRegistered    bool `json:"gstRegistered"`
	PricesIncludeTax bool `json:"pricesIncludeTax"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func idPtr(id *bson.ObjectID) *string {
	if id == nil || id.IsZero() {
		return nil
	}
	h := id.Hex()
	return &h
}

// ToView renders a bill (a preview when b.ID is zero).
func ToView(b Bill) View {
	items := make([]ItemView, 0, len(b.Items))
	for _, it := range b.Items {
		items = append(items, ItemView{
			ProductID: it.ProductID.Hex(), Name: it.Name, SKU: it.SKU, HSNCode: strPtr(it.HSNCode), Unit: it.Unit,
			BatchNo: strPtr(it.BatchNo), ExpiryDate: strPtr(it.ExpiryDate), Quantity: it.Quantity, FreeQuantity: it.FreeQuantity,
			UnitPricePaise: it.UnitPricePaise, MRPPaise: it.MRPPaise, DiscountPaise: it.DiscountPaise, TaxRateBps: it.TaxRateBps,
			TaxablePaise: it.TaxablePaise, TaxPaise: it.TaxPaise, CGSTPaise: it.CGSTPaise, SGSTPaise: it.SGSTPaise, TotalPaise: it.TotalPaise,
			Barcode: strPtr(it.Barcode), PackSize: strPtr(it.PackSize), ListPricePaise: it.ListPricePaise,
		})
	}
	rows := make([]TaxRowView, 0, len(b.TaxBreakdown))
	for _, r := range b.TaxBreakdown {
		rows = append(rows, TaxRowView(r))
	}
	var discount *DiscountView
	if b.Discount != nil {
		discount = &DiscountView{Type: b.Discount.Type, Value: b.Discount.Value}
	}
	sp := b.Seller.Payment
	payment := SellerPaymentView{UPIID: strPtr(sp.UPIID), UPIName: strPtr(sp.UPIName), HasQRImage: sp.HasQRImage}
	if sp.HasQRImage {
		u := "/api/v1/shops/" + b.ShopID.Hex() + "/settings/payment/qr"
		payment.QRImageURL = &u
	}
	if bk := sp.Bank; bk != nil {
		payment.Bank = &SellerBankView{AccountName: bk.AccountName, AccountNumber: bk.AccountNumber, IFSC: bk.IFSC, BankName: bk.BankName, Branch: strPtr(bk.Branch)}
	}
	a := b.Seller.Address
	v := View{
		ID: idPtr(&b.ID), InvoiceNumber: strPtr(b.InvoiceNumber), FinancialYear: b.FinancialYear, BillDate: b.BillDate, Status: b.Status,
		Customer: CustomerView{
			ShopCustomerID: idPtr(b.Customer.ShopCustomerID), Name: b.Customer.Name, Phone: strPtr(b.Customer.Phone),
			Address: strPtr(b.Customer.Address), GSTIN: strPtr(b.Customer.GSTIN),
		},
		Items: items, Totals: TotalsView(b.Totals), TaxBreakdown: rows, Discount: discount,
		Payment: PaymentView{
			Method: b.Payment.Method, PaidPaise: b.Payment.PaidPaise, DuePaise: b.Payment.DuePaise, Status: b.Payment.Status,
			Reference: strPtr(b.Payment.Reference), PaidAtBillPaise: b.Payment.PaidAtBillPaise,
		},
		Seller: SellerView{
			Name: b.Seller.Name,
			Address: shop.AddressView{
				Line1: a.Line1, Line2: strPtr(a.Line2), City: a.City, District: a.District, State: a.State, PinCode: a.PinCode,
			},
			Phone: strPtr(b.Seller.Phone), Email: strPtr(b.Seller.Email), GSTIN: strPtr(b.Seller.GSTIN),
			Invoice: SellerInvoiceView{
				FooterNote: strPtr(b.Seller.Invoice.FooterNote), TermsText: strPtr(b.Seller.Invoice.TermsText),
				ShowGSTBreakup: b.Seller.Invoice.ShowGSTBreakup,
			},
			Payment: payment,
		},
		CreatedBy: ActorView{UserID: b.CreatedBy.UserID.Hex(), Name: b.CreatedBy.Name},
		Notes:     strPtr(b.Notes), CancelReason: strPtr(b.CancelReason), OrderID: idPtr(b.OrderID),
		CreatedAt: b.CreatedAt.UTC(), GSTRegistered: b.GSTRegistered, PricesIncludeTax: b.PricesIncludeTax,
	}
	if b.CancelledBy != nil {
		v.CancelledBy = &ActorView{UserID: b.CancelledBy.UserID.Hex(), Name: b.CancelledBy.Name}
	}
	if b.CancelledAt != nil {
		t := b.CancelledAt.UTC()
		v.CancelledAt = &t
	}
	return v
}

// SummaryCustomerView is BillSummary.customer.
type SummaryCustomerView struct {
	Name  string  `json:"name"`
	Phone *string `json:"phone"`
}

// SummaryPaymentView is BillSummary.payment.
type SummaryPaymentView struct {
	Method    string `json:"method"`
	PaidPaise int64  `json:"paidPaise"`
	DuePaise  int64  `json:"duePaise"`
	Status    string `json:"status"`
}

// SummaryView is the API's BillSummary schema.
type SummaryView struct {
	ID              string              `json:"id"`
	InvoiceNumber   string              `json:"invoiceNumber"`
	BillDate        string              `json:"billDate"`
	Status          Status              `json:"status"`
	Customer        SummaryCustomerView `json:"customer"`
	ItemCount       int                 `json:"itemCount"`
	GrandTotalPaise int64               `json:"grandTotalPaise"`
	Payment         SummaryPaymentView  `json:"payment"`
	CreatedBy       ActorView           `json:"createdBy"`
	CreatedAt       time.Time           `json:"createdAt"`
	// ShopCustomerID is additive.
	ShopCustomerID *string `json:"shopCustomerId"`
}

// ToSummaryView renders a bill as a list row.
func ToSummaryView(b Bill) SummaryView {
	return SummaryView{
		ID: b.ID.Hex(), InvoiceNumber: b.InvoiceNumber, BillDate: b.BillDate, Status: b.Status,
		Customer:  SummaryCustomerView{Name: b.Customer.Name, Phone: strPtr(b.Customer.Phone)},
		ItemCount: len(b.Items), GrandTotalPaise: b.Totals.GrandTotalPaise,
		Payment:   SummaryPaymentView{Method: b.Payment.Method, PaidPaise: b.Payment.PaidPaise, DuePaise: b.Payment.DuePaise, Status: b.Payment.Status},
		CreatedBy: ActorView{UserID: b.CreatedBy.UserID.Hex(), Name: b.CreatedBy.Name}, CreatedAt: b.CreatedAt.UTC(),
		ShopCustomerID: idPtr(b.Customer.ShopCustomerID),
	}
}

// ToSummaryViews renders list rows.
func ToSummaryViews(bills []Bill) []SummaryView {
	out := make([]SummaryView, 0, len(bills))
	for _, b := range bills {
		out = append(out, ToSummaryView(b))
	}
	return out
}
