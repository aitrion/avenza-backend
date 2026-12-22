package billing

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Read models for dashboards and reports. shopID always comes from the
// caller's tenant (internal/report takes it from authctx).

// DailyTotals returns completed sales per bill date from..to (dates
// without bills are missing), optionally for one member's bills.
func (s *Service) DailyTotals(ctx context.Context, shopID bson.ObjectID, from, to string, createdBy *bson.ObjectID) ([]DayTotal, error) {
	return s.repo.DailyTotals(ctx, shopID, from, to, createdBy)
}

// AllTimeTotals counts and sums every completed bill of the shop.
func (s *Service) AllTimeTotals(ctx context.Context, shopID bson.ObjectID) (PeriodTotal, error) {
	return s.repo.AllTimeTotals(ctx, shopID)
}

// SalesByPeriod returns completed sales per day or month from..to.
func (s *Service) SalesByPeriod(ctx context.Context, shopID bson.ObjectID, from, to string, byMonth bool) ([]PeriodSales, error) {
	return s.repo.SalesByPeriod(ctx, shopID, from, to, byMonth)
}

// ProductSales returns each product's completed sales from..to, highest
// first; limit > 0 keeps the top ones.
func (s *Service) ProductSales(ctx context.Context, shopID bson.ObjectID, from, to string, limit int64) ([]ProductSales, error) {
	return s.repo.ProductSales(ctx, shopID, from, to, limit)
}

// CreatorSales returns each member's bills from..to.
func (s *Service) CreatorSales(ctx context.Context, shopID bson.ObjectID, from, to string) ([]CreatorSales, error) {
	return s.repo.CreatorSales(ctx, shopID, from, to)
}

// MethodTotals returns completed bills from..to per payment method.
func (s *Service) MethodTotals(ctx context.Context, shopID bson.ObjectID, from, to string) ([]MethodTotal, error) {
	return s.repo.MethodTotals(ctx, shopID, from, to)
}

// TaxByRate returns the GST breakdown of completed bills from..to.
func (s *Service) TaxByRate(ctx context.Context, shopID bson.ObjectID, from, to string) ([]RateTotal, error) {
	return s.repo.TaxByRate(ctx, shopID, from, to)
}

// TopCustomers returns the shop customers with the highest completed sales from..to.
func (s *Service) TopCustomers(ctx context.Context, shopID bson.ObjectID, from, to string, limit int64) ([]CustomerSales, error) {
	return s.repo.TopCustomers(ctx, shopID, from, to, limit)
}

// Recent returns the newest bills (any status), optionally one member's.
func (s *Service) Recent(ctx context.Context, shopID bson.ObjectID, createdBy *bson.ObjectID, limit int64) ([]Bill, error) {
	return s.repo.Recent(ctx, shopID, createdBy, limit)
}

// OldestDueDates returns each customer's oldest open bill date.
func (s *Service) OldestDueDates(ctx context.Context, shopID bson.ObjectID, customerIDs []bson.ObjectID) (map[bson.ObjectID]string, error) {
	return s.repo.OldestDueDates(ctx, shopID, customerIDs)
}

// ---- paidAtBillPaise backfill ----

const backfillBatch = 200

// BackfillResult says what BackfillPaidAtBill did.
type BackfillResult struct {
	// Updated bills got a paidAtBillPaise.
	Updated int
	// Clamped bills had paidPaise below their net allocations (or above the
	// total); their value was clamped into 0..grandTotal.
	Clamped int
	// Skipped bills kept changing while being backfilled; the next run
	// retries them.
	Skipped int
}

// PaidAtBill is what a bill's counter payment was: its current paidPaise
// minus the khata payments allocated to it (net of reversals), clamped
// into 0..grandTotal. clamped reports whether clamping changed the value.
func PaidAtBill(paidPaise, netAllocated, grandTotal int64) (value int64, clamped bool) {
	v := paidPaise - netAllocated
	switch {
	case v < 0:
		return 0, true
	case v > grandTotal:
		return grandTotal, true
	}
	return v, false
}

// BackfillPaidAtBill gives every bill stored without payment.paidAtBillPaise
// (bills from before the field existed) its at-bill amount, PaidAtBill.
// Idempotent: bills that have the field are never touched, and each update
// is conditional on the field still missing and paidPaise unchanged.
func (s *Service) BackfillPaidAtBill(ctx context.Context) (BackfillResult, error) {
	var res BackfillResult
	if s.allocs == nil {
		return res, nil
	}
	const maxAttempts = 3
	attempts := map[bson.ObjectID]int{}
	skipped := map[bson.ObjectID]bool{}
	for {
		bills, err := s.repo.MissingPaidAtBill(ctx, backfillBatch+int64(len(skipped)))
		if err != nil {
			return res, err
		}
		byShop := map[bson.ObjectID][]Bill{}
		for _, b := range bills {
			if !skipped[b.ID] {
				byShop[b.ShopID] = append(byShop[b.ShopID], b)
			}
		}
		if len(byShop) == 0 {
			return res, nil
		}
		for shopID, group := range byShop {
			ids := make([]bson.ObjectID, 0, len(group))
			for _, b := range group {
				ids = append(ids, b.ID)
			}
			net, err := s.allocs.NetAllocated(ctx, shopID, ids)
			if err != nil {
				return res, fmt.Errorf("billing: backfill allocations: %w", err)
			}
			for _, b := range group {
				v, clamped := PaidAtBill(b.Payment.PaidPaise, net[b.ID], b.Totals.GrandTotalPaise)
				ok, err := s.repo.SetPaidAtBill(ctx, shopID, b.ID, b.Payment.PaidPaise, v)
				if err != nil {
					return res, err
				}
				switch {
				case !ok:
					// Paid by a concurrent khata payment (re-read and retry),
					// or already backfilled by another instance (gone from
					// the next scan).
					if attempts[b.ID]++; attempts[b.ID] >= maxAttempts {
						skipped[b.ID] = true
						res.Skipped++
					}
				case clamped:
					res.Clamped++
					res.Updated++
				default:
					res.Updated++
				}
			}
		}
	}
}
