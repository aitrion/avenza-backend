package report

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/billing"
	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/order"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// Dashboard sizes.
const (
	OwnerDailyDays    = 30
	EmployeeDailyDays = 14
	recentBills       = 8
	topN              = 5
	lowStockN         = 5
	recentOrdersN     = 5
)

// dayTotals indexes per-date bill totals.
type dayTotals map[string]billing.DayTotal

func indexDays(rows []billing.DayTotal) dayTotals {
	m := make(dayTotals, len(rows))
	for _, r := range rows {
		m[r.Date] = r
	}
	return m
}

// span sums the dates from..to (inclusive).
func (m dayTotals) span(from, to string) billing.DayTotal {
	var out billing.DayTotal
	for d, r := range m {
		if d >= from && d <= to {
			out.BillCount += r.BillCount
			out.SalesPaise += r.SalesPaise
			out.CollectedAtBillPaise += r.CollectedAtBillPaise
		}
	}
	return out
}

// series lists the n days ending today, oldest first, zero days included.
func (m dayTotals) series(today string, n int) []DayView {
	out := make([]DayView, 0, n)
	for d := addDays(today, -(n - 1)); d <= today; d = addDays(d, 1) {
		r := m[d]
		out = append(out, DayView{Date: d, SalesPaise: r.SalesPaise, BillCount: r.BillCount})
	}
	return out
}

func countSales(t billing.DayTotal) SalesCountView {
	return SalesCountView{SalesPaise: t.SalesPaise, BillCount: t.BillCount}
}

// Dashboard is the owner dashboard (report.view). Today, yesterday, this
// week (Monday–Sunday), this month and last month to date (the 1st to the
// same day of the month) are completed sales by bill date in
// Asia/Kolkata. today.collectedPaise is money received today: amounts paid
// at bill time on today's completed bills, plus khata payments dated today
// net of reversals of payments dated today. orders counts the shop's open
// online orders by status and recentOrders lists its newest orders.
func (s *Service) Dashboard(ctx context.Context, c Caller) (Dashboard, error) {
	now := s.now()
	today := shop.Today(now)
	monthFirst, _ := monthBounds(today)
	lmFrom, lmTo := lastMonthToDate(today)
	dailyFrom := addDays(today, -(OwnerDailyDays - 1))

	rows, err := s.bills.DailyTotals(ctx, c.ShopID, min(dailyFrom, lmFrom), today, nil)
	if err != nil {
		return Dashboard{}, err
	}
	days := indexDays(rows)
	allTime, err := s.bills.AllTimeTotals(ctx, c.ShopID)
	if err != nil {
		return Dashboard{}, err
	}
	khataToday, err := s.khata.Collected(ctx, c.ShopID, today, today)
	if err != nil {
		return Dashboard{}, err
	}
	total, newThisMonth, err := s.customers.Counts(ctx, c.ShopID, startOfDay(monthFirst))
	if err != nil {
		return Dashboard{}, err
	}
	pending, withDue, err := s.customers.PendingTotals(ctx, c.ShopID)
	if err != nil {
		return Dashboard{}, err
	}
	cc := catalog.Caller{ShopID: c.ShopID, UserID: c.UserID}
	stock, err := s.catalog.Summary(ctx, cc)
	if err != nil {
		return Dashboard{}, err
	}
	low, err := s.catalog.LowStock(ctx, cc, lowStockN)
	if err != nil {
		return Dashboard{}, err
	}
	recent, err := s.bills.Recent(ctx, c.ShopID, nil, recentBills)
	if err != nil {
		return Dashboard{}, err
	}
	topProducts, err := s.bills.ProductSales(ctx, c.ShopID, monthFirst, today, topN)
	if err != nil {
		return Dashboard{}, err
	}
	topCustomers, err := s.bills.TopCustomers(ctx, c.ShopID, monthFirst, today, topN)
	if err != nil {
		return Dashboard{}, err
	}

	orders, recentOrders, err := s.orderCards(ctx, c.ShopID)
	if err != nil {
		return Dashboard{}, err
	}

	t := days.span(today, today)
	out := Dashboard{
		Today:           TodayView{SalesPaise: t.SalesPaise, BillCount: t.BillCount, CollectedPaise: t.CollectedAtBillPaise + khataToday},
		Yesterday:       SalesView{SalesPaise: days.span(addDays(today, -1), addDays(today, -1)).SalesPaise},
		Week:            countSales(days.span(weekStart(today), today)),
		Month:           countSales(days.span(monthFirst, today)),
		LastMonthToDate: SalesView{SalesPaise: days.span(lmFrom, lmTo).SalesPaise},
		AllTime:         SalesCountView{SalesPaise: allTime.SalesPaise, BillCount: allTime.BillCount},
		Customers:       CustomersView{Total: total, NewThisMonth: newThisMonth},
		Khata:           KhataView{TotalPendingPaise: pending, CustomersWithDue: withDue},
		Stock: StockView{
			Products: stock.Products, TotalUnits: stock.TotalUnits, LowStockCount: stock.LowStockCount, OutOfStockCount: stock.OutOfStockCount,
		},
		LowStock:     make([]LowStockItem, 0, len(low)),
		RecentBills:  billing.ToSummaryViews(recent),
		Orders:       orders,
		RecentOrders: recentOrders,
		Daily:        days.series(today, OwnerDailyDays),
		TopProducts:  make([]TopProduct, 0, len(topProducts)),
		TopCustomers: make([]TopCustomer, 0, len(topCustomers)),
	}
	for _, p := range low {
		out.LowStock = append(out.LowStock, LowStockItem{
			ProductID: p.ID, Name: p.Name, Available: p.Stock.Available, LowStockThreshold: p.Stock.LowStockThreshold,
		})
	}
	for _, p := range topProducts {
		out.TopProducts = append(out.TopProducts, TopProduct{ProductID: p.ProductID.Hex(), Name: p.Name(), Quantity: p.Quantity, SalesPaise: p.SalesPaise})
	}
	for _, cu := range topCustomers {
		out.TopCustomers = append(out.TopCustomers, TopCustomer{
			ShopCustomerID: cu.ShopCustomerID.Hex(), Name: cu.Name(), Phone: optional(cu.Phone()), BillCount: cu.BillCount, SalesPaise: cu.SalesPaise,
		})
	}
	return out, nil
}

// MyDashboard is the caller's own dashboard (bill.create): their completed
// bills today and this month, their 8 newest bills (any status) and their
// last 14 days, zero days included.
func (s *Service) MyDashboard(ctx context.Context, c Caller) (MyDashboard, error) {
	today := shop.Today(s.now())
	monthFirst, _ := monthBounds(today)
	dailyFrom := addDays(today, -(EmployeeDailyDays - 1))
	me := c.UserID
	rows, err := s.bills.DailyTotals(ctx, c.ShopID, min(dailyFrom, monthFirst), today, &me)
	if err != nil {
		return MyDashboard{}, err
	}
	recent, err := s.bills.Recent(ctx, c.ShopID, &me, recentBills)
	if err != nil {
		return MyDashboard{}, err
	}
	days := indexDays(rows)
	return MyDashboard{
		Today:       countSales(days.span(today, today)),
		Month:       countSales(days.span(monthFirst, today)),
		RecentBills: billing.ToSummaryViews(recent),
		Daily:       days.series(today, EmployeeDailyDays),
	}, nil
}

// orderCards builds the dashboard's order counts and recent orders.
func (s *Service) orderCards(ctx context.Context, shopID bson.ObjectID) (OrdersView, []RecentOrder, error) {
	if s.orders == nil {
		return OrdersView{}, []RecentOrder{}, nil
	}
	counts, err := s.orders.StatusCounts(ctx, shopID)
	if err != nil {
		return OrdersView{}, nil, err
	}
	recent, err := s.orders.Recent(ctx, shopID, recentOrdersN)
	if err != nil {
		return OrdersView{}, nil, err
	}
	out := make([]RecentOrder, 0, len(recent))
	for _, o := range recent {
		out = append(out, RecentOrder{
			ID: o.ID.Hex(), OrderNumber: o.OrderNumber, CustomerName: o.Customer.Name, Status: string(o.Status),
			GrandTotalPaise: o.Totals.GrandTotalPaise, CreatedAt: o.CreatedAt,
		})
	}
	return OrdersView{
		Placed: counts[order.StatusPlaced], Accepted: counts[order.StatusAccepted],
		Preparing: counts[order.StatusPreparing], Ready: counts[order.StatusReady],
	}, out, nil
}
