package billing

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Read models for shop dashboards and reports (internal/report). Every
// pipeline starts with a $match on shopId. Sales figures count completed
// bills only, by billDate (an Asia/Kolkata YYYY-MM-DD string, so date
// ranges are plain string comparisons).

// DayTotal is one bill date's completed sales.
type DayTotal struct {
	Date                 string `bson:"_id"`
	BillCount            int64  `bson:"billCount"`
	SalesPaise           int64  `bson:"salesPaise"`
	CollectedAtBillPaise int64  `bson:"collectedAtBillPaise"`
}

// PeriodSales is one day's or month's completed sales (the sales report).
// PaidPaise and DuePaise are the bills' current values (they include
// later khata payments).
type PeriodSales struct {
	Period        string `bson:"_id"`
	BillCount     int64  `bson:"billCount"`
	GrossPaise    int64  `bson:"grossPaise"`
	DiscountPaise int64  `bson:"discountPaise"`
	TaxPaise      int64  `bson:"taxPaise"`
	NetPaise      int64  `bson:"netPaise"`
	PaidPaise     int64  `bson:"paidPaise"`
	DuePaise      int64  `bson:"duePaise"`
}

// ProductSales is one product's sold quantities and amounts. Name and SKU
// are the newest bill snapshot. SnapCostPaise is the cost of the units
// whose line carries a purchase-price snapshot; UnpricedUnits are the units
// (quantity + free) whose line has none.
type ProductSales struct {
	ProductID     bson.ObjectID `bson:"_id"`
	Latest        []string      `bson:"latest"` // [name, sku]
	Quantity      int64         `bson:"quantity"`
	FreeQuantity  int64         `bson:"freeQuantity"`
	SalesPaise    int64         `bson:"salesPaise"`
	TaxPaise      int64         `bson:"taxPaise"`
	SnapCostPaise int64         `bson:"snapCostPaise"`
	UnpricedUnits int64         `bson:"unpricedUnits"`
}

// Name is the product name on its newest bill.
func (p ProductSales) Name() string { return at(p.Latest, 0) }

// SKU is the SKU on its newest bill.
func (p ProductSales) SKU() string { return at(p.Latest, 1) }

// CreatorSales is one member's bills: completed count and sales, and
// cancelled count. Name is the newest bill's snapshot.
type CreatorSales struct {
	UserID         bson.ObjectID `bson:"_id"`
	Name           string        `bson:"name"`
	BillCount      int64         `bson:"billCount"`
	SalesPaise     int64         `bson:"salesPaise"`
	CancelledCount int64         `bson:"cancelledCount"`
}

// MethodTotal is one payment method's completed bills.
type MethodTotal struct {
	Method               string `bson:"_id"`
	BillCount            int64  `bson:"billCount"`
	BilledPaise          int64  `bson:"billedPaise"`
	CollectedAtBillPaise int64  `bson:"collectedAtBillPaise"`
}

// RateTotal is one GST rate's tax on completed bills.
type RateTotal struct {
	RateBps      int   `bson:"_id"`
	TaxablePaise int64 `bson:"taxablePaise"`
	CGSTPaise    int64 `bson:"cgstPaise"`
	SGSTPaise    int64 `bson:"sgstPaise"`
	TaxPaise     int64 `bson:"taxPaise"`
}

// CustomerSales is one shop customer's completed bills. Name and phone are
// the newest bill's snapshot.
type CustomerSales struct {
	ShopCustomerID bson.ObjectID `bson:"_id"`
	Latest         []string      `bson:"latest"` // [name, phone]
	BillCount      int64         `bson:"billCount"`
	SalesPaise     int64         `bson:"salesPaise"`
}

// Name is the customer name on their newest bill.
func (c CustomerSales) Name() string { return at(c.Latest, 0) }

// Phone is the phone on their newest bill ("" when none).
func (c CustomerSales) Phone() string { return at(c.Latest, 1) }

// PeriodTotal is a count and sum of completed bills.
type PeriodTotal struct {
	BillCount  int64 `bson:"billCount"`
	SalesPaise int64 `bson:"salesPaise"`
}

func at(l []string, i int) string {
	if i < len(l) {
		return l[i]
	}
	return ""
}

// completedMatch selects the shop's completed bills dated from..to
// (inclusive; an empty bound is open), optionally one member's.
func completedMatch(shopID bson.ObjectID, from, to string, createdBy *bson.ObjectID) bson.D {
	q := bson.D{{Key: "shopId", Value: shopID}}
	if createdBy != nil {
		q = append(q, bson.E{Key: "createdBy.userId", Value: *createdBy})
	}
	q = append(q, bson.E{Key: "status", Value: StatusCompleted})
	return withDates(q, from, to)
}

func withDates(q bson.D, from, to string) bson.D {
	date := bson.D{}
	if from != "" {
		date = append(date, bson.E{Key: "$gte", Value: from})
	}
	if to != "" {
		date = append(date, bson.E{Key: "$lte", Value: to})
	}
	if len(date) > 0 {
		q = append(q, bson.E{Key: "billDate", Value: date})
	}
	return q
}

func sum(expr any) bson.D { return bson.D{{Key: "$sum", Value: expr}} }

// sumIf sums expr where cond holds.
func sumIf(cond, expr any) bson.D {
	return sum(bson.D{{Key: "$cond", Value: bson.A{cond, expr, int64(0)}}})
}

// newest is a $group accumulator returning output from the newest bill.
func newest(output any) bson.D {
	return bson.D{{Key: "$top", Value: bson.D{
		{Key: "sortBy", Value: bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}},
		{Key: "output", Value: output},
	}}}
}

func aggregate[T any](ctx context.Context, coll *mongo.Collection, pipeline mongo.Pipeline, op string) ([]T, error) {
	cur, err := coll.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, fmt.Errorf("billing: %s: %w", op, err)
	}
	out := []T{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("billing: decode %s: %w", op, err)
	}
	return out, nil
}

// DailyTotals returns completed sales per bill date from..to (dates
// without bills are missing), optionally for one member's bills.
func (r *Repository) DailyTotals(ctx context.Context, shopID bson.ObjectID, from, to string, createdBy *bson.ObjectID) ([]DayTotal, error) {
	return aggregate[DayTotal](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: completedMatch(shopID, from, to, createdBy)}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$billDate"},
			{Key: "billCount", Value: sum(int64(1))},
			{Key: "salesPaise", Value: sum("$totals.grandTotalPaise")},
			{Key: "collectedAtBillPaise", Value: sum("$payment.paidAtBillPaise")},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	}, "daily totals")
}

// AllTimeTotals counts and sums every completed bill of the shop.
func (r *Repository) AllTimeTotals(ctx context.Context, shopID bson.ObjectID) (PeriodTotal, error) {
	rows, err := aggregate[PeriodTotal](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: completedMatch(shopID, "", "", nil)}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: nil},
			{Key: "billCount", Value: sum(int64(1))},
			{Key: "salesPaise", Value: sum("$totals.grandTotalPaise")},
		}}},
	}, "all-time totals")
	if err != nil || len(rows) == 0 {
		return PeriodTotal{}, err
	}
	return rows[0], nil
}

// SalesByPeriod returns completed sales per bill date, or per month
// (YYYY-MM) when byMonth, from..to. Periods without bills are missing.
func (r *Repository) SalesByPeriod(ctx context.Context, shopID bson.ObjectID, from, to string, byMonth bool) ([]PeriodSales, error) {
	var key any = "$billDate"
	if byMonth {
		key = bson.D{{Key: "$substrBytes", Value: bson.A{"$billDate", 0, 7}}}
	}
	return aggregate[PeriodSales](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: completedMatch(shopID, from, to, nil)}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: key},
			{Key: "billCount", Value: sum(int64(1))},
			{Key: "grossPaise", Value: sum("$totals.subtotalPaise")},
			{Key: "discountPaise", Value: sum("$totals.discountPaise")},
			{Key: "taxPaise", Value: sum("$totals.taxPaise")},
			{Key: "netPaise", Value: sum("$totals.grandTotalPaise")},
			{Key: "paidPaise", Value: sum("$payment.paidPaise")},
			{Key: "duePaise", Value: sum("$payment.duePaise")},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	}, "sales by period")
}

// ProductSales returns each product's sales on completed bills from..to,
// highest sales first; limit > 0 keeps the top ones.
func (r *Repository) ProductSales(ctx context.Context, shopID bson.ObjectID, from, to string, limit int64) ([]ProductSales, error) {
	units := bson.D{{Key: "$add", Value: bson.A{"$items.quantity", "$items.freeQuantity"}}}
	// A missing snapshot reads as -1 (prices are never negative).
	price := bson.D{{Key: "$ifNull", Value: bson.A{"$items.purchasePricePaise", int64(-1)}}}
	priced := bson.D{{Key: "$gte", Value: bson.A{price, 0}}}
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: completedMatch(shopID, from, to, nil)}},
		{{Key: "$project", Value: bson.D{{Key: "createdAt", Value: 1}, {Key: "items", Value: 1}}}},
		{{Key: "$unwind", Value: "$items"}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$items.productId"},
			{Key: "latest", Value: newest(bson.A{"$items.name", "$items.sku"})},
			{Key: "quantity", Value: sum("$items.quantity")},
			{Key: "freeQuantity", Value: sum("$items.freeQuantity")},
			{Key: "salesPaise", Value: sum("$items.totalPaise")},
			{Key: "taxPaise", Value: sum("$items.taxPaise")},
			{Key: "snapCostPaise", Value: sumIf(priced, bson.D{{Key: "$multiply", Value: bson.A{units, price}}})},
			{Key: "unpricedUnits", Value: sumIf(bson.D{{Key: "$not", Value: bson.A{priced}}}, units)},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "salesPaise", Value: -1}, {Key: "_id", Value: 1}}}},
	}
	if limit > 0 {
		pipeline = append(pipeline, bson.D{{Key: "$limit", Value: limit}})
	}
	return aggregate[ProductSales](ctx, r.coll, pipeline, "product sales")
}

// CreatorSales returns each member's bills dated from..to: completed count
// and sales, and cancelled count; highest sales first.
func (r *Repository) CreatorSales(ctx context.Context, shopID bson.ObjectID, from, to string) ([]CreatorSales, error) {
	completed := bson.D{{Key: "$eq", Value: bson.A{"$status", StatusCompleted}}}
	cancelled := bson.D{{Key: "$eq", Value: bson.A{"$status", StatusCancelled}}}
	return aggregate[CreatorSales](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: withDates(bson.D{{Key: "shopId", Value: shopID}}, from, to)}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$createdBy.userId"},
			{Key: "name", Value: newest("$createdBy.name")},
			{Key: "billCount", Value: sumIf(completed, int64(1))},
			{Key: "salesPaise", Value: sumIf(completed, "$totals.grandTotalPaise")},
			{Key: "cancelledCount", Value: sumIf(cancelled, int64(1))},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "salesPaise", Value: -1}, {Key: "_id", Value: 1}}}},
	}, "creator sales")
}

// MethodTotals returns completed bills from..to per payment method.
func (r *Repository) MethodTotals(ctx context.Context, shopID bson.ObjectID, from, to string) ([]MethodTotal, error) {
	return aggregate[MethodTotal](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: completedMatch(shopID, from, to, nil)}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$payment.method"},
			{Key: "billCount", Value: sum(int64(1))},
			{Key: "billedPaise", Value: sum("$totals.grandTotalPaise")},
			{Key: "collectedAtBillPaise", Value: sum("$payment.paidAtBillPaise")},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	}, "method totals")
}

// TaxByRate returns the GST breakdown of completed bills from..to per rate.
func (r *Repository) TaxByRate(ctx context.Context, shopID bson.ObjectID, from, to string) ([]RateTotal, error) {
	return aggregate[RateTotal](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: completedMatch(shopID, from, to, nil)}},
		{{Key: "$project", Value: bson.D{{Key: "taxBreakdown", Value: 1}}}},
		{{Key: "$unwind", Value: "$taxBreakdown"}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$taxBreakdown.rateBps"},
			{Key: "taxablePaise", Value: sum("$taxBreakdown.taxablePaise")},
			{Key: "cgstPaise", Value: sum("$taxBreakdown.cgstPaise")},
			{Key: "sgstPaise", Value: sum("$taxBreakdown.sgstPaise")},
			{Key: "taxPaise", Value: sum("$taxBreakdown.taxPaise")},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	}, "tax by rate")
}

// TopCustomers returns the shop customers with the highest completed sales
// from..to (bills without a shop customer are left out).
func (r *Repository) TopCustomers(ctx context.Context, shopID bson.ObjectID, from, to string, limit int64) ([]CustomerSales, error) {
	match := append(completedMatch(shopID, from, to, nil),
		bson.E{Key: "customer.shopCustomerId", Value: bson.D{{Key: "$type", Value: "objectId"}}})
	return aggregate[CustomerSales](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: match}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$customer.shopCustomerId"},
			{Key: "latest", Value: newest(bson.A{"$customer.name", bson.D{{Key: "$ifNull", Value: bson.A{"$customer.phone", ""}}}})},
			{Key: "billCount", Value: sum(int64(1))},
			{Key: "salesPaise", Value: sum("$totals.grandTotalPaise")},
		}}},
		{{Key: "$sort", Value: bson.D{{Key: "salesPaise", Value: -1}, {Key: "_id", Value: 1}}}},
		{{Key: "$limit", Value: limit}},
	}, "top customers")
}

// Recent returns the shop's newest bills (any status, summary fields
// only), optionally one member's.
func (r *Repository) Recent(ctx context.Context, shopID bson.ObjectID, createdBy *bson.ObjectID, limit int64) ([]Bill, error) {
	f := ListFilter{ShopID: shopID, CreatedBy: createdBy}
	cur, err := r.coll.Find(ctx, f.filter(), options.Find().
		SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}).SetLimit(limit).SetProjection(summaryProjection))
	if err != nil {
		return nil, fmt.Errorf("billing: recent: %w", err)
	}
	out := []Bill{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("billing: decode recent: %w", err)
	}
	return out, nil
}

// OldestDueDates returns, per shop customer, the bill date of their oldest
// completed bill that still has something due. Customers without one are
// missing from the map.
func (r *Repository) OldestDueDates(ctx context.Context, shopID bson.ObjectID, customerIDs []bson.ObjectID) (map[bson.ObjectID]string, error) {
	out := make(map[bson.ObjectID]string, len(customerIDs))
	if len(customerIDs) == 0 {
		return out, nil
	}
	rows, err := aggregate[struct {
		ID   bson.ObjectID `bson:"_id"`
		Date string        `bson:"date"`
	}](ctx, r.coll, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{
			{Key: "shopId", Value: shopID},
			{Key: "customer.shopCustomerId", Value: bson.D{{Key: "$in", Value: customerIDs}}},
			{Key: "status", Value: StatusCompleted},
			{Key: "payment.duePaise", Value: bson.D{{Key: "$gt", Value: int64(0)}}},
		}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$customer.shopCustomerId"},
			{Key: "date", Value: bson.D{{Key: "$min", Value: "$billDate"}}},
		}}},
	}, "oldest due dates")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row.Date
	}
	return out, nil
}

// ---- paidAtBillPaise backfill ----

// MissingPaidAtBill returns up to limit bills, in any shop, stored without
// payment.paidAtBillPaise. This is the startup backfill's maintenance scan,
// not a request path: it never serves tenant data.
func (r *Repository) MissingPaidAtBill(ctx context.Context, limit int64) ([]Bill, error) {
	cur, err := r.coll.Find(ctx, bson.D{{Key: "payment.paidAtBillPaise", Value: bson.D{{Key: "$exists", Value: false}}}},
		options.Find().SetLimit(limit).SetSort(bson.D{{Key: "_id", Value: 1}}).
			SetProjection(bson.D{{Key: "shopId", Value: 1}, {Key: "payment", Value: 1}, {Key: "totals.grandTotalPaise", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("billing: find bills to backfill: %w", err)
	}
	out := []Bill{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("billing: decode bills to backfill: %w", err)
	}
	return out, nil
}

// SetPaidAtBill stores payment.paidAtBillPaise on a bill that still lacks
// it, only while its paidPaise is still expectPaid (so a concurrent khata
// payment can't make the value stale). It reports whether the bill matched.
func (r *Repository) SetPaidAtBill(ctx context.Context, shopID, id bson.ObjectID, expectPaid, value int64) (bool, error) {
	res, err := r.coll.UpdateOne(ctx, append(inShop(shopID, id),
		bson.E{Key: "payment.paidAtBillPaise", Value: bson.D{{Key: "$exists", Value: false}}},
		bson.E{Key: "payment.paidPaise", Value: expectPaid},
	), bson.D{{Key: "$set", Value: bson.D{{Key: "payment.paidAtBillPaise", Value: value}}}})
	if err != nil {
		return false, fmt.Errorf("billing: set paidAtBillPaise: %w", err)
	}
	return res.MatchedCount == 1, nil
}
