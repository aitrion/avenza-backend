package billing

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/counter"
	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/khata"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// This file creates the bill for a completed online order (M6). The
// order's stock was reserved when it was placed and is fulfilled by the
// order module in the same transaction, so this bill does not touch stock.

// OrderLine is one order line to bill at the order's price.
type OrderLine struct {
	ProductID      bson.ObjectID
	Name           string
	Unit           string
	PackSize       string
	Quantity       int64
	UnitPricePaise int64
	TaxRateBps     int
}

// OrderBillInput is what CreateForOrder needs.
type OrderBillInput struct {
	// BillID is the new bill's ID (generated when zero), so the order can
	// point at its bill in the same transaction.
	BillID      bson.ObjectID
	OrderID     bson.ObjectID
	OrderNumber string
	// Customer is the shop customer the bill belongs to.
	Customer customer.Customer
	Lines    []OrderLine
	// GSTRegistered and PricesIncludeTax are the tax mode the order was priced with.
	GSTRegistered    bool
	PricesIncludeTax bool
	// Method is the payment method recorded by the shop.
	Method string
	// PaidPaise is what was collected; nil means the bill is fully paid.
	// Collecting at least OrderTotalPaise (what the customer was shown)
	// settles the bill in full, whatever the bill's rupee round-off.
	PaidPaise       *int64
	OrderTotalPaise int64
	Reference       string
	// Actor is the member completing the order (the bill's createdBy).
	ActorID   bson.ObjectID
	ActorName string
}

// OrderIdempotencyKey is the idempotency key of an order's bill: a second
// bill for the same order collides on the shop's unique key index.
func OrderIdempotencyKey(orderID bson.ObjectID) string { return "order:" + orderID.Hex() }

// EnsureInvoiceSequence creates the shop's invoice counter for the
// current financial year. Call it before a transaction that will run
// CreateForOrder (see counter.Repository.Ensure).
func (s *Service) EnsureInvoiceSequence(ctx context.Context, shopID bson.ObjectID) error {
	return s.seq.Ensure(ctx, shopID, counter.SequenceInvoicePrefix+FinancialYearAt(s.now()))
}

// CreateForOrder creates the bill for a completed online order, inside the
// caller's transaction: the normal bill calculation (with its rupee
// round-off) at the order's unit prices, an invoice number, a khata debit
// for any due, the customer's stats and the bill with orderId set. Stock
// is not changed here.
func (s *Service) CreateForOrder(ctx context.Context, shopID bson.ObjectID, in OrderBillInput) (Bill, error) {
	if !ValidMethod(in.Method) {
		return Bill{}, validation.Field("paymentMethod", "oneof", "Must be one of: cash, upi, card, other.")
	}
	if len(in.Lines) == 0 {
		return Bill{}, fmt.Errorf("billing: order %s has no lines", in.OrderNumber)
	}
	sh, err := s.shops.Get(ctx, shopID)
	if err != nil {
		return Bill{}, err
	}
	ids := make([]bson.ObjectID, 0, len(in.Lines))
	for _, l := range in.Lines {
		ids = append(ids, l.ProductID)
	}
	products, err := s.products.ProductsByIDs(ctx, shopID, ids)
	if err != nil {
		return Bill{}, err
	}
	calc := make([]CalcLine, 0, len(in.Lines))
	for _, l := range in.Lines {
		calc = append(calc, CalcLine{Quantity: l.Quantity, UnitPricePaise: l.UnitPricePaise, TaxRateBps: l.TaxRateBps})
	}
	res, err := Calculate(CalcInput{Lines: calc, GSTRegistered: in.GSTRegistered, PricesIncludeTax: in.PricesIncludeTax})
	if err != nil {
		return Bill{}, err
	}
	grand := res.Totals.GrandTotalPaise
	paid, err := orderPaid(in.PaidPaise, grand, in.OrderTotalPaise)
	if err != nil {
		return Bill{}, err
	}

	items := make([]Item, 0, len(in.Lines))
	for i, l := range in.Lines {
		lr := res.Lines[i]
		it := Item{
			ProductID: l.ProductID, Name: l.Name, Unit: l.Unit, PackSize: l.PackSize, Quantity: l.Quantity,
			UnitPricePaise: l.UnitPricePaise, ListPricePaise: l.UnitPricePaise, TaxRateBps: l.TaxRateBps,
			TaxablePaise: lr.TaxablePaise, TaxPaise: lr.TaxPaise, CGSTPaise: lr.CGSTPaise, SGSTPaise: lr.SGSTPaise, TotalPaise: lr.TotalPaise,
		}
		if pr, ok := products[l.ProductID]; ok {
			it.SKU, it.Barcode, it.HSNCode, it.BatchNo, it.ExpiryDate = pr.SKU, pr.Barcode, pr.HSNCode, pr.BatchNo, pr.ExpiryDate
			it.MRPPaise, it.PurchasePricePaise = pr.MRPPaise, pr.PurchasePricePaise
		}
		items = append(items, it)
	}

	now := s.now()
	billDate := shop.Today(now)
	fy, err := FinancialYear(billDate)
	if err != nil {
		return Bill{}, err
	}
	prefix := sh.Settings.Invoice.Prefix
	if prefix == "" {
		prefix = shop.DefaultSettings("").Invoice.Prefix
	}
	cu := in.Customer
	orderID := in.OrderID
	billID := in.BillID
	if billID.IsZero() {
		billID = bson.NewObjectID()
	}
	b := Bill{
		ID: billID, ShopID: shopID, FinancialYear: fy, BillDate: billDate, Status: StatusCompleted,
		Customer: snapshotOf(cu, "", ""), Items: items, Totals: res.Totals, TaxBreakdown: res.TaxBreakdown,
		Payment: Payment{
			Method: in.Method, PaidPaise: paid, DuePaise: grand - paid, Status: PaymentStatus(paid, grand),
			Reference: in.Reference, PaidAtBillPaise: paid,
		},
		Seller: sellerSnapshot(sh), GSTRegistered: in.GSTRegistered, PricesIncludeTax: in.PricesIncludeTax,
		CreatedBy: Actor{UserID: in.ActorID, Name: in.ActorName}, Notes: "Online order " + in.OrderNumber,
		OrderID: &orderID, IdempotencyKey: OrderIdempotencyKey(in.OrderID),
		RequestID: reqctx.From(ctx).RequestID, CreatedAt: now, UpdatedAt: now,
	}
	seqName := counter.SequenceInvoicePrefix + fy
	err = s.tx.InTransaction(ctx, func(ctx context.Context) error {
		seq, err := s.seq.Next(ctx, shopID, seqName)
		if err != nil {
			return err
		}
		b.InvoiceSeq, b.InvoiceNumber = seq, InvoiceNumber(prefix, fy, seq)
		billID := b.ID
		if b.Payment.DuePaise > 0 {
			e, err := s.ledger.Post(ctx, khata.Entry{
				ShopID: shopID, ShopCustomerID: cu.ID, Type: khata.TypeDebit, AmountPaise: b.Payment.DuePaise,
				BillID: &billID, InvoiceNumber: b.InvoiceNumber, Note: "Due on bill " + b.InvoiceNumber + " (order " + in.OrderNumber + ")",
				EntryDate: b.BillDate, CreatedBy: khata.Actor{UserID: in.ActorID, Name: in.ActorName},
			}, nil)
			if err != nil {
				return err
			}
			eid := e.ID
			b.KhataEntryID = &eid
		}
		at := b.CreatedAt
		if err := s.customers.AddBill(ctx, shopID, cu.ID, 1, grand, &at); err != nil {
			return err
		}
		return s.repo.Insert(ctx, b)
	})
	if err != nil {
		return Bill{}, err
	}
	return b, nil
}

// orderPaid decides what an order's bill records as paid: everything when
// paid is nil; otherwise paid, where anything from the smaller of the bill
// and order totals up to the larger settles the bill in full (the bill's
// round-off is never left as a due).
func orderPaid(paid *int64, grand, orderTotal int64) (int64, error) {
	if paid == nil {
		return grand, nil
	}
	p := *paid
	switch {
	case p < 0:
		return 0, validation.Field("paidPaise", "gte", "Must be at least 0.")
	case p > max(grand, orderTotal):
		return 0, validation.Field("paidPaise", "lte", "The amount paid can't be more than the bill total.")
	case p >= min(grand, orderTotal):
		return grand, nil
	}
	return p, nil
}

// CustomerRef is one shop customer record of a registered user.
type CustomerRef struct {
	ShopID     bson.ObjectID
	CustomerID bson.ObjectID
}

// ListForAccount returns one page of the bills of a user's shop customer
// records (D12), newest first, optionally in one shop, and the total.
func (s *Service) ListForAccount(ctx context.Context, refs []CustomerRef, shopID *bson.ObjectID, skip, limit int64) ([]Bill, int64, error) {
	return s.repo.ListForCustomers(ctx, refs, shopID, skip, limit)
}

// GetForAccount loads a bill that belongs to one of a user's shop customer
// records; ErrNotFound for anyone else's bill.
func (s *Service) GetForAccount(ctx context.Context, refs []CustomerRef, billID bson.ObjectID) (Bill, error) {
	return s.repo.FindForCustomers(ctx, refs, billID)
}
