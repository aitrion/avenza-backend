package billing

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/counter"
	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/khata"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Products loads products of a shop (implemented by the catalogue service).
type Products interface {
	ProductsByIDs(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]catalog.Product, error)
}

// Stock changes stock (implemented by the inventory service).
type Stock interface {
	Apply(ctx context.Context, shopID bson.ObjectID, lines []inventory.Line, kind inventory.Kind, src inventory.Source, actor inventory.Actor) ([]inventory.Movement, error)
}

// Sequences issues invoice numbers (implemented by the counter repository).
type Sequences interface {
	Ensure(ctx context.Context, shopID bson.ObjectID, name string) error
	Next(ctx context.Context, shopID bson.ObjectID, name string) (int64, error)
}

// Shops loads the shop (tax and invoice settings, seller snapshot).
type Shops interface {
	Get(ctx context.Context, id bson.ObjectID) (shop.Shop, error)
}

// Customers reads and updates shop customers (implemented by the customer service).
type Customers interface {
	Get(ctx context.Context, shopID, id bson.ObjectID) (customer.Customer, error)
	FindByPhone(ctx context.Context, shopID bson.ObjectID, phone string) (customer.Customer, error)
	Create(ctx context.Context, shopID, createdBy bson.ObjectID, in customer.Input) (customer.Customer, error)
	AddBill(ctx context.Context, shopID, id bson.ObjectID, count, amount int64, at *time.Time) error
}

// Ledger posts khata entries (implemented by *khata.Ledger).
type Ledger interface {
	Post(ctx context.Context, e khata.Entry, requireBalance *int64) (khata.Entry, error)
}

// Transactor runs a function in a MongoDB transaction.
type Transactor interface {
	InTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// Users resolves actor names.
type Users interface {
	FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]user.User, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Allocations sums khata payment allocations to bills, net of reversals
// (implemented by *khata.Ledger). Only the paidAtBillPaise backfill uses it.
type Allocations interface {
	NetAllocated(ctx context.Context, shopID bson.ObjectID, billIDs []bson.ObjectID) (map[bson.ObjectID]int64, error)
}

// Deps are the service's collaborators.
type Deps struct {
	Repo      *Repository
	Products  Products
	Stock     Stock
	Sequences Sequences
	Shops     Shops
	Customers Customers
	Ledger    Ledger
	Tx        Transactor
	Users     Users
	Audit     Auditor
	// Allocations is optional; without it BackfillPaidAtBill does nothing.
	Allocations Allocations
}

// Service implements bills.
type Service struct {
	repo      *Repository
	products  Products
	stock     Stock
	seq       Sequences
	shops     Shops
	customers Customers
	ledger    Ledger
	tx        Transactor
	users     Users
	audit     Auditor
	allocs    Allocations
	now       func() time.Time
}

// NewService creates the billing service.
func NewService(d Deps) *Service {
	return &Service{
		repo: d.Repo, products: d.Products, stock: d.Stock, seq: d.Sequences, shops: d.Shops, customers: d.Customers,
		ledger: d.Ledger, tx: d.Tx, users: d.Users, audit: d.Audit, allocs: d.Allocations,
		now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) },
	}
}

var _ khata.Bills = (*Service)(nil)

// Caller is the shop member making a request, with the permissions the
// bill rules depend on.
type Caller struct {
	ShopID bson.ObjectID
	UserID bson.ObjectID
	Role   string
	// CanDiscount: bill.discount (discounts and price overrides).
	CanDiscount bool
	// CanViewAll: bill.view_all (every bill; another bill date).
	CanViewAll bool
	// CanCreateCustomer: customer.create (walk-in customers with a phone
	// become shop customers).
	CanCreateCustomer bool
}

// ErrConflict means a concurrent request changed what this one depended
// on (for example it created the same walk-in customer); retry.
var ErrConflict = errors.New("billing: concurrent update")

// ---- create and preview ----

// draft is a calculated bill that is not saved yet.
type draft struct {
	bill        Bill
	lines       []inventory.Line
	newCustomer *customer.Input
	prefix      string
}

// Preview calculates a bill as Create would, without saving it or
// changing stock. The POS calls it on every change, before the amount
// paid is known, so it is lenient where Create is strict: payment is
// optional (cash, 0 paid), a paid amount above the total is clamped to
// the total, a due needs no customer, and stock is not checked (Create
// checks it). Items, products, prices, discount and bill-date
// permissions are validated exactly as on Create.
func (s *Service) Preview(ctx context.Context, c Caller, in CreateInput) (Bill, error) {
	pay := PaymentInput{Method: MethodCash}
	if in.Payment != nil {
		pay = *in.Payment
		if pay.Method == "" {
			pay.Method = MethodCash
		}
	}
	if pay.PaidPaise == nil {
		zero := int64(0)
		pay.PaidPaise = &zero
	}
	in.Payment = &pay
	d, err := s.prepare(ctx, c, in, true)
	if err != nil {
		return Bill{}, err
	}
	return d.bill, nil
}

// Create saves a bill in one transaction: invoice number, walk-in
// customer, stock decrement with sale movements, khata debit for the due,
// customer stats and the bill. key is the Idempotency-Key: the same key
// and request returns the stored bill (replayed = true); the same key
// with a different request is ErrIdempotencyKeyReused.
func (s *Service) Create(ctx context.Context, c Caller, key string, in CreateInput) (Bill, bool, error) {
	key, err := CheckKey(key)
	if err != nil {
		return Bill{}, false, err
	}
	hash := RequestHash(in)
	if b, err := s.repo.FindByKey(ctx, c.ShopID, key); err == nil {
		return replay(b, hash)
	} else if !errors.Is(err, ErrNotFound) {
		return Bill{}, false, err
	}

	d, err := s.prepare(ctx, c, in, false)
	if err != nil {
		return Bill{}, false, err
	}
	d.bill.IdempotencyKey, d.bill.RequestHash = key, hash
	seqName := counter.SequenceInvoicePrefix + d.bill.FinancialYear
	if err := s.seq.Ensure(ctx, c.ShopID, seqName); err != nil {
		return Bill{}, false, err
	}
	stockActor := inventory.Actor{UserID: c.UserID, Name: d.bill.CreatedBy.Name, Role: c.Role}

	var saved Bill
	err = s.tx.InTransaction(ctx, func(ctx context.Context) error {
		b := d.bill
		b.ID = bson.NewObjectID()
		seq, err := s.seq.Next(ctx, c.ShopID, seqName)
		if err != nil {
			return err
		}
		b.InvoiceSeq, b.InvoiceNumber = seq, InvoiceNumber(d.prefix, b.FinancialYear, seq)

		if d.newCustomer != nil {
			cu, err := s.customers.Create(ctx, c.ShopID, c.UserID, *d.newCustomer)
			if errors.Is(err, customer.ErrPhoneTaken) {
				return ErrConflict // created by a concurrent bill; the retry finds it
			}
			if err != nil {
				return err
			}
			id := cu.ID
			b.Customer.ShopCustomerID = &id
		}

		billID := b.ID
		if _, err := s.stock.Apply(ctx, c.ShopID, d.lines, inventory.KindSale,
			inventory.Source{Type: inventory.SourceBill, ID: &billID, Label: b.InvoiceNumber}, stockActor); err != nil {
			return err
		}

		if cid := b.Customer.ShopCustomerID; cid != nil {
			if b.Payment.DuePaise > 0 {
				e, err := s.ledger.Post(ctx, khata.Entry{
					ShopID: c.ShopID, ShopCustomerID: *cid, Type: khata.TypeDebit, AmountPaise: b.Payment.DuePaise,
					BillID: &billID, InvoiceNumber: b.InvoiceNumber, Note: "Due on bill " + b.InvoiceNumber,
					EntryDate: b.BillDate, CreatedBy: khata.Actor{UserID: c.UserID, Name: b.CreatedBy.Name},
				}, nil)
				if err != nil {
					return err
				}
				eid := e.ID
				b.KhataEntryID = &eid
			}
			at := b.CreatedAt
			if err := s.customers.AddBill(ctx, c.ShopID, *cid, 1, b.Totals.GrandTotalPaise, &at); err != nil {
				return err
			}
		}
		if err := s.repo.Insert(ctx, b); err != nil {
			return err
		}
		saved = b
		return nil
	})
	if errors.Is(err, errDuplicateKey) {
		// The same key committed concurrently.
		b, ferr := s.repo.FindByKey(ctx, c.ShopID, key)
		if ferr != nil {
			return Bill{}, false, ferr
		}
		return replay(b, hash)
	}
	if err != nil {
		return Bill{}, false, err
	}
	return saved, false, nil
}

func replay(b Bill, hash string) (Bill, bool, error) {
	if b.RequestHash != hash {
		return Bill{}, false, ErrIdempotencyKeyReused
	}
	return b, true, nil
}

// prepare validates a request, loads what it needs and calculates the
// bill. preview relaxes the payment rules (see Preview).
func (s *Service) prepare(ctx context.Context, c Caller, in CreateInput, preview bool) (draft, error) {
	p, err := parse(in)
	if err != nil {
		return draft{}, err
	}
	now := s.now()
	today := shop.Today(now)
	billDate := p.billDate
	switch {
	case billDate == "" || billDate == today:
		billDate = today
	case !shop.ParseDate(billDate):
		return draft{}, validation.Field("billDate", "date", "Must be a date in YYYY-MM-DD format.")
	case billDate > today:
		return draft{}, validation.Field("billDate", "not_future", "The bill date can't be in the future.")
	case !c.CanViewAll:
		return draft{}, ErrBillDateForbidden
	}
	if p.discount != nil && !c.CanDiscount {
		return draft{}, ErrDiscountForbidden
	}

	sh, err := s.shops.Get(ctx, c.ShopID)
	if err != nil {
		return draft{}, err
	}
	ids := make([]bson.ObjectID, 0, len(p.items))
	for _, it := range p.items {
		ids = append(ids, it.productID)
	}
	products, err := s.products.ProductsByIDs(ctx, c.ShopID, ids)
	if err != nil {
		return draft{}, err
	}
	calcLines := make([]CalcLine, 0, len(p.items))
	lines := make([]inventory.Line, 0, len(p.items))
	for _, it := range p.items {
		pr, ok := products[it.productID]
		if !ok {
			return draft{}, &ProductMissingError{ProductID: it.productID}
		}
		if pr.Status != catalog.ProductActive {
			return draft{}, &ProductInactiveError{ProductID: it.productID}
		}
		price := pr.SellingPricePaise
		if it.price != nil && *it.price != price {
			if !c.CanDiscount {
				return draft{}, ErrDiscountForbidden
			}
			price = *it.price
		}
		calcLines = append(calcLines, CalcLine{Quantity: it.quantity, FreeQuantity: it.free, UnitPricePaise: price, TaxRateBps: pr.TaxRateBps})
		lines = append(lines, inventory.Line{ProductID: it.productID, Quantity: it.quantity + it.free})
	}

	tax := sh.Settings.Tax
	res, err := Calculate(CalcInput{Lines: calcLines, Discount: p.discount, GSTRegistered: tax.GSTRegistered, PricesIncludeTax: tax.PricesIncludeTax})
	switch {
	case errors.Is(err, ErrDiscountTooLarge):
		return draft{}, validation.Field("discount.value", "lte", "The discount can't be more than the subtotal.")
	case err != nil:
		return draft{}, err
	}
	grand := res.Totals.GrandTotalPaise
	if preview && p.paid > grand {
		p.paid = grand
	}
	if p.paid > grand {
		return draft{}, validation.Field("payment.paidPaise", "lte", "The amount paid can't be more than the bill total.")
	}

	items := make([]Item, 0, len(p.items))
	for i, it := range p.items {
		pr, lr := products[it.productID], res.Lines[i]
		items = append(items, Item{
			ProductID: pr.ID, Name: pr.Name, SKU: pr.SKU, Barcode: pr.Barcode, HSNCode: pr.HSNCode, Unit: string(pr.Unit),
			PackSize: pr.PackSize, BatchNo: pr.BatchNo, ExpiryDate: pr.ExpiryDate,
			Quantity: it.quantity, FreeQuantity: it.free, UnitPricePaise: calcLines[i].UnitPricePaise, MRPPaise: pr.MRPPaise,
			ListPricePaise: pr.SellingPricePaise, DiscountPaise: lr.DiscountPaise, TaxRateBps: pr.TaxRateBps,
			TaxablePaise: lr.TaxablePaise, TaxPaise: lr.TaxPaise, CGSTPaise: lr.CGSTPaise, SGSTPaise: lr.SGSTPaise, TotalPaise: lr.TotalPaise,
			PurchasePricePaise: pr.PurchasePricePaise,
		})
	}

	cust, newCustomer, err := s.resolveCustomer(ctx, c, p.customer)
	if err != nil {
		return draft{}, err
	}
	due := grand - p.paid
	if !preview && due > 0 && cust.ShopCustomerID == nil && newCustomer == nil {
		return draft{}, ErrCustomerRequiredForDue
	}

	fy, err := FinancialYear(billDate)
	if err != nil {
		return draft{}, err
	}
	prefix := sh.Settings.Invoice.Prefix
	if prefix == "" {
		prefix = shop.DefaultSettings("").Invoice.Prefix
	}
	return draft{
		bill: Bill{
			ShopID: c.ShopID, FinancialYear: fy, BillDate: billDate, Status: StatusCompleted,
			Customer: cust, Items: items, Totals: res.Totals, TaxBreakdown: res.TaxBreakdown, Discount: p.discount,
			Payment: Payment{
				Method: p.method, PaidPaise: p.paid, DuePaise: due, Status: PaymentStatus(p.paid, grand), Reference: p.ref,
				PaidAtBillPaise: p.paid,
			},
			Seller: sellerSnapshot(sh), GSTRegistered: tax.GSTRegistered, PricesIncludeTax: tax.PricesIncludeTax,
			CreatedBy: Actor{UserID: c.UserID, Name: s.userName(ctx, c.UserID)}, Notes: p.notes,
			RequestID: reqctx.From(ctx).RequestID, CreatedAt: now, UpdatedAt: now,
		},
		lines: lines, newCustomer: newCustomer, prefix: prefix,
	}, nil
}

// resolveCustomer turns the customer input into a snapshot, and says
// whether a new shop customer must be created with the bill.
func (s *Service) resolveCustomer(ctx context.Context, c Caller, pc *parsedCustomer) (Customer, *customer.Input, error) {
	if pc == nil {
		return Customer{Name: WalkInName}, nil, nil
	}
	if pc.id != nil {
		cu, err := s.customers.Get(ctx, c.ShopID, *pc.id)
		if err != nil {
			return Customer{}, nil, err
		}
		return snapshotOf(cu, "", ""), nil, nil
	}
	snap := Customer{Name: pc.name, Phone: pc.phone, Address: pc.address, GSTIN: pc.gstin}
	if pc.phone == "" {
		return snap, nil, nil
	}
	cu, err := s.customers.FindByPhone(ctx, c.ShopID, pc.phone)
	switch {
	case err == nil:
		return snapshotOf(cu, pc.address, pc.gstin), nil, nil
	case !errors.Is(err, customer.ErrNotFound):
		return Customer{}, nil, err
	case c.CanCreateCustomer:
		return snap, &customer.Input{Name: pc.name, Phone: pc.phone, Address: pc.address, GSTIN: pc.gstin}, nil
	}
	return snap, nil, nil
}

// snapshotOf copies a shop customer onto a bill; address and GSTIN typed
// at the counter win over the stored ones.
func snapshotOf(cu customer.Customer, address, gstin string) Customer {
	id := cu.ID
	snap := Customer{ShopCustomerID: &id, Name: cu.Name, Phone: cu.Phone, Address: cu.Address, GSTIN: cu.GSTIN}
	if address != "" {
		snap.Address = address
	}
	if gstin != "" {
		snap.GSTIN = gstin
	}
	return snap
}

// sellerSnapshot copies the shop onto a bill. Payment details are copied
// only for the modes the shop accepts at that moment (UPI ID, name and QR
// when UPI is on; the bank account when bank transfer is on).
func sellerSnapshot(sh shop.Shop) Seller {
	pay := sh.Settings.Payment
	var sp SellerPayment
	if pay.AcceptUPI {
		sp = SellerPayment{UPIID: pay.UPIID, UPIName: pay.UPIName, HasQRImage: pay.HasQRImage}
	}
	if b := pay.Bank; b != nil && pay.AcceptBankTransfer {
		sp.Bank = &SellerBank{AccountName: b.AccountName, AccountNumber: b.AccountNumber, IFSC: b.IFSC, BankName: b.BankName, Branch: b.Branch}
	}
	inv := sh.Settings.Invoice
	return Seller{
		Name: sh.Name,
		Address: SellerAddress{
			Line1: sh.Address.Line1, Line2: sh.Address.Line2, City: sh.Address.City, District: sh.Address.District,
			State: sh.Address.State, PinCode: sh.Address.PinCode,
		},
		Phone: sh.Contact.Phone, Email: sh.Contact.Email, GSTIN: sh.GSTIN,
		Invoice: SellerInvoice{FooterNote: inv.FooterNote, TermsText: inv.TermsText, ShowGSTBreakup: inv.ShowGSTBreakup},
		Payment: sp,
	}
}

func (s *Service) userName(ctx context.Context, id bson.ObjectID) string {
	if s.users == nil {
		return ""
	}
	us, err := s.users.FindByIDs(ctx, []bson.ObjectID{id})
	if err != nil || len(us) != 1 {
		return ""
	}
	return us[0].Name
}

// ---- reads ----

// Get loads a bill. Without bill.view_all only the caller's own bills
// are visible (another member's bill is ErrNotFound).
func (s *Service) Get(ctx context.Context, c Caller, id bson.ObjectID) (Bill, error) {
	b, err := s.repo.FindInShop(ctx, c.ShopID, id)
	if err != nil {
		return Bill{}, err
	}
	if !c.CanViewAll && b.CreatedBy.UserID != c.UserID {
		return Bill{}, ErrNotFound
	}
	return b, nil
}

// ListQuery is a bill list request (raw query values).
type ListQuery struct {
	Q, From, To, Status, PaymentStatus, PaymentMethod, CreatedBy, Sort string
	CustomerID                                                         *bson.ObjectID
	Skip, Limit                                                        int64
}

func (s *Service) filter(c Caller, q ListQuery) (ListFilter, error) {
	verr := &validation.Error{}
	text := strings.Join(strings.Fields(q.Q), " ")
	if len([]rune(text)) > maxQueryLen {
		verr.Add("q", "max", "Must be at most 100 characters.")
	}
	for _, d := range []struct{ field, v string }{{"from", q.From}, {"to", q.To}} {
		if d.v != "" && !shop.ParseDate(d.v) {
			verr.Add(d.field, "date", "Must be a date in YYYY-MM-DD format.")
		}
	}
	if q.From != "" && q.To != "" && q.From > q.To {
		verr.Add("to", "gtefield", "Must be on or after from.")
	}
	switch q.Status {
	case "", string(StatusCompleted), string(StatusCancelled):
	default:
		verr.Add("status", "oneof", "Must be completed or cancelled.")
	}
	paymentStatus := paymentStatuses(verr, q.PaymentStatus)
	if q.PaymentMethod != "" && !ValidMethod(q.PaymentMethod) {
		verr.Add("paymentMethod", "oneof", "Must be one of: cash, upi, card, other.")
	}
	switch q.Sort {
	case "", SortNewest, SortGrandTotal:
	default:
		verr.Add("sort", "oneof", "Must be -createdAt or -grandTotal.")
	}
	f := ListFilter{
		ShopID: c.ShopID, From: q.From, To: q.To, Status: q.Status, PaymentStatus: paymentStatus,
		PaymentMethod: q.PaymentMethod, CustomerID: q.CustomerID, Sort: q.Sort, Skip: q.Skip, Limit: q.Limit,
	}
	switch {
	case !c.CanViewAll:
		// Employees only ever see their own bills, whatever they ask for.
		uid := c.UserID
		f.CreatedBy = &uid
	case q.CreatedBy != "":
		id, err := bson.ObjectIDFromHex(q.CreatedBy)
		if err != nil {
			verr.Add("createdBy", "objectid", "Must be a user ID.")
		}
		f.CreatedBy = &id
	}
	if err := verr.OrNil(); err != nil {
		return ListFilter{}, err
	}
	if text != "" {
		f.Search = append(bson.A{bson.D{{Key: "invoiceNumber", Value: bson.Regex{Pattern: quoteMeta(text), Options: "i"}}}},
			customer.SearchClauses(text, "customer.name", "customer.phone")...)
	}
	return f, nil
}

// paymentStatuses parses a comma-separated list of payment statuses
// ("pending,partial"); duplicates are dropped.
func paymentStatuses(verr *validation.Error, raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, v := range strings.Split(raw, ",") {
		v = strings.TrimSpace(v)
		switch v {
		case PaymentPaid, PaymentPartial, PaymentPending:
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		default:
			verr.Add("paymentStatus", "oneof", "Must be paid, partial or pending, or a comma-separated list of them.")
			return nil
		}
	}
	return out
}

// List returns one page of bill summaries, the total and the summary of
// every completed bill that matches.
func (s *Service) List(ctx context.Context, c Caller, q ListQuery) ([]Bill, int64, ListSummary, error) {
	f, err := s.filter(c, q)
	if err != nil {
		return nil, 0, ListSummary{}, err
	}
	bills, total, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, 0, ListSummary{}, err
	}
	sum, err := s.repo.Summarize(ctx, f)
	if err != nil {
		return nil, 0, ListSummary{}, err
	}
	return bills, total, sum, nil
}

// CustomerBillsQuery is a customer's bill list request (raw query values).
type CustomerBillsQuery struct {
	Status, PaymentStatus string
	Skip, Limit           int64
}

// ListForCustomer returns one page of a shop customer's bills, newest
// first (own bills only without bill.view_all), optionally narrowed by
// status and a comma-separated payment-status list.
func (s *Service) ListForCustomer(ctx context.Context, c Caller, customerID bson.ObjectID, q CustomerBillsQuery) ([]Bill, int64, error) {
	if _, err := s.customers.Get(ctx, c.ShopID, customerID); err != nil {
		return nil, 0, err
	}
	f, err := s.filter(c, ListQuery{
		CustomerID: &customerID, Status: q.Status, PaymentStatus: q.PaymentStatus, Skip: q.Skip, Limit: q.Limit,
	})
	if err != nil {
		return nil, 0, err
	}
	return s.repo.List(ctx, f)
}

// ---- cancel ----

// Cancel cancels a completed bill once, in one transaction: status,
// sale_reversal movements restoring quantity + free quantity, a khata
// reversal of the remaining due (payments already received stay
// recorded) and the customer's stats. Audited. A second cancel is
// ErrInvalidTransition.
func (s *Service) Cancel(ctx context.Context, c Caller, id bson.ObjectID, in CancelInput) (Bill, error) {
	verr := &validation.Error{}
	reason := customer.CheckText(verr, "reason", in.Reason, maxReasonLen)
	if reason == "" {
		verr.Add("reason", "required", "This field is required.")
	}
	if err := verr.OrNil(); err != nil {
		return Bill{}, err
	}
	by := Actor{UserID: c.UserID, Name: s.userName(ctx, c.UserID)}
	var out Bill
	err := s.tx.InTransaction(ctx, func(ctx context.Context) error {
		now := s.now()
		b, err := s.repo.Cancel(ctx, c.ShopID, id, by, reason, now)
		if err != nil {
			return err
		}
		lines := make([]inventory.Line, 0, len(b.Items))
		for _, it := range b.Items {
			lines = append(lines, inventory.Line{ProductID: it.ProductID, Quantity: it.Quantity + it.FreeQuantity})
		}
		billID := b.ID
		if _, err := s.stock.Apply(ctx, c.ShopID, lines, inventory.KindSaleReversal,
			inventory.Source{Type: inventory.SourceBill, ID: &billID, Label: b.InvoiceNumber},
			inventory.Actor{UserID: c.UserID, Name: by.Name, Role: c.Role}); err != nil {
			return err
		}
		if cid := b.Customer.ShopCustomerID; cid != nil {
			if b.Payment.DuePaise > 0 && b.KhataEntryID != nil {
				if _, err := s.ledger.Post(ctx, khata.Entry{
					ShopID: c.ShopID, ShopCustomerID: *cid, Type: khata.TypeReversal, AmountPaise: b.Payment.DuePaise,
					BillID: &billID, InvoiceNumber: b.InvoiceNumber, Note: "Bill cancelled: " + reason,
					EntryDate: shop.Today(now), CreatedBy: khata.Actor{UserID: by.UserID, Name: by.Name},
					ReversedEntryID: b.KhataEntryID, ReversedType: khata.TypeDebit,
				}, nil); err != nil {
					return err
				}
			}
			if err := s.customers.AddBill(ctx, c.ShopID, *cid, -1, -b.Totals.GrandTotalPaise, nil); err != nil {
				return err
			}
		}
		out = b
		return nil
	})
	if err != nil {
		return Bill{}, err
	}
	if s.audit != nil {
		sid := c.ShopID
		_ = s.audit.Record(ctx, audit.Entry{
			ShopID: &sid, Actor: &audit.Actor{UserID: c.UserID, MembershipRole: c.Role}, Action: audit.ActionBillCancelled,
			Entity: &audit.Entity{Type: "bill", ID: out.ID},
			Summary: bson.M{
				"invoiceNumber": out.InvoiceNumber, "reason": reason, "grandTotalPaise": out.Totals.GrandTotalPaise,
				"dueReversedPaise": out.Payment.DuePaise,
			},
		})
	}
	return out, nil
}

// ---- khata.Bills: payment allocation ----

// OpenDues lists the customer's completed bills with something due, oldest first.
func (s *Service) OpenDues(ctx context.Context, shopID, customerID bson.ObjectID) ([]khata.Due, error) {
	bills, err := s.repo.OpenDues(ctx, shopID, customerID)
	if err != nil {
		return nil, err
	}
	out := make([]khata.Due, 0, len(bills))
	for _, b := range bills {
		out = append(out, khata.Due{BillID: b.ID, InvoiceNumber: b.InvoiceNumber, DuePaise: b.Payment.DuePaise})
	}
	return out, nil
}

// BillDue returns one of the customer's bills as a due.
func (s *Service) BillDue(ctx context.Context, shopID, customerID, billID bson.ObjectID) (khata.Due, error) {
	b, err := s.repo.FindInShop(ctx, shopID, billID)
	if errors.Is(err, ErrNotFound) {
		return khata.Due{}, khata.ErrBillNotFound
	}
	if err != nil {
		return khata.Due{}, err
	}
	if b.Customer.ShopCustomerID == nil || *b.Customer.ShopCustomerID != customerID {
		return khata.Due{}, khata.ErrBillNotFound
	}
	if b.Status != StatusCompleted {
		return khata.Due{}, khata.ErrBillNotOpen
	}
	return khata.Due{BillID: b.ID, InvoiceNumber: b.InvoiceNumber, DuePaise: b.Payment.DuePaise}, nil
}

// ApplyPayment moves amount between a completed bill's due and paid.
func (s *Service) ApplyPayment(ctx context.Context, shopID, billID bson.ObjectID, amount int64) error {
	ok, err := s.repo.ApplyPayment(ctx, shopID, billID, amount, s.now())
	if err != nil {
		return err
	}
	if !ok {
		return khata.ErrBillNotOpen
	}
	return nil
}
