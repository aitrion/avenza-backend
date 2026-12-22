package order

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/billing"
	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/counter"
	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/notification"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Shops loads shops (implemented by the shop service).
type Shops interface {
	Get(ctx context.Context, id bson.ObjectID) (shop.Shop, error)
}

// Platform reports the platform marketplace switch (implemented by platformsettings).
type Platform interface {
	MarketplaceEnabled(ctx context.Context) (bool, error)
}

// Members finds memberships (implemented by the membership service).
type Members interface {
	FindByShopUser(ctx context.Context, shopID, userID bson.ObjectID) (membership.Membership, error)
	OwnersOf(ctx context.Context, shopIDs []bson.ObjectID) (map[bson.ObjectID]membership.Membership, error)
}

// Users loads users (implemented by the user service).
type Users interface {
	GetByID(ctx context.Context, id bson.ObjectID) (user.User, error)
}

// Products loads a shop's products (implemented by the catalogue service).
type Products interface {
	ProductsByIDs(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]catalog.Product, error)
}

// Stock reserves, releases and fulfils stock and reads levels
// (implemented by the inventory service, the only writer of stock).
type Stock interface {
	Apply(ctx context.Context, shopID bson.ObjectID, lines []inventory.Line, kind inventory.Kind, src inventory.Source, actor inventory.Actor) ([]inventory.Movement, error)
	Levels(ctx context.Context, shopID bson.ObjectID, productIDs []bson.ObjectID) (map[bson.ObjectID]inventory.Level, error)
}

// Sequences issues order numbers (implemented by the counter repository).
type Sequences interface {
	Ensure(ctx context.Context, shopID bson.ObjectID, name string) error
	Next(ctx context.Context, shopID bson.ObjectID, name string) (int64, error)
}

// Bills creates the bill of a completed order (implemented by the billing service).
type Bills interface {
	EnsureInvoiceSequence(ctx context.Context, shopID bson.ObjectID) error
	CreateForOrder(ctx context.Context, shopID bson.ObjectID, in billing.OrderBillInput) (billing.Bill, error)
}

// Customers finds or creates the shop customer of an order's user
// (implemented by the customer service).
type Customers interface {
	ForUser(ctx context.Context, shopID, createdBy bson.ObjectID, u customer.UserRef) (customer.Customer, error)
}

// Transactor runs a function in a MongoDB transaction.
type Transactor interface {
	InTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Notifier sends order emails (implemented by *notification.Emailer).
type Notifier interface {
	SendOrder(ctx context.Context, ev notification.OrderEvent, m notification.OrderEmail) error
}

// Deps are the service's collaborators.
type Deps struct {
	Repo      *Repository
	Shops     Shops
	Platform  Platform
	Members   Members
	Users     Users
	Products  Products
	Stock     Stock
	Sequences Sequences
	Bills     Bills
	Customers Customers
	Tx        Transactor
	Audit     Auditor
	Notifier  Notifier
	Logger    *zap.Logger
}

// Service implements online orders.
type Service struct {
	repo      *Repository
	shops     Shops
	platform  Platform
	members   Members
	users     Users
	products  Products
	stock     Stock
	seq       Sequences
	bills     Bills
	customers Customers
	tx        Transactor
	audit     Auditor
	notifier  Notifier
	log       *zap.Logger
	now       func() time.Time
}

// NewService creates the order service.
func NewService(d Deps) *Service {
	log := d.Logger
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		repo: d.Repo, shops: d.Shops, platform: d.Platform, members: d.Members, users: d.Users, products: d.Products,
		stock: d.Stock, seq: d.Sequences, bills: d.Bills, customers: d.Customers, tx: d.Tx, audit: d.Audit,
		notifier: d.Notifier, log: log,
		now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) },
	}
}

// ShopCaller is the shop member acting on an order.
type ShopCaller struct {
	ShopID bson.ObjectID
	UserID bson.ObjectID
	Role   string
}

// Web routes linked from emails.
const (
	customerOrderPath = "/account/orders/"
	shopOrdersPath    = "/business/%s/orders/"
)

// ---- placing ----

// customerUser loads the caller and requires a verified, enabled account.
func (s *Service) customerUser(ctx context.Context, id bson.ObjectID) (user.User, error) {
	u, err := s.users.GetByID(ctx, id)
	if errors.Is(err, user.ErrNotFound) {
		return user.User{}, ErrEmailNotVerified
	}
	if err != nil {
		return user.User{}, err
	}
	if !u.EmailVerified() || u.Status == user.StatusDisabled {
		return user.User{}, ErrEmailNotVerified
	}
	return u, nil
}

// draft is a priced order that is not saved yet.
type draft struct {
	order Order
	lines []inventory.Line
}

// prepare checks the shop, the caller, the payment mode, fulfilment and
// products, and prices the order. Nothing is written.
func (s *Service) prepare(ctx context.Context, u user.User, p parsedPlace) (draft, error) {
	sh, err := s.shops.Get(ctx, p.shopID)
	if errors.Is(err, shop.ErrNotFound) {
		return draft{}, ErrShopNotFound
	}
	if err != nil {
		return draft{}, err
	}
	now := s.now()
	enabled, err := s.platform.MarketplaceEnabled(ctx)
	if err != nil {
		return draft{}, err
	}
	if !shop.OnMarketplace(sh, enabled, shop.Today(now)) {
		return draft{}, ErrShopNotFound
	}
	if !sh.Marketplace.AcceptsOrders {
		return draft{}, ErrNotAcceptingOrders
	}
	m, err := s.members.FindByShopUser(ctx, sh.ID, u.ID)
	switch {
	case err == nil && m.Status != membership.StatusDisabled:
		return draft{}, ErrCannotOrderOwnShop
	case err != nil && !errors.Is(err, membership.ErrNotFound):
		return draft{}, err
	}
	if !sh.Settings.Payment.AvailableModes().Accepts(p.mode) {
		return draft{}, ErrPaymentModeUnavailable
	}
	if p.fulfilment == FulfilmentDelivery && !sh.Marketplace.OffersDelivery {
		return draft{}, ErrDeliveryUnavailable
	}

	ids := make([]bson.ObjectID, 0, len(p.items))
	for _, it := range p.items {
		ids = append(ids, it.productID)
	}
	products, err := s.products.ProductsByIDs(ctx, sh.ID, ids)
	if err != nil {
		return draft{}, err
	}
	priceLines := make([]PriceLine, 0, len(p.items))
	lines := make([]inventory.Line, 0, len(p.items))
	for _, it := range p.items {
		pr, ok := products[it.productID]
		if !ok || pr.Status != catalog.ProductActive || !pr.MarketplaceVisible {
			return draft{}, &ProductUnavailableError{ProductID: it.productID}
		}
		priceLines = append(priceLines, PriceLine{Quantity: it.quantity, UnitPricePaise: pr.SellingPricePaise, TaxRateBps: pr.TaxRateBps})
		lines = append(lines, inventory.Line{ProductID: it.productID, Quantity: it.quantity})
	}
	tax := sh.Settings.Tax
	priced, totals := Price(priceLines, tax.GSTRegistered, tax.PricesIncludeTax)
	items := make([]Item, 0, len(p.items))
	for i, it := range p.items {
		pr := products[it.productID]
		items = append(items, Item{
			ProductID: pr.ID, Name: pr.Name, SKU: pr.SKU, Unit: string(pr.Unit), PackSize: pr.PackSize, Quantity: it.quantity,
			UnitPricePaise: pr.SellingPricePaise, TaxRateBps: pr.TaxRateBps,
			TaxablePaise: priced[i].TaxablePaise, TaxPaise: priced[i].TaxPaise, TotalPaise: priced[i].TotalPaise,
		})
	}
	payStatus := PaymentPending
	if p.reference != "" {
		payStatus = PaymentAwaitingConfirmation
	}
	expires := now.Add(ReservationTTL)
	return draft{
		order: Order{
			ShopID: sh.ID, ShopName: sh.Name,
			Customer:   Customer{UserID: u.ID, Name: u.Name, Phone: u.Phone, Email: u.Email},
			Fulfilment: p.fulfilment, DeliveryAddress: p.address, Items: items, Totals: totals,
			GSTRegistered: tax.GSTRegistered, PricesIncludeTax: tax.PricesIncludeTax,
			Payment: Payment{Mode: p.mode, Status: payStatus, Reference: p.reference},
			Status:  StatusPlaced, StatusHistory: []HistoryEntry{}, StockState: StockReserved, Note: p.note,
			ReservationExpiresAt: &expires, RequestID: reqctx.From(ctx).RequestID, CreatedAt: now, UpdatedAt: now,
		},
		lines: lines,
	}, nil
}

// Preview prices an order as Place would, without saving it or reserving
// stock. Unavailable products are *ProductUnavailableError and lines
// without enough stock *InsufficientStockError.
func (s *Service) Preview(ctx context.Context, userID bson.ObjectID, in PlaceInput) (Order, error) {
	u, err := s.customerUser(ctx, userID)
	if err != nil {
		return Order{}, err
	}
	p, err := parsePlace(in)
	if err != nil {
		return Order{}, err
	}
	d, err := s.prepare(ctx, u, p)
	if err != nil {
		return Order{}, err
	}
	ids := make([]bson.ObjectID, 0, len(d.lines))
	for _, l := range d.lines {
		ids = append(ids, l.ProductID)
	}
	levels, err := s.stock.Levels(ctx, d.order.ShopID, ids)
	if err != nil {
		return Order{}, err
	}
	for _, l := range d.lines {
		if avail := max(levels[l.ProductID].Available, 0); avail < l.Quantity {
			return Order{}, &InsufficientStockError{ProductID: l.ProductID, Available: avail}
		}
	}
	o := d.order
	o.Status, o.ReservationExpiresAt, o.StockState = "", nil, ""
	return o, nil
}

// Place saves an order in one transaction: order number, stock reserved
// (available -> reserved, all lines or none) and the order. key is the
// Idempotency-Key, unique per customer: the same key and request returns
// the stored order (replayed = true); the same key with a different
// request is ErrIdempotencyKeyReused. The shop owner is emailed.
func (s *Service) Place(ctx context.Context, userID bson.ObjectID, key string, in PlaceInput) (Order, bool, error) {
	key, err := CheckKey(key)
	if err != nil {
		return Order{}, false, err
	}
	u, err := s.customerUser(ctx, userID)
	if err != nil {
		return Order{}, false, err
	}
	hash := RequestHash(in)
	if o, err := s.repo.FindByKey(ctx, userID, key); err == nil {
		return replay(o, hash)
	} else if !errors.Is(err, ErrNotFound) {
		return Order{}, false, err
	}
	p, err := parsePlace(in)
	if err != nil {
		return Order{}, false, err
	}
	d, err := s.prepare(ctx, u, p)
	if err != nil {
		return Order{}, false, err
	}
	d.order.IdempotencyKey, d.order.RequestHash = key, hash
	shopID := d.order.ShopID
	if err := s.seq.Ensure(ctx, shopID, counter.SequenceOrder); err != nil {
		return Order{}, false, err
	}

	var saved Order
	err = s.tx.InTransaction(ctx, func(ctx context.Context) error {
		o := d.order
		o.ID = bson.NewObjectID()
		seq, err := s.seq.Next(ctx, shopID, counter.SequenceOrder)
		if err != nil {
			return err
		}
		o.OrderSeq, o.OrderNumber = seq, Number(seq)
		o.StatusHistory = []HistoryEntry{{Status: StatusPlaced, At: o.CreatedAt, By: &Actor{UserID: u.ID, Name: u.Name}}}
		id := o.ID
		if _, err := s.stock.Apply(ctx, shopID, d.lines, inventory.KindOrderReserve,
			inventory.Source{Type: inventory.SourceOrder, ID: &id, Label: o.OrderNumber},
			inventory.Actor{UserID: u.ID, Name: u.Name}); err != nil {
			return err
		}
		if err := s.repo.Insert(ctx, o); err != nil {
			return err
		}
		saved = o
		return nil
	})
	if errors.Is(err, errDuplicateKey) {
		o, ferr := s.repo.FindByKey(ctx, userID, key)
		if ferr != nil {
			return Order{}, false, ferr
		}
		return replay(o, hash)
	}
	if err != nil {
		return Order{}, false, customerStockError(err)
	}
	s.record(ctx, &audit.Actor{UserID: u.ID}, audit.ActionOrderPlaced, saved, bson.M{
		"grandTotalPaise": saved.Totals.GrandTotalPaise, "paymentMode": saved.Payment.Mode, "fulfilment": saved.Fulfilment,
	})
	s.notifyOwner(ctx, saved)
	return saved, false, nil
}

func replay(o Order, hash string) (Order, bool, error) {
	if o.RequestHash != hash {
		return Order{}, false, ErrIdempotencyKeyReused
	}
	return o, true, nil
}

// customerStockError turns the inventory's stock error into the
// customer-facing one (product and what is available, nothing else).
func customerStockError(err error) error {
	var se *inventory.StockError
	if errors.As(err, &se) && errors.Is(err, inventory.ErrInsufficientStock) {
		return &InsufficientStockError{ProductID: se.ProductID, Available: max(se.Available, 0)}
	}
	return err
}

// ---- customer actions ----

// ListQuery is an order list request (raw query values).
type ListQuery struct {
	Status, Q   string
	Skip, Limit int64
}

func parseStatuses(verr *validation.Error, raw string) []Status {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []Status
	seen := map[Status]bool{}
	for _, v := range strings.Split(raw, ",") {
		st := Status(strings.TrimSpace(v))
		if !st.Valid() {
			verr.Add("status", "oneof", "Must be an order status, or a comma-separated list of them.")
			return nil
		}
		if !seen[st] {
			seen[st] = true
			out = append(out, st)
		}
	}
	return out
}

// ListMine lists the caller's orders, newest first.
func (s *Service) ListMine(ctx context.Context, userID bson.ObjectID, q ListQuery) ([]Order, int64, error) {
	if _, err := s.customerUser(ctx, userID); err != nil {
		return nil, 0, err
	}
	verr := &validation.Error{}
	statuses := parseStatuses(verr, q.Status)
	if err := verr.OrNil(); err != nil {
		return nil, 0, err
	}
	return s.repo.List(ctx, ListFilter{Scope: UserScope(userID), Statuses: statuses, Skip: q.Skip, Limit: q.Limit})
}

// GetMine loads one of the caller's orders (ErrNotFound for anyone else's).
func (s *Service) GetMine(ctx context.Context, userID, id bson.ObjectID) (Order, error) {
	if _, err := s.customerUser(ctx, userID); err != nil {
		return Order{}, err
	}
	return s.repo.Find(ctx, UserScope(userID), id)
}

// CancelMine cancels the caller's order while it is still placed,
// releasing its stock exactly once. The customer is emailed.
func (s *Service) CancelMine(ctx context.Context, userID, id bson.ObjectID, in ReasonInput) (Order, error) {
	u, err := s.customerUser(ctx, userID)
	if err != nil {
		return Order{}, err
	}
	verr := &validation.Error{}
	reason := requiredText(verr, "reason", in.Reason, maxReasonLen)
	if err := verr.OrNil(); err != nil {
		return Order{}, err
	}
	o, err := s.move(ctx, UserScope(userID), id, step{to: StatusCancelled, who: byCustomer, note: reason},
		&Actor{UserID: u.ID, Name: u.Name}, &audit.Actor{UserID: u.ID})
	if err != nil {
		return Order{}, err
	}
	s.notifyCustomer(ctx, notification.OrderCancelled, o, reason)
	return o, nil
}

// AddReference records the customer's UPI transaction ID / UTR or bank
// reference while the payment is not paid (UPI or bank transfer orders
// that are still open); the payment becomes awaiting_confirmation.
func (s *Service) AddReference(ctx context.Context, userID, id bson.ObjectID, in ReferenceInput) (Order, error) {
	u, err := s.customerUser(ctx, userID)
	if err != nil {
		return Order{}, err
	}
	verr := &validation.Error{}
	ref := CheckReference(verr, "reference", in.Reference)
	if ref == "" && len(verr.Fields) == 0 {
		verr.Add("reference", "required", "This field is required.")
	}
	if err := verr.OrNil(); err != nil {
		return Order{}, err
	}
	sc := UserScope(userID)
	o, err := s.repo.Apply(ctx, sc, id, Update{
		Where: bson.D{
			{Key: "status", Value: bson.D{{Key: "$in", Value: OpenStatuses}}},
			{Key: "payment.mode", Value: bson.D{{Key: "$in", Value: bson.A{shop.ModeUPI, shop.ModeBankTransfer}}}},
			{Key: "payment.status", Value: bson.D{{Key: "$ne", Value: PaymentPaid}}},
		},
		Set: bson.D{{Key: "payment.reference", Value: ref}, {Key: "payment.status", Value: PaymentAwaitingConfirmation}},
	}, s.now())
	if errors.Is(err, errNoMatch) {
		return Order{}, s.explainPayment(ctx, sc, id)
	}
	if err != nil {
		return Order{}, err
	}
	s.record(ctx, &audit.Actor{UserID: u.ID}, audit.ActionOrderPaymentReferenceAdded, o, bson.M{"paymentMode": o.Payment.Mode})
	return o, nil
}

// ---- shop reads ----

// ShopList is one page of a shop's orders plus its counts by status.
type ShopList struct {
	Orders []Order
	Total  int64
	Counts map[Status]int64
}

// ListShop lists the shop's orders, newest first, with counts by status.
func (s *Service) ListShop(ctx context.Context, shopID bson.ObjectID, q ListQuery) (ShopList, error) {
	verr := &validation.Error{}
	statuses := parseStatuses(verr, q.Status)
	text := strings.Join(strings.Fields(q.Q), " ")
	if len([]rune(text)) > maxQueryLen {
		verr.Add("q", "max", "Must be at most 100 characters.")
	}
	if err := verr.OrNil(); err != nil {
		return ShopList{}, err
	}
	orders, total, err := s.repo.List(ctx, ListFilter{Scope: ShopScope(shopID), Statuses: statuses, Text: text, Skip: q.Skip, Limit: q.Limit})
	if err != nil {
		return ShopList{}, err
	}
	counts, err := s.repo.StatusCounts(ctx, shopID)
	if err != nil {
		return ShopList{}, err
	}
	return ShopList{Orders: orders, Total: total, Counts: counts}, nil
}

// GetShop loads one of the shop's orders.
func (s *Service) GetShop(ctx context.Context, shopID, id bson.ObjectID) (Order, error) {
	return s.repo.Find(ctx, ShopScope(shopID), id)
}

// StatusCounts counts the shop's orders by status (the dashboard).
func (s *Service) StatusCounts(ctx context.Context, shopID bson.ObjectID) (map[Status]int64, error) {
	return s.repo.StatusCounts(ctx, shopID)
}

// Recent returns the shop's newest orders (the dashboard).
func (s *Service) Recent(ctx context.Context, shopID bson.ObjectID, limit int64) ([]Order, error) {
	out, _, err := s.repo.List(ctx, ListFilter{Scope: ShopScope(shopID), Limit: limit})
	return out, err
}

// ---- shop actions ----

func (s *Service) memberActor(ctx context.Context, c ShopCaller) (*Actor, *audit.Actor) {
	name := ""
	if u, err := s.users.GetByID(ctx, c.UserID); err == nil {
		name = u.Name
	}
	return &Actor{UserID: c.UserID, Name: name}, &audit.Actor{UserID: c.UserID, MembershipRole: c.Role}
}

// Accept accepts a placed order; it no longer expires. The customer is emailed.
func (s *Service) Accept(ctx context.Context, c ShopCaller, id bson.ObjectID) (Order, error) {
	by, aa := s.memberActor(ctx, c)
	o, err := s.move(ctx, ShopScope(c.ShopID), id, step{to: StatusAccepted, who: byShop, unset: []string{"reservationExpiresAt"}}, by, aa)
	if err != nil {
		return Order{}, err
	}
	s.notifyCustomer(ctx, notification.OrderAccepted, o, "")
	return o, nil
}

// Preparing marks an accepted order as being prepared.
func (s *Service) Preparing(ctx context.Context, c ShopCaller, id bson.ObjectID) (Order, error) {
	by, aa := s.memberActor(ctx, c)
	return s.move(ctx, ShopScope(c.ShopID), id, step{to: StatusPreparing, who: byShop}, by, aa)
}

// Ready marks an order as ready for pickup or delivery. The customer is emailed.
func (s *Service) Ready(ctx context.Context, c ShopCaller, id bson.ObjectID) (Order, error) {
	by, aa := s.memberActor(ctx, c)
	o, err := s.move(ctx, ShopScope(c.ShopID), id, step{to: StatusReady, who: byShop}, by, aa)
	if err != nil {
		return Order{}, err
	}
	s.notifyCustomer(ctx, notification.OrderReady, o, "")
	return o, nil
}

// Reject rejects a placed order, releasing its stock exactly once. The
// customer is emailed.
func (s *Service) Reject(ctx context.Context, c ShopCaller, id bson.ObjectID, in ReasonInput) (Order, error) {
	return s.closeByShop(ctx, c, id, in, StatusRejected, notification.OrderRejected)
}

// Cancel cancels an accepted, preparing or ready order, releasing its
// stock exactly once. The customer is emailed.
func (s *Service) Cancel(ctx context.Context, c ShopCaller, id bson.ObjectID, in ReasonInput) (Order, error) {
	return s.closeByShop(ctx, c, id, in, StatusCancelled, notification.OrderCancelled)
}

func (s *Service) closeByShop(ctx context.Context, c ShopCaller, id bson.ObjectID, in ReasonInput, to Status, ev notification.OrderEvent) (Order, error) {
	verr := &validation.Error{}
	reason := requiredText(verr, "reason", in.Reason, maxReasonLen)
	if err := verr.OrNil(); err != nil {
		return Order{}, err
	}
	by, aa := s.memberActor(ctx, c)
	o, err := s.move(ctx, ShopScope(c.ShopID), id, step{to: to, who: byShop, note: reason}, by, aa)
	if err != nil {
		return Order{}, err
	}
	s.notifyCustomer(ctx, ev, o, reason)
	return o, nil
}

// ConfirmPayment records that the shop received the UPI or bank payment
// of an open order (method upi or other; by default upi for UPI orders and
// other for bank transfers). Cash orders are paid on completion. Audited.
func (s *Service) ConfirmPayment(ctx context.Context, c ShopCaller, id bson.ObjectID, in ConfirmInput) (Order, error) {
	method := strings.TrimSpace(in.Method)
	if method != "" && method != billing.MethodUPI && method != billing.MethodOther {
		return Order{}, validation.Field("method", "oneof", "Must be upi or other.")
	}
	sc := ShopScope(c.ShopID)
	cur, err := s.repo.Find(ctx, sc, id)
	if err != nil {
		return Order{}, err
	}
	if method == "" {
		method = DefaultConfirmMethod(cur.Payment.Mode)
	}
	by, aa := s.memberActor(ctx, c)
	now := s.now()
	o, err := s.repo.Apply(ctx, sc, id, Update{
		Where: bson.D{
			{Key: "status", Value: bson.D{{Key: "$in", Value: OpenStatuses}}},
			{Key: "payment.mode", Value: bson.D{{Key: "$in", Value: bson.A{shop.ModeUPI, shop.ModeBankTransfer}}}},
			{Key: "payment.status", Value: bson.D{{Key: "$ne", Value: PaymentPaid}}},
		},
		Set: bson.D{
			{Key: "payment.status", Value: PaymentPaid}, {Key: "payment.method", Value: method},
			{Key: "payment.confirmedAt", Value: now}, {Key: "payment.confirmedBy", Value: *by}, {Key: "payment.paidAt", Value: now},
		},
	}, now)
	if errors.Is(err, errNoMatch) {
		return Order{}, s.explainPayment(ctx, sc, id)
	}
	if err != nil {
		return Order{}, err
	}
	s.record(ctx, aa, audit.ActionOrderPaymentConfirmed, o, bson.M{
		"method": method, "paymentMode": o.Payment.Mode, "grandTotalPaise": o.Totals.GrandTotalPaise,
	})
	return o, nil
}

// PaymentNotReceived puts an open order's payment back to pending (from
// awaiting_confirmation or paid) and emails the customer the shop's note.
// Audited.
func (s *Service) PaymentNotReceived(ctx context.Context, c ShopCaller, id bson.ObjectID, in NoteInput) (Order, error) {
	verr := &validation.Error{}
	note := requiredText(verr, "note", in.Note, maxNoteLen)
	if err := verr.OrNil(); err != nil {
		return Order{}, err
	}
	sc := ShopScope(c.ShopID)
	_, aa := s.memberActor(ctx, c)
	o, err := s.repo.Apply(ctx, sc, id, Update{
		Where: bson.D{
			{Key: "status", Value: bson.D{{Key: "$in", Value: OpenStatuses}}},
			{Key: "payment.status", Value: bson.D{{Key: "$in", Value: bson.A{PaymentAwaitingConfirmation, PaymentPaid}}}},
		},
		Set:   bson.D{{Key: "payment.status", Value: PaymentPending}},
		Unset: []string{"payment.method", "payment.confirmedAt", "payment.confirmedBy", "payment.paidAt"},
	}, s.now())
	if errors.Is(err, errNoMatch) {
		return Order{}, s.explainPayment(ctx, sc, id)
	}
	if err != nil {
		return Order{}, err
	}
	s.record(ctx, aa, audit.ActionOrderPaymentNotReceived, o, bson.M{"note": note, "paymentMode": o.Payment.Mode})
	s.notifyCustomer(ctx, notification.OrderPaymentNotReceived, o, note)
	return o, nil
}

// completionPayment decides what the order's bill records: a paid order
// is billed as fully paid with its recorded method; otherwise the shop
// must give the method and the amount collected.
func completionPayment(o Order, in CompleteInput) (string, *int64, error) {
	if o.Payment.Status == PaymentPaid {
		m := o.Payment.Method
		if m == "" {
			m = DefaultConfirmMethod(o.Payment.Mode)
		}
		return m, nil, nil
	}
	verr := &validation.Error{}
	method := strings.TrimSpace(in.PaymentMethod)
	switch {
	case method == "":
		verr.Add("paymentMethod", "required", "Record how the customer paid (the payment is not confirmed yet).")
	case !billing.ValidMethod(method):
		verr.Add("paymentMethod", "oneof", "Must be one of: cash, upi, card, other.")
	}
	switch {
	case in.PaidPaise == nil:
		verr.Add("paidPaise", "required", "Record the amount collected (the payment is not confirmed yet).")
	case *in.PaidPaise < 0:
		verr.Add("paidPaise", "gte", "Must be at least 0.")
	}
	if err := verr.OrNil(); err != nil {
		return "", nil, err
	}
	return method, in.PaidPaise, nil
}

// Complete completes a ready order in one transaction: the status change,
// the reserved stock fulfilled (reserved -> gone, no second deduction),
// the order's shop customer found or created and linked to the customer's
// account, and the bill created through the billing service with orderId,
// at the order's prices (a due goes to the khata like any bill). Audited.
func (s *Service) Complete(ctx context.Context, c ShopCaller, id bson.ObjectID, in CompleteInput) (Order, error) {
	sc := ShopScope(c.ShopID)
	pre, err := s.repo.Find(ctx, sc, id)
	if err != nil {
		return Order{}, err
	}
	if pre.Status != StatusReady {
		return Order{}, &StatusError{Current: pre.Status}
	}
	if _, _, err := completionPayment(pre, in); err != nil {
		return Order{}, err
	}
	ref := customer.UserRef{ID: pre.Customer.UserID, Name: pre.Customer.Name, Phone: pre.Customer.Phone, Email: pre.Customer.Email}
	if u, err := s.users.GetByID(ctx, pre.Customer.UserID); err == nil {
		ref = customer.UserRef{ID: u.ID, Name: u.Name, Phone: user.LinkablePhone(u), Email: u.Email}
	}
	if err := s.bills.EnsureInvoiceSequence(ctx, c.ShopID); err != nil {
		return Order{}, err
	}
	by, aa := s.memberActor(ctx, c)
	billID := bson.NewObjectID()
	var bill billing.Bill
	o, err := s.move(ctx, sc, id, step{
		to: StatusCompleted, who: byShop,
		where: bson.D{{Key: "stockState", Value: StockReserved}},
		set:   bson.D{{Key: "stockState", Value: StockFulfilled}, {Key: "billId", Value: billID}},
		inTx: func(ctx context.Context, o Order) (Order, error) {
			method, paid, err := completionPayment(o, in)
			if err != nil {
				return Order{}, err
			}
			oid := o.ID
			if _, err := s.stock.Apply(ctx, o.ShopID, stockLines(o), inventory.KindOrderFulfil,
				inventory.Source{Type: inventory.SourceOrder, ID: &oid, Label: o.OrderNumber},
				inventory.Actor{UserID: c.UserID, Name: by.Name, Role: c.Role}); err != nil {
				return Order{}, err
			}
			cu, err := s.customers.ForUser(ctx, o.ShopID, c.UserID, ref)
			if errors.Is(err, customer.ErrPhoneTaken) {
				return Order{}, ErrConflict
			}
			if err != nil {
				return Order{}, err
			}
			billLines := make([]billing.OrderLine, 0, len(o.Items))
			for _, it := range o.Items {
				billLines = append(billLines, billing.OrderLine{
					ProductID: it.ProductID, Name: it.Name, Unit: it.Unit, PackSize: it.PackSize,
					Quantity: it.Quantity, UnitPricePaise: it.UnitPricePaise, TaxRateBps: it.TaxRateBps,
				})
			}
			b, err := s.bills.CreateForOrder(ctx, o.ShopID, billing.OrderBillInput{
				BillID: billID, OrderID: o.ID, OrderNumber: o.OrderNumber, Customer: cu, Lines: billLines,
				GSTRegistered: o.GSTRegistered, PricesIncludeTax: o.PricesIncludeTax,
				Method: method, PaidPaise: paid, OrderTotalPaise: o.Totals.GrandTotalPaise, Reference: o.Payment.Reference,
				ActorID: c.UserID, ActorName: by.Name,
			})
			if err != nil {
				return Order{}, err
			}
			bill = b
			now := s.now()
			set := bson.D{{Key: "payment.method", Value: b.Payment.Method}}
			if b.Payment.Status == billing.PaymentPaid && o.Payment.Status != PaymentPaid {
				set = append(set, bson.E{Key: "payment.status", Value: PaymentPaid}, bson.E{Key: "payment.paidAt", Value: now})
			}
			return s.repo.Apply(ctx, sc, o.ID, Update{Set: set}, now)
		},
	}, by, aa)
	if err != nil {
		return Order{}, err
	}
	s.record(ctx, aa, audit.ActionOrderBillCreated, o, bson.M{
		"billId": bill.ID, "invoiceNumber": bill.InvoiceNumber, "grandTotalPaise": bill.Totals.GrandTotalPaise,
		"paidPaise": bill.Payment.PaidPaise, "duePaise": bill.Payment.DuePaise, "method": bill.Payment.Method,
	})
	return o, nil
}

// ---- transitions ----

// step is one status change.
type step struct {
	to    Status
	who   actorKind
	note  string
	where bson.D
	set   bson.D
	unset []string
	// inTx runs in the transaction after the status update and returns
	// the order as it should be reported.
	inTx func(ctx context.Context, o Order) (Order, error)
}

func stockLines(o Order) []inventory.Line {
	lines := make([]inventory.Line, 0, len(o.Items))
	for _, it := range o.Items {
		lines = append(lines, inventory.Line{ProductID: it.ProductID, Quantity: it.Quantity})
	}
	return lines
}

// move applies a status change in one transaction: a conditional update
// on the current status (one of the states the actor may move from) that
// pushes statusHistory, then, for rejected/cancelled/expired, the stock
// release (conditional on the stock still being reserved, so it happens
// exactly once), then st.inTx. Two concurrent moves of the same order
// conflict in MongoDB; the retried one finds the new status and fails
// with *StatusError. Audited as "order.<status>".
func (s *Service) move(ctx context.Context, sc Scope, id bson.ObjectID, st step, by *Actor, aa *audit.Actor) (Order, error) {
	from := sourcesFor(st.to, st.who)
	if len(from) == 0 {
		return Order{}, errors.New("order: transition not allowed for this actor")
	}
	release := releasesStock(st.to)
	var out Order
	err := s.tx.InTransaction(ctx, func(ctx context.Context) error {
		now := s.now()
		where := append(bson.D{{Key: "status", Value: bson.D{{Key: "$in", Value: from}}}}, st.where...)
		set := append(bson.D{{Key: "status", Value: st.to}}, st.set...)
		unset := st.unset
		if release {
			where = append(where, bson.E{Key: "stockState", Value: StockReserved})
			set = append(set, bson.E{Key: "stockState", Value: StockReleased})
			unset = append(append([]string{}, unset...), "reservationExpiresAt")
		}
		o, err := s.repo.Apply(ctx, sc, id, Update{
			Where: where, Set: set, Unset: unset, Push: &HistoryEntry{Status: st.to, At: now, By: by, Note: st.note},
		}, now)
		if err != nil {
			return err
		}
		if release {
			oid := o.ID
			var ia inventory.Actor
			if by != nil {
				ia = inventory.Actor{UserID: by.UserID, Name: by.Name}
				if aa != nil {
					ia.Role = aa.MembershipRole
				}
			}
			if _, err := s.stock.Apply(ctx, o.ShopID, stockLines(o), inventory.KindOrderRelease,
				inventory.Source{Type: inventory.SourceOrder, ID: &oid, Label: o.OrderNumber}, ia); err != nil {
				return err
			}
		}
		if st.inTx != nil {
			if o, err = st.inTx(ctx, o); err != nil {
				return err
			}
		}
		out = o
		return nil
	})
	if errors.Is(err, errNoMatch) {
		return Order{}, s.explain(ctx, sc, id)
	}
	if err != nil {
		return Order{}, err
	}
	summary := bson.M{"grandTotalPaise": out.Totals.GrandTotalPaise}
	if st.note != "" {
		summary["reason"] = st.note
	}
	if release {
		summary["stockReleased"] = true
	}
	s.record(ctx, aa, "order."+string(st.to), out, summary)
	return out, nil
}

// explain turns a failed conditional status update into ErrNotFound or
// *StatusError with the current status.
func (s *Service) explain(ctx context.Context, sc Scope, id bson.ObjectID) error {
	o, err := s.repo.Find(ctx, sc, id)
	if err != nil {
		return err
	}
	return &StatusError{Current: o.Status}
}

// explainPayment turns a failed payment update into ErrNotFound,
// *StatusError (the order is closed) or *PaymentStatusError.
func (s *Service) explainPayment(ctx context.Context, sc Scope, id bson.ObjectID) error {
	o, err := s.repo.Find(ctx, sc, id)
	if err != nil {
		return err
	}
	open := false
	for _, st := range OpenStatuses {
		if o.Status == st {
			open = true
		}
	}
	if !open {
		return &StatusError{Current: o.Status}
	}
	return &PaymentStatusError{Status: o.Status, Current: o.Payment.Status, Mode: o.Payment.Mode}
}

// ---- audit and email ----

func (s *Service) record(ctx context.Context, actor *audit.Actor, action string, o Order, summary bson.M) {
	if s.audit == nil {
		return
	}
	if summary == nil {
		summary = bson.M{}
	}
	summary["orderNumber"] = o.OrderNumber
	sid := o.ShopID
	_ = s.audit.Record(ctx, audit.Entry{
		ShopID: &sid, Actor: actor, Action: action, Entity: &audit.Entity{Type: "order", ID: o.ID}, Summary: summary,
	})
}

func emailOf(o Order) notification.OrderEmail {
	return notification.OrderEmail{
		ShopName: o.ShopName, OrderNumber: o.OrderNumber, CustomerName: o.Customer.Name,
		GrandTotalPaise: o.Totals.GrandTotalPaise, ItemCount: len(o.Items), Fulfilment: o.Fulfilment, PaymentMode: o.Payment.Mode,
	}
}

// notifyCustomer emails the customer about an order update. A failure is
// logged (without the address) and never fails the request.
func (s *Service) notifyCustomer(ctx context.Context, ev notification.OrderEvent, o Order, note string) {
	if s.notifier == nil || o.Customer.Email == "" {
		return
	}
	m := emailOf(o)
	m.To, m.Name, m.Note, m.Path = o.Customer.Email, o.Customer.Name, note, customerOrderPath+o.ID.Hex()
	if err := s.notifier.SendOrder(context.WithoutCancel(ctx), ev, m); err != nil {
		s.log.Warn("order: customer email failed", zap.String("event", string(ev)), zap.String("orderId", o.ID.Hex()), zap.Error(err))
	}
}

// notifyOwner emails the shop owner about a new order (the owner's
// account email, else the email entered at onboarding).
func (s *Service) notifyOwner(ctx context.Context, o Order) {
	if s.notifier == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	to, name := "", ""
	if owners, err := s.members.OwnersOf(ctx, []bson.ObjectID{o.ShopID}); err == nil {
		if m, ok := owners[o.ShopID]; ok && m.Joined() {
			if u, err := s.users.GetByID(ctx, m.UserID); err == nil {
				to, name = u.Email, u.Name
			}
		}
	}
	if to == "" {
		if sh, err := s.shops.Get(ctx, o.ShopID); err == nil {
			to, name = sh.Owner.Email, sh.OwnerName
		}
	}
	if to == "" {
		return
	}
	m := emailOf(o)
	m.To, m.Name, m.Note = to, name, o.Note
	m.Path = strings.Replace(shopOrdersPath, "%s", o.ShopID.Hex(), 1) + o.ID.Hex()
	if err := s.notifier.SendOrder(ctx, notification.OrderPlaced, m); err != nil {
		s.log.Warn("order: owner email failed", zap.String("orderId", o.ID.Hex()), zap.Error(err))
	}
}
