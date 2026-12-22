package order

import (
	"time"
)

// CustomerView is the order's customer.
type CustomerView struct {
	UserID string  `json:"userId"`
	Name   string  `json:"name"`
	Phone  *string `json:"phone"`
	Email  string  `json:"email"`
}

// ItemView is one order line (OrderItem).
type ItemView struct {
	ProductID      string  `json:"productId"`
	Name           string  `json:"name"`
	Unit           string  `json:"unit"`
	PackSize       *string `json:"packSize"`
	Quantity       int64   `json:"quantity"`
	UnitPricePaise int64   `json:"unitPricePaise"`
	TaxRateBps     int     `json:"taxRateBps"`
	TotalPaise     int64   `json:"totalPaise"`
}

// TotalsView is the order's totals.
type TotalsView struct {
	SubtotalPaise   int64 `json:"subtotalPaise"`
	TaxPaise        int64 `json:"taxPaise"`
	GrandTotalPaise int64 `json:"grandTotalPaise"`
}

// PaymentView is the order's payment.
type PaymentView struct {
	Mode            string     `json:"mode"`
	Status          string     `json:"status"`
	Reference       *string    `json:"reference"`
	Method          *string    `json:"method"`
	ConfirmedAt     *time.Time `json:"confirmedAt"`
	ConfirmedByName *string    `json:"confirmedByName"`
	PaidAt          *time.Time `json:"paidAt"`
}

// HistoryView is one statusHistory entry.
type HistoryView struct {
	Status string    `json:"status"`
	At     time.Time `json:"at"`
	ByName *string   `json:"byName"`
	Note   *string   `json:"note"`
}

// View is the API representation of an order (Order). A preview has id,
// orderNumber, status and reservationExpiresAt null.
type View struct {
	ID                   *string       `json:"id"`
	OrderNumber          *string       `json:"orderNumber"`
	ShopID               string        `json:"shopId"`
	ShopName             string        `json:"shopName"`
	Customer             CustomerView  `json:"customer"`
	Fulfilment           string        `json:"fulfilment"`
	DeliveryAddress      *string       `json:"deliveryAddress"`
	Items                []ItemView    `json:"items"`
	Totals               TotalsView    `json:"totals"`
	Payment              PaymentView   `json:"payment"`
	Status               *string       `json:"status"`
	StatusHistory        []HistoryView `json:"statusHistory"`
	Note                 *string       `json:"note"`
	ReservationExpiresAt *time.Time    `json:"reservationExpiresAt"`
	BillID               *string       `json:"billId"`
	CreatedAt            time.Time     `json:"createdAt"`
	UpdatedAt            time.Time     `json:"updatedAt"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ToView converts an order (or a preview) to its API representation.
func ToView(o Order) View {
	v := View{
		ShopID: o.ShopID.Hex(), ShopName: o.ShopName,
		Customer: CustomerView{
			UserID: o.Customer.UserID.Hex(), Name: o.Customer.Name, Phone: optional(o.Customer.Phone), Email: o.Customer.Email,
		},
		Fulfilment: o.Fulfilment, DeliveryAddress: optional(o.DeliveryAddress),
		Items: make([]ItemView, 0, len(o.Items)),
		Totals: TotalsView{
			SubtotalPaise: o.Totals.SubtotalPaise, TaxPaise: o.Totals.TaxPaise, GrandTotalPaise: o.Totals.GrandTotalPaise,
		},
		Payment: PaymentView{
			Mode: o.Payment.Mode, Status: o.Payment.Status, Reference: optional(o.Payment.Reference),
			Method: optional(o.Payment.Method), ConfirmedAt: o.Payment.ConfirmedAt, PaidAt: o.Payment.PaidAt,
		},
		Status: optional(string(o.Status)), StatusHistory: make([]HistoryView, 0, len(o.StatusHistory)),
		Note: optional(o.Note), ReservationExpiresAt: o.ReservationExpiresAt,
		CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt,
	}
	if !o.ID.IsZero() {
		v.ID = optional(o.ID.Hex())
		v.OrderNumber = optional(o.OrderNumber)
	}
	if o.BillID != nil {
		v.BillID = optional(o.BillID.Hex())
	}
	if o.Payment.ConfirmedBy != nil {
		v.Payment.ConfirmedByName = optional(o.Payment.ConfirmedBy.Name)
	}
	for _, it := range o.Items {
		v.Items = append(v.Items, ItemView{
			ProductID: it.ProductID.Hex(), Name: it.Name, Unit: it.Unit, PackSize: optional(it.PackSize),
			Quantity: it.Quantity, UnitPricePaise: it.UnitPricePaise, TaxRateBps: it.TaxRateBps, TotalPaise: it.TotalPaise,
		})
	}
	for _, h := range o.StatusHistory {
		hv := HistoryView{Status: string(h.Status), At: h.At, Note: optional(h.Note)}
		if h.By != nil {
			hv.ByName = optional(h.By.Name)
		}
		v.StatusHistory = append(v.StatusHistory, hv)
	}
	return v
}

// ToViews converts orders.
func ToViews(os []Order) []View {
	out := make([]View, 0, len(os))
	for _, o := range os {
		out = append(out, ToView(o))
	}
	return out
}

// Counts is the counts block of the shop order list: every status, zero
// when there are none (expired is additive to the contract).
type Counts struct {
	Placed    int64 `json:"placed"`
	Accepted  int64 `json:"accepted"`
	Preparing int64 `json:"preparing"`
	Ready     int64 `json:"ready"`
	Completed int64 `json:"completed"`
	Rejected  int64 `json:"rejected"`
	Cancelled int64 `json:"cancelled"`
	Expired   int64 `json:"expired"`
}

// ToCounts converts counts by status.
func ToCounts(m map[Status]int64) Counts {
	return Counts{
		Placed: m[StatusPlaced], Accepted: m[StatusAccepted], Preparing: m[StatusPreparing], Ready: m[StatusReady],
		Completed: m[StatusCompleted], Rejected: m[StatusRejected], Cancelled: m[StatusCancelled], Expired: m[StatusExpired],
	}
}
