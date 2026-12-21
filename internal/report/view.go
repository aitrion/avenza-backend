package report

import (
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/billing"
)

// ---- dashboards ----

// SalesView is a period's sales total.
type SalesView struct {
	SalesPaise int64 `json:"salesPaise"`
}

// SalesCountView is a period's sales total and bill count.
type SalesCountView struct {
	SalesPaise int64 `json:"salesPaise"`
	BillCount  int64 `json:"billCount"`
}

// TodayView is today's sales, bill count and money collected.
type TodayView struct {
	SalesPaise     int64 `json:"salesPaise"`
	BillCount      int64 `json:"billCount"`
	CollectedPaise int64 `json:"collectedPaise"`
}

// CustomersView counts shop customers.
type CustomersView struct {
	Total        int64 `json:"total"`
	NewThisMonth int64 `json:"newThisMonth"`
}

// KhataView is the shop's pending khata.
type KhataView struct {
	TotalPendingPaise int64 `json:"totalPendingPaise"`
	CustomersWithDue  int64 `json:"customersWithDue"`
}

// StockView is the shop's stock summary.
type StockView struct {
	Products        int64 `json:"products"`
	TotalUnits      int64 `json:"totalUnits"`
	LowStockCount   int64 `json:"lowStockCount"`
	OutOfStockCount int64 `json:"outOfStockCount"`
}

// LowStockItem is a product that is low or out of stock.
type LowStockItem struct {
	ProductID         string `json:"productId"`
	Name              string `json:"name"`
	Available         int64  `json:"available"`
	LowStockThreshold int64  `json:"lowStockThreshold"`
}

// OrdersView counts open online orders by status (zeros until M6).
type OrdersView struct {
	Placed    int64 `json:"placed"`
	Accepted  int64 `json:"accepted"`
	Preparing int64 `json:"preparing"`
	Ready     int64 `json:"ready"`
}

// RecentOrder is an online order on the dashboard (filled in M6).
type RecentOrder struct {
	ID              string    `json:"id"`
	OrderNumber     string    `json:"orderNumber"`
	CustomerName    string    `json:"customerName"`
	Status          string    `json:"status"`
	GrandTotalPaise int64     `json:"grandTotalPaise"`
	CreatedAt       time.Time `json:"createdAt"`
}

// DayView is one day's completed sales.
type DayView struct {
	Date       string `json:"date"`
	SalesPaise int64  `json:"salesPaise"`
	BillCount  int64  `json:"billCount"`
}

// TopProduct is a best-selling product this month.
type TopProduct struct {
	ProductID  string `json:"productId"`
	Name       string `json:"name"`
	Quantity   int64  `json:"quantity"`
	SalesPaise int64  `json:"salesPaise"`
}

// TopCustomer is a top customer this month.
type TopCustomer struct {
	ShopCustomerID string  `json:"shopCustomerId"`
	Name           string  `json:"name"`
	Phone          *string `json:"phone"`
	BillCount      int64   `json:"billCount"`
	SalesPaise     int64   `json:"salesPaise"`
}

// Dashboard is GET /shops/{shopId}/dashboard.
type Dashboard struct {
	Today           TodayView             `json:"today"`
	Yesterday       SalesView             `json:"yesterday"`
	Week            SalesCountView        `json:"week"`
	Month           SalesCountView        `json:"month"`
	LastMonthToDate SalesView             `json:"lastMonthToDate"`
	AllTime         SalesCountView        `json:"allTime"`
	Customers       CustomersView         `json:"customers"`
	Khata           KhataView             `json:"khata"`
	Stock           StockView             `json:"stock"`
	LowStock        []LowStockItem        `json:"lowStock"`
	RecentBills     []billing.SummaryView `json:"recentBills"`
	Orders          OrdersView            `json:"orders"`
	RecentOrders    []RecentOrder         `json:"recentOrders"`
	Daily           []DayView             `json:"daily"`
	TopProducts     []TopProduct          `json:"topProducts"`
	TopCustomers    []TopCustomer         `json:"topCustomers"`
}

// MyDashboard is GET /shops/{shopId}/dashboard/me (the caller's own bills).
type MyDashboard struct {
	Today       SalesCountView        `json:"today"`
	Month       SalesCountView        `json:"month"`
	RecentBills []billing.SummaryView `json:"recentBills"`
	Daily       []DayView             `json:"daily"`
}

// ---- reports ----

// Report is a report's JSON data that can also be downloaded as CSV.
type Report interface {
	// Name is the report's path segment (sales, products, ...).
	Name() string
	// Period is the range the CSV filename names.
	Period() Range
	// Table is the CSV form.
	Table() Table
}

// RangeView echoes the resolved date range (additive to the contract:
// it tells the client which range a default covered).
type RangeView struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Period returns the range.
func (r RangeView) Period() Range { return Range(r) }

func rangeView(r Range) RangeView { return RangeView(r) }

// SalesTotals are the sales report's amounts.
type SalesTotals struct {
	BillCount     int64 `json:"billCount"`
	GrossPaise    int64 `json:"grossPaise"`
	DiscountPaise int64 `json:"discountPaise"`
	TaxPaise      int64 `json:"taxPaise"`
	NetPaise      int64 `json:"netPaise"`
	PaidPaise     int64 `json:"paidPaise"`
	DuePaise      int64 `json:"duePaise"`
}

func (t *SalesTotals) add(o SalesTotals) {
	t.BillCount += o.BillCount
	t.GrossPaise += o.GrossPaise
	t.DiscountPaise += o.DiscountPaise
	t.TaxPaise += o.TaxPaise
	t.NetPaise += o.NetPaise
	t.PaidPaise += o.PaidPaise
	t.DuePaise += o.DuePaise
}

func (t SalesTotals) cells() []string {
	return []string{Int(t.BillCount), Money(t.GrossPaise), Money(t.DiscountPaise), Money(t.TaxPaise),
		Money(t.NetPaise), Money(t.PaidPaise), Money(t.DuePaise)}
}

// SalesRow is one day or month.
type SalesRow struct {
	Period string `json:"period"`
	SalesTotals
}

// SalesReport is GET /reports/sales.
type SalesReport struct {
	RangeView
	GroupBy string      `json:"groupBy"`
	Rows    []SalesRow  `json:"rows"`
	Totals  SalesTotals `json:"totals"`
}

// Name implements Report.
func (SalesReport) Name() string { return "sales" }

// Table implements Report.
func (r SalesReport) Table() Table {
	t := Table{Header: []string{"Period", "Bills", "Gross (INR)", "Discount (INR)", "Tax (INR)", "Net (INR)", "Paid (INR)", "Due (INR)"}}
	for _, row := range r.Rows {
		t.Rows = append(t.Rows, append([]string{row.Period}, row.cells()...))
	}
	t.Rows = append(t.Rows, append([]string{"Total"}, r.Totals.cells()...))
	return t
}

// ProductRow is one product's sales.
type ProductRow struct {
	ProductID    string  `json:"productId"`
	Name         string  `json:"name"`
	SKU          string  `json:"sku"`
	CategoryName *string `json:"categoryName"`
	Quantity     int64   `json:"quantity"`
	FreeQuantity int64   `json:"freeQuantity"`
	SalesPaise   int64   `json:"salesPaise"`
	TaxPaise     int64   `json:"taxPaise"`
	CostPaise    *int64  `json:"costPaise"`
	ProfitPaise  *int64  `json:"profitPaise"`
}

// ProductTotals are the products report's totals.
type ProductTotals struct {
	Quantity     int64  `json:"quantity"`
	FreeQuantity int64  `json:"freeQuantity"`
	SalesPaise   int64  `json:"salesPaise"`
	TaxPaise     int64  `json:"taxPaise"`
	CostPaise    *int64 `json:"costPaise"`
	ProfitPaise  *int64 `json:"profitPaise"`
}

// ProductsReport is GET /reports/products.
type ProductsReport struct {
	RangeView
	Rows   []ProductRow  `json:"rows"`
	Totals ProductTotals `json:"totals"`
}

// Name implements Report.
func (ProductsReport) Name() string { return "products" }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Table implements Report.
func (r ProductsReport) Table() Table {
	t := Table{Header: []string{"Product", "SKU", "Category", "Quantity", "Free quantity", "Sales (INR)", "Tax (INR)", "Cost (INR)", "Profit (INR)"}}
	for _, row := range r.Rows {
		t.Rows = append(t.Rows, []string{Text(row.Name), Text(row.SKU), Text(deref(row.CategoryName)), Int(row.Quantity), Int(row.FreeQuantity),
			Money(row.SalesPaise), Money(row.TaxPaise), MoneyPtr(row.CostPaise), MoneyPtr(row.ProfitPaise)})
	}
	tt := r.Totals
	t.Rows = append(t.Rows, []string{"Total", "", "", Int(tt.Quantity), Int(tt.FreeQuantity), Money(tt.SalesPaise), Money(tt.TaxPaise),
		MoneyPtr(tt.CostPaise), MoneyPtr(tt.ProfitPaise)})
	return t
}

// EmployeeTotals are a member's (or everyone's) bill figures.
type EmployeeTotals struct {
	BillCount      int64 `json:"billCount"`
	SalesPaise     int64 `json:"salesPaise"`
	AvgBillPaise   int64 `json:"avgBillPaise"`
	CancelledCount int64 `json:"cancelledCount"`
}

func (t EmployeeTotals) cells() []string {
	return []string{Int(t.BillCount), Money(t.SalesPaise), Money(t.AvgBillPaise), Int(t.CancelledCount)}
}

// EmployeeRow is one member's bills.
type EmployeeRow struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
	EmployeeTotals
}

// EmployeesReport is GET /reports/employees.
type EmployeesReport struct {
	RangeView
	Rows   []EmployeeRow  `json:"rows"`
	Totals EmployeeTotals `json:"totals"`
}

// Name implements Report.
func (EmployeesReport) Name() string { return "employees" }

// Table implements Report.
func (r EmployeesReport) Table() Table {
	t := Table{Header: []string{"Employee", "Bills", "Sales (INR)", "Average bill (INR)", "Cancelled bills"}}
	for _, row := range r.Rows {
		t.Rows = append(t.Rows, append([]string{Text(row.Name)}, row.cells()...))
	}
	t.Rows = append(t.Rows, append([]string{"Total"}, r.Totals.cells()...))
	return t
}

// MethodRow is one payment method's completed bills.
type MethodRow struct {
	Method               string `json:"method"`
	BillCount            int64  `json:"billCount"`
	CollectedAtBillPaise int64  `json:"collectedAtBillPaise"`
}

// KhataCollection is one payment method's khata collections.
type KhataCollection struct {
	Method      string `json:"method"`
	AmountPaise int64  `json:"amountPaise"`
}

// PaymentTotals are the payments report's totals.
// billedPaise = collectedAtBillPaise + outstandingCreatedPaise.
type PaymentTotals struct {
	BilledPaise             int64 `json:"billedPaise"`
	CollectedAtBillPaise    int64 `json:"collectedAtBillPaise"`
	KhataCollectedPaise     int64 `json:"khataCollectedPaise"`
	OutstandingCreatedPaise int64 `json:"outstandingCreatedPaise"`
}

// PaymentsReport is GET /reports/payments.
type PaymentsReport struct {
	RangeView
	ByMethod         []MethodRow       `json:"byMethod"`
	KhataCollections []KhataCollection `json:"khataCollections"`
	Totals           PaymentTotals     `json:"totals"`
}

// Name implements Report.
func (PaymentsReport) Name() string { return "payments" }

// Table implements Report.
func (r PaymentsReport) Table() Table {
	t := Table{Header: []string{"Section", "Method", "Bills", "Amount (INR)"}}
	for _, row := range r.ByMethod {
		t.Rows = append(t.Rows, []string{"Collected at bill time", row.Method, Int(row.BillCount), Money(row.CollectedAtBillPaise)})
	}
	for _, row := range r.KhataCollections {
		t.Rows = append(t.Rows, []string{"Khata collections", row.Method, "", Money(row.AmountPaise)})
	}
	tt := r.Totals
	t.Rows = append(t.Rows,
		[]string{"Total", "Billed", "", Money(tt.BilledPaise)},
		[]string{"Total", "Collected at bill time", "", Money(tt.CollectedAtBillPaise)},
		[]string{"Total", "Khata collections", "", Money(tt.KhataCollectedPaise)},
		[]string{"Total", "Outstanding created", "", Money(tt.OutstandingCreatedPaise)},
	)
	return t
}

// TaxTotals are GST amounts.
type TaxTotals struct {
	TaxablePaise int64 `json:"taxablePaise"`
	CGSTPaise    int64 `json:"cgstPaise"`
	SGSTPaise    int64 `json:"sgstPaise"`
	TaxPaise     int64 `json:"taxPaise"`
}

func (t TaxTotals) cells() []string {
	return []string{Money(t.TaxablePaise), Money(t.CGSTPaise), Money(t.SGSTPaise), Money(t.TaxPaise)}
}

// TaxRow is one GST rate.
type TaxRow struct {
	RateBps int `json:"rateBps"`
	TaxTotals
}

// TaxReport is GET /reports/tax.
type TaxReport struct {
	RangeView
	Rows   []TaxRow  `json:"rows"`
	Totals TaxTotals `json:"totals"`
}

// Name implements Report.
func (TaxReport) Name() string { return "tax" }

// Table implements Report.
func (r TaxReport) Table() Table {
	t := Table{Header: []string{"GST rate (%)", "Taxable (INR)", "CGST (INR)", "SGST (INR)", "Total tax (INR)"}}
	for _, row := range r.Rows {
		t.Rows = append(t.Rows, append([]string{Percent(row.RateBps)}, row.cells()...))
	}
	t.Rows = append(t.Rows, append([]string{"Total"}, r.Totals.cells()...))
	return t
}

// InventoryRow is one product's stock and movement in the period.
type InventoryRow struct {
	ProductID          string  `json:"productId"`
	Name               string  `json:"name"`
	SKU                string  `json:"sku"`
	CategoryName       *string `json:"categoryName"`
	Available          int64   `json:"available"`
	LowStockThreshold  int64   `json:"lowStockThreshold"`
	State              string  `json:"state"`
	InQuantity         int64   `json:"inQuantity"`
	OutQuantity        int64   `json:"outQuantity"`
	PurchasePricePaise *int64  `json:"purchasePricePaise"`
	StockValuePaise    *int64  `json:"stockValuePaise"`
	// Status is additive: "active" or "inactive" (inactive products are
	// listed for their stock but left out of the low/out counts).
	Status string `json:"status"`
}

// InventoryTotals are the inventory report's totals.
type InventoryTotals struct {
	Products        int64  `json:"products"`
	TotalUnits      int64  `json:"totalUnits"`
	StockValuePaise *int64 `json:"stockValuePaise"`
	LowStockCount   int64  `json:"lowStockCount"`
	OutOfStockCount int64  `json:"outOfStockCount"`
}

// InventoryReport is GET /reports/inventory.
type InventoryReport struct {
	RangeView
	Rows   []InventoryRow  `json:"rows"`
	Totals InventoryTotals `json:"totals"`
}

// Name implements Report.
func (InventoryReport) Name() string { return "inventory" }

// Table implements Report.
func (r InventoryReport) Table() Table {
	t := Table{Header: []string{"Product", "SKU", "Category", "Status", "Available", "Low stock threshold", "State",
		"In", "Out", "Purchase price (INR)", "Stock value (INR)"}}
	for _, row := range r.Rows {
		t.Rows = append(t.Rows, []string{Text(row.Name), Text(row.SKU), Text(deref(row.CategoryName)), row.Status, Int(row.Available),
			Int(row.LowStockThreshold), row.State, Int(row.InQuantity), Int(row.OutQuantity),
			MoneyPtr(row.PurchasePricePaise), MoneyPtr(row.StockValuePaise)})
	}
	t.Rows = append(t.Rows, []string{"Total", "", "", "", "", "", "", "", "", "", MoneyPtr(r.Totals.StockValuePaise)})
	return t
}

// KhataRow is one customer with a pending balance.
type KhataRow struct {
	ShopCustomerID string     `json:"shopCustomerId"`
	Name           string     `json:"name"`
	Phone          *string    `json:"phone"`
	BalancePaise   int64      `json:"balancePaise"`
	LastPaymentAt  *time.Time `json:"lastPaymentAt"`
	OldestDueDate  *string    `json:"oldestDueDate"`
}

// KhataTotals are the pending khata totals.
type KhataTotals struct {
	TotalPendingPaise int64 `json:"totalPendingPaise"`
	CustomersWithDue  int64 `json:"customersWithDue"`
}

// KhataReport is GET /reports/khata (as of now; from/to are today).
type KhataReport struct {
	RangeView
	Rows   []KhataRow  `json:"rows"`
	Totals KhataTotals `json:"totals"`
}

// Name implements Report.
func (KhataReport) Name() string { return "khata" }

// Table implements Report.
func (r KhataReport) Table() Table {
	t := Table{Header: []string{"Customer", "Phone", "Balance (INR)", "Last payment", "Oldest due date"}}
	for _, row := range r.Rows {
		t.Rows = append(t.Rows, []string{Text(row.Name), Text(deref(row.Phone)), Money(row.BalancePaise), Timestamp(row.LastPaymentAt), deref(row.OldestDueDate)})
	}
	t.Rows = append(t.Rows, []string{"Total (" + Int(r.Totals.CustomersWithDue) + " customers)", "", Money(r.Totals.TotalPendingPaise), "", ""})
	return t
}
