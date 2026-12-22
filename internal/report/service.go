// Package report serves shop dashboards and reports (milestone M5). It
// owns no collection: it composes read models that the owning modules
// expose (billing, catalog, inventory, customer, khata) through the small
// interfaces below. Every figure is for the shop in the caller's tenant;
// sales count completed bills only, by billDate in Asia/Kolkata.
package report

import (
	"context"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/billing"
	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/order"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/authctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Bills reads bill aggregates (implemented by the billing service).
type Bills interface {
	DailyTotals(ctx context.Context, shopID bson.ObjectID, from, to string, createdBy *bson.ObjectID) ([]billing.DayTotal, error)
	AllTimeTotals(ctx context.Context, shopID bson.ObjectID) (billing.PeriodTotal, error)
	SalesByPeriod(ctx context.Context, shopID bson.ObjectID, from, to string, byMonth bool) ([]billing.PeriodSales, error)
	ProductSales(ctx context.Context, shopID bson.ObjectID, from, to string, limit int64) ([]billing.ProductSales, error)
	CreatorSales(ctx context.Context, shopID bson.ObjectID, from, to string) ([]billing.CreatorSales, error)
	MethodTotals(ctx context.Context, shopID bson.ObjectID, from, to string) ([]billing.MethodTotal, error)
	TaxByRate(ctx context.Context, shopID bson.ObjectID, from, to string) ([]billing.RateTotal, error)
	TopCustomers(ctx context.Context, shopID bson.ObjectID, from, to string, limit int64) ([]billing.CustomerSales, error)
	Recent(ctx context.Context, shopID bson.ObjectID, createdBy *bson.ObjectID, limit int64) ([]billing.Bill, error)
	OldestDueDates(ctx context.Context, shopID bson.ObjectID, customerIDs []bson.ObjectID) (map[bson.ObjectID]string, error)
}

// Catalog reads products and stock (implemented by the catalogue service).
type Catalog interface {
	Summary(ctx context.Context, c catalog.Caller) (catalog.SummaryView, error)
	LowStock(ctx context.Context, c catalog.Caller, limit int) ([]catalog.ProductView, error)
	ProductInfo(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]catalog.ProductInfo, error)
	StockReport(ctx context.Context, shopID bson.ObjectID) ([]catalog.StockRow, error)
}

// Stock reads stock movements (implemented by the inventory service).
type Stock interface {
	Flows(ctx context.Context, shopID bson.ObjectID, start, end time.Time) (map[bson.ObjectID]inventory.Flow, error)
}

// Customers reads shop customers (implemented by the customer service).
type Customers interface {
	Counts(ctx context.Context, shopID bson.ObjectID, since time.Time) (int64, int64, error)
	PendingTotals(ctx context.Context, shopID bson.ObjectID) (int64, int64, error)
	WithBalance(ctx context.Context, shopID bson.ObjectID) ([]customer.Customer, error)
}

// Khata reads khata collections (implemented by the khata service).
type Khata interface {
	Collected(ctx context.Context, shopID bson.ObjectID, from, to string) (int64, error)
	CollectedByMethod(ctx context.Context, shopID bson.ObjectID, from, to string) (map[string]int64, error)
	LastPayments(ctx context.Context, shopID bson.ObjectID, customerIDs []bson.ObjectID) (map[bson.ObjectID]time.Time, error)
}

// Deps are the service's collaborators.
type Deps struct {
	Bills     Bills
	Catalog   Catalog
	Stock     Stock
	Customers Customers
	Khata     Khata
	Orders    Orders
}

// Orders reads a shop's online orders for the dashboard (implemented by
// the order service). Optional: without it order counts are zeros.
type Orders interface {
	StatusCounts(ctx context.Context, shopID bson.ObjectID) (map[order.Status]int64, error)
	Recent(ctx context.Context, shopID bson.ObjectID, limit int64) ([]order.Order, error)
}

// Service builds dashboards and reports.
type Service struct {
	bills     Bills
	catalog   Catalog
	stock     Stock
	customers Customers
	khata     Khata
	orders    Orders
	now       func() time.Time
}

// NewService creates the service.
func NewService(d Deps) *Service {
	return &Service{bills: d.Bills, catalog: d.Catalog, stock: d.Stock, customers: d.Customers, khata: d.Khata, orders: d.Orders, now: time.Now}
}

// Caller is the shop member asking. ShopID comes from the tenant only.
type Caller struct {
	ShopID bson.ObjectID
	UserID bson.ObjectID
	// CanViewCost: catalog.cost.view (cost, profit, purchase price, stock value).
	CanViewCost bool
}

// CallerFrom builds the caller from the request's tenant.
func CallerFrom(t authctx.Tenant) Caller {
	return Caller{ShopID: t.ShopID, UserID: t.UserID, CanViewCost: t.Has(membership.PermCatalogCostView)}
}

// Query is a report request's raw query values.
type Query struct {
	From, To, GroupBy string
}

// Payment methods in the order reports list them.
var methods = []string{billing.MethodCash, billing.MethodUPI, billing.MethodCard, billing.MethodOther}

// orderedMethods returns the four methods, then any other method in m
// (none today), sorted.
func orderedMethods[T any](m map[string]T) []string {
	out := slices.Clone(methods)
	var extra []string
	for k := range m {
		if k != "" && !slices.Contains(methods, k) {
			extra = append(extra, k)
		}
	}
	slices.Sort(extra)
	return append(out, extra...)
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func ptr[T any](v T) *T { return &v }

// avg is total/count rounded half up (0 when count is 0).
func avg(total, count int64) int64 {
	if count <= 0 {
		return 0
	}
	if total < 0 {
		return -avg(-total, count)
	}
	return (2*total + count) / (2 * count)
}

// ---- reports ----

// Sales is the sales report: completed bills per day or month (groupBy
// "day", the default, or "month"), zero periods included.
func (s *Service) Sales(ctx context.Context, c Caller, q Query) (SalesReport, error) {
	r, err := ParseRange(q.From, q.To, s.now())
	if err != nil {
		return SalesReport{}, err
	}
	groupBy := strings.TrimSpace(q.GroupBy)
	switch groupBy {
	case "":
		groupBy = "day"
	case "day", "month":
	default:
		return SalesReport{}, validation.Field("groupBy", "oneof", "Must be day or month.")
	}
	rows, err := s.bills.SalesByPeriod(ctx, c.ShopID, r.From, r.To, groupBy == "month")
	if err != nil {
		return SalesReport{}, err
	}
	periods := r.Days()
	if groupBy == "month" {
		periods = r.Months()
	}
	return buildSales(r, groupBy, periods, rows), nil
}

func buildSales(r Range, groupBy string, periods []string, rows []billing.PeriodSales) SalesReport {
	byPeriod := make(map[string]billing.PeriodSales, len(rows))
	for _, row := range rows {
		byPeriod[row.Period] = row
	}
	out := SalesReport{RangeView: rangeView(r), GroupBy: groupBy, Rows: make([]SalesRow, 0, len(periods))}
	for _, p := range periods {
		row := byPeriod[p]
		t := SalesTotals{
			BillCount: row.BillCount, GrossPaise: row.GrossPaise, DiscountPaise: row.DiscountPaise, TaxPaise: row.TaxPaise,
			NetPaise: row.NetPaise, PaidPaise: row.PaidPaise, DuePaise: row.DuePaise,
		}
		out.Rows = append(out.Rows, SalesRow{Period: p, SalesTotals: t})
		out.Totals.add(t)
	}
	return out
}

// Products is the products report: each product sold in the range, highest
// sales first. salesPaise is the sum of line totals (incl. GST, before the
// bill's round-off). Cost is (quantity + free) × the purchase price
// recorded on the bill line, or the product's current purchase price for
// lines from before bills recorded it; null when unknown or without
// catalog.cost.view. profit = sales − tax − cost. Rows with a null cost
// are left out of the cost and profit totals.
func (s *Service) Products(ctx context.Context, c Caller, q Query) (ProductsReport, error) {
	r, err := ParseRange(q.From, q.To, s.now())
	if err != nil {
		return ProductsReport{}, err
	}
	sales, err := s.bills.ProductSales(ctx, c.ShopID, r.From, r.To, 0)
	if err != nil {
		return ProductsReport{}, err
	}
	ids := make([]bson.ObjectID, 0, len(sales))
	for _, p := range sales {
		ids = append(ids, p.ProductID)
	}
	info, err := s.catalog.ProductInfo(ctx, c.ShopID, ids)
	if err != nil {
		return ProductsReport{}, err
	}
	return buildProducts(r, c.CanViewCost, sales, info), nil
}

func buildProducts(r Range, canViewCost bool, sales []billing.ProductSales, info map[bson.ObjectID]catalog.ProductInfo) ProductsReport {
	out := ProductsReport{RangeView: rangeView(r), Rows: make([]ProductRow, 0, len(sales))}
	if canViewCost {
		out.Totals.CostPaise, out.Totals.ProfitPaise = ptr(int64(0)), ptr(int64(0))
	}
	for _, p := range sales {
		row := ProductRow{
			ProductID: p.ProductID.Hex(), Name: p.Name(), SKU: p.SKU(),
			Quantity: p.Quantity, FreeQuantity: p.FreeQuantity, SalesPaise: p.SalesPaise, TaxPaise: p.TaxPaise,
		}
		pi, known := info[p.ProductID]
		if known {
			row.Name, row.SKU, row.CategoryName = pi.Name, pi.SKU, optional(pi.CategoryName)
		}
		if canViewCost {
			if cost, ok := productCost(p, pi.PurchasePricePaise); ok {
				profit := p.SalesPaise - p.TaxPaise - cost
				row.CostPaise, row.ProfitPaise = &cost, &profit
				*out.Totals.CostPaise += cost
				*out.Totals.ProfitPaise += profit
			}
		}
		out.Rows = append(out.Rows, row)
		out.Totals.Quantity += p.Quantity
		out.Totals.FreeQuantity += p.FreeQuantity
		out.Totals.SalesPaise += p.SalesPaise
		out.Totals.TaxPaise += p.TaxPaise
	}
	return out
}

// productCost is the cost of a product's sold units: snapshot costs, plus
// the current purchase price for units without a snapshot. ok is false
// when some units have no cost at all.
func productCost(p billing.ProductSales, current *int64) (int64, bool) {
	if p.UnpricedUnits == 0 {
		return p.SnapCostPaise, true
	}
	if current == nil {
		return 0, false
	}
	return p.SnapCostPaise + p.UnpricedUnits**current, true
}

// Employees is the employees report: each member's bills dated in the
// range (completed count and sales, average bill, cancelled count).
func (s *Service) Employees(ctx context.Context, c Caller, q Query) (EmployeesReport, error) {
	r, err := ParseRange(q.From, q.To, s.now())
	if err != nil {
		return EmployeesReport{}, err
	}
	rows, err := s.bills.CreatorSales(ctx, c.ShopID, r.From, r.To)
	if err != nil {
		return EmployeesReport{}, err
	}
	out := EmployeesReport{RangeView: rangeView(r), Rows: make([]EmployeeRow, 0, len(rows))}
	for _, row := range rows {
		out.Rows = append(out.Rows, EmployeeRow{UserID: row.UserID.Hex(), Name: row.Name, EmployeeTotals: EmployeeTotals{
			BillCount: row.BillCount, SalesPaise: row.SalesPaise, AvgBillPaise: avg(row.SalesPaise, row.BillCount),
			CancelledCount: row.CancelledCount,
		}})
		out.Totals.BillCount += row.BillCount
		out.Totals.SalesPaise += row.SalesPaise
		out.Totals.CancelledCount += row.CancelledCount
	}
	out.Totals.AvgBillPaise = avg(out.Totals.SalesPaise, out.Totals.BillCount)
	return out, nil
}

// Payments is the payments report: money collected at bill time on
// completed bills dated in the range (payment.paidAtBillPaise, never the
// current paidPaise) per method, khata payments dated in the range net of
// reversals of payments dated in the range per method, and the dues those
// bills created (billed − collected at bill time).
func (s *Service) Payments(ctx context.Context, c Caller, q Query) (PaymentsReport, error) {
	r, err := ParseRange(q.From, q.To, s.now())
	if err != nil {
		return PaymentsReport{}, err
	}
	rows, err := s.bills.MethodTotals(ctx, c.ShopID, r.From, r.To)
	if err != nil {
		return PaymentsReport{}, err
	}
	khata, err := s.khata.CollectedByMethod(ctx, c.ShopID, r.From, r.To)
	if err != nil {
		return PaymentsReport{}, err
	}
	return buildPayments(r, rows, khata), nil
}

func buildPayments(r Range, rows []billing.MethodTotal, khata map[string]int64) PaymentsReport {
	byMethod := make(map[string]billing.MethodTotal, len(rows))
	for _, row := range rows {
		byMethod[row.Method] = row
	}
	out := PaymentsReport{RangeView: rangeView(r), ByMethod: []MethodRow{}, KhataCollections: []KhataCollection{}}
	for _, m := range orderedMethods(byMethod) {
		row := byMethod[m]
		out.ByMethod = append(out.ByMethod, MethodRow{Method: m, BillCount: row.BillCount, CollectedAtBillPaise: row.CollectedAtBillPaise})
		out.Totals.BilledPaise += row.BilledPaise
		out.Totals.CollectedAtBillPaise += row.CollectedAtBillPaise
	}
	for _, m := range orderedMethods(khata) {
		out.KhataCollections = append(out.KhataCollections, KhataCollection{Method: m, AmountPaise: khata[m]})
		out.Totals.KhataCollectedPaise += khata[m]
	}
	out.Totals.OutstandingCreatedPaise = out.Totals.BilledPaise - out.Totals.CollectedAtBillPaise
	return out
}

// Tax is the GST report: the tax breakdown of completed bills dated in the
// range, per rate (bills of a shop that is not GST-registered have none).
func (s *Service) Tax(ctx context.Context, c Caller, q Query) (TaxReport, error) {
	r, err := ParseRange(q.From, q.To, s.now())
	if err != nil {
		return TaxReport{}, err
	}
	rows, err := s.bills.TaxByRate(ctx, c.ShopID, r.From, r.To)
	if err != nil {
		return TaxReport{}, err
	}
	out := TaxReport{RangeView: rangeView(r), Rows: make([]TaxRow, 0, len(rows))}
	for _, row := range rows {
		t := TaxTotals{TaxablePaise: row.TaxablePaise, CGSTPaise: row.CGSTPaise, SGSTPaise: row.SGSTPaise, TaxPaise: row.TaxPaise}
		out.Rows = append(out.Rows, TaxRow{RateBps: row.RateBps, TaxTotals: t})
		out.Totals.TaxablePaise += t.TaxablePaise
		out.Totals.CGSTPaise += t.CGSTPaise
		out.Totals.SGSTPaise += t.SGSTPaise
		out.Totals.TaxPaise += t.TaxPaise
	}
	return out, nil
}

// Inventory is the inventory report: every product (active and inactive,
// by name) with its current stock, and units in and out from stock
// movements created in the range (Asia/Kolkata days). Totals match the
// inventory summary: products, units on hand (available + reserved) and
// stock value at purchase price over all products; low and out-of-stock
// counts over active products. Purchase price and stock value are null
// without catalog.cost.view.
func (s *Service) Inventory(ctx context.Context, c Caller, q Query) (InventoryReport, error) {
	r, err := ParseRange(q.From, q.To, s.now())
	if err != nil {
		return InventoryReport{}, err
	}
	products, err := s.catalog.StockReport(ctx, c.ShopID)
	if err != nil {
		return InventoryReport{}, err
	}
	flows, err := s.stock.Flows(ctx, c.ShopID, r.Start(), r.End())
	if err != nil {
		return InventoryReport{}, err
	}
	return buildInventory(r, c.CanViewCost, products, flows), nil
}

func buildInventory(r Range, canViewCost bool, products []catalog.StockRow, flows map[bson.ObjectID]inventory.Flow) InventoryReport {
	out := InventoryReport{RangeView: rangeView(r), Rows: make([]InventoryRow, 0, len(products))}
	var value int64
	for _, p := range products {
		onHand := p.Stock.Available + p.Stock.Reserved
		f := flows[p.ProductID]
		row := InventoryRow{
			ProductID: p.ProductID.Hex(), Name: p.Name, SKU: p.SKU, CategoryName: optional(p.CategoryName),
			Available: p.Stock.Available, LowStockThreshold: p.Stock.LowStockThreshold, State: p.Stock.State(),
			InQuantity: f.In, OutQuantity: f.Out, Status: string(p.Status),
		}
		if canViewCost && p.PurchasePricePaise != nil {
			row.PurchasePricePaise = ptr(*p.PurchasePricePaise)
			row.StockValuePaise = ptr(onHand * *p.PurchasePricePaise)
			value += *row.StockValuePaise
		}
		out.Rows = append(out.Rows, row)
		out.Totals.Products++
		out.Totals.TotalUnits += onHand
		if p.Status == catalog.ProductActive {
			switch {
			case p.Stock.IsOut():
				out.Totals.OutOfStockCount++
			case p.Stock.IsLow():
				out.Totals.LowStockCount++
			}
		}
	}
	if canViewCost {
		out.Totals.StockValuePaise = &value
	}
	return out
}

// Khata is the pending-khata report as of now: every customer with a
// positive balance, largest first, with their last unreversed payment and
// the bill date of their oldest bill that still has a due (null when the
// balance comes only from manual khata debits). from/to are validated but
// the report ignores them; its range (and CSV filename) is today.
func (s *Service) Khata(ctx context.Context, c Caller, q Query) (KhataReport, error) {
	now := s.now()
	if _, err := ParseRange(q.From, q.To, now); err != nil {
		return KhataReport{}, err
	}
	today := shop.Today(now)
	custs, err := s.customers.WithBalance(ctx, c.ShopID)
	if err != nil {
		return KhataReport{}, err
	}
	ids := make([]bson.ObjectID, 0, len(custs))
	for _, cu := range custs {
		ids = append(ids, cu.ID)
	}
	last, err := s.khata.LastPayments(ctx, c.ShopID, ids)
	if err != nil {
		return KhataReport{}, err
	}
	oldest, err := s.bills.OldestDueDates(ctx, c.ShopID, ids)
	if err != nil {
		return KhataReport{}, err
	}
	out := KhataReport{RangeView: RangeView{From: today, To: today}, Rows: make([]KhataRow, 0, len(custs))}
	for _, cu := range custs {
		row := KhataRow{ShopCustomerID: cu.ID.Hex(), Name: cu.Name, Phone: optional(cu.Phone), BalancePaise: cu.Khata.BalancePaise}
		if t, ok := last[cu.ID]; ok {
			t = t.UTC()
			row.LastPaymentAt = &t
		}
		if d, ok := oldest[cu.ID]; ok {
			row.OldestDueDate = &d
		}
		out.Rows = append(out.Rows, row)
		out.Totals.TotalPendingPaise += cu.Khata.BalancePaise
		out.Totals.CustomersWithDue++
	}
	return out, nil
}
