package customer

import "time"

// StatsView is the API's ShopCustomer.stats.
type StatsView struct {
	BillCount        int64      `json:"billCount"`
	TotalBilledPaise int64      `json:"totalBilledPaise"`
	LastPurchaseAt   *time.Time `json:"lastPurchaseAt"`
}

// View is the API's ShopCustomer schema.
type View struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Phone             *string   `json:"phone"`
	Email             *string   `json:"email"`
	Address           *string   `json:"address"`
	GSTIN             *string   `json:"gstin"`
	Notes             *string   `json:"notes"`
	HasAvenzaAccount  bool      `json:"hasAvenzaAccount"`
	Stats             StatsView `json:"stats"`
	KhataBalancePaise int64     `json:"khataBalancePaise"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// ToView renders a customer.
func ToView(c Customer) View {
	return View{
		ID: c.ID.Hex(), Name: c.Name, Phone: strPtr(c.Phone), Email: strPtr(c.Email), Address: strPtr(c.Address),
		GSTIN: strPtr(c.GSTIN), Notes: strPtr(c.Notes), HasAvenzaAccount: c.UserID != nil,
		Stats: StatsView{
			BillCount: c.Stats.BillCount, TotalBilledPaise: c.Stats.TotalBilledPaise, LastPurchaseAt: utcPtr(c.Stats.LastPurchaseAt),
		},
		KhataBalancePaise: c.Khata.BalancePaise,
		CreatedAt:         c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
}

// ToViews renders customers.
func ToViews(cs []Customer) []View {
	out := make([]View, 0, len(cs))
	for _, c := range cs {
		out = append(out, ToView(c))
	}
	return out
}

// AccountView is the API's KhataAccount schema.
type AccountView struct {
	ShopCustomerID  string     `json:"shopCustomerId"`
	CustomerName    string     `json:"customerName"`
	Phone           *string    `json:"phone"`
	BalancePaise    int64      `json:"balancePaise"`
	TotalDebitPaise int64      `json:"totalDebitPaise"`
	TotalPaidPaise  int64      `json:"totalPaidPaise"`
	LastEntryAt     *time.Time `json:"lastEntryAt"`
}

// ToAccountView renders a customer's khata account.
func ToAccountView(c Customer) AccountView {
	return AccountView{
		ShopCustomerID: c.ID.Hex(), CustomerName: c.Name, Phone: strPtr(c.Phone),
		BalancePaise: c.Khata.BalancePaise, TotalDebitPaise: c.Khata.TotalDebitPaise, TotalPaidPaise: c.Khata.TotalPaidPaise,
		LastEntryAt: utcPtr(c.Khata.LastEntryAt),
	}
}
