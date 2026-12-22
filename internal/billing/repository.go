package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Index names. Duplicate-key errors are mapped by name, so keep them stable.
const (
	indexIdempotency = "shop_idempotency_unique"
	indexInvoice     = "shop_invoice_unique"
)

// Repository is the only code that touches the bills collection. Every
// query filters by shopId.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the bills repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "invoiceNumber", Value: 1}}, Options: options.Index().SetName(indexInvoice).SetUnique(true)},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "idempotencyKey", Value: 1}}, Options: options.Index().SetName(indexIdempotency).SetUnique(true)},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}, Options: options.Index().SetName("shop_created")},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "createdBy.userId", Value: 1}, {Key: "createdAt", Value: -1}},
			Options: options.Index().SetName("shop_creator_created"),
		},
		{
			Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "customer.shopCustomerId", Value: 1}, {Key: "billDate", Value: 1}, {Key: "createdAt", Value: 1}},
			Options: options.Index().SetName("shop_customer_date").
				SetPartialFilterExpression(bson.D{{Key: "customer.shopCustomerId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "billDate", Value: -1}}, Options: options.Index().SetName("shop_bill_date")},
		// Dashboards and reports: completed bills by date, and one member's bills by date.
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "status", Value: 1}, {Key: "billDate", Value: 1}},
			Options: options.Index().SetName("shop_status_bill_date"),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "createdBy.userId", Value: 1}, {Key: "billDate", Value: 1}},
			Options: options.Index().SetName("shop_creator_bill_date"),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "totals.grandTotalPaise", Value: -1}}, Options: options.Index().SetName("shop_grand_total")},
		{
			Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "orderId", Value: 1}},
			Options: options.Index().SetName("shop_order").
				SetPartialFilterExpression(bson.D{{Key: "orderId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}),
		},
	})
	if err != nil {
		return fmt.Errorf("billing: create indexes: %w", err)
	}
	return nil
}

func inShop(shopID, id bson.ObjectID) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}}
}

func isDup(err error, index string) bool {
	if !mongo.IsDuplicateKeyError(err) {
		return false
	}
	return strings.Contains(err.Error(), index)
}

// Insert stores a new bill. errDuplicateKey if the idempotency key exists.
func (r *Repository) Insert(ctx context.Context, b Bill) error {
	if _, err := r.coll.InsertOne(ctx, b); err != nil {
		if isDup(err, indexIdempotency) {
			return errDuplicateKey
		}
		return fmt.Errorf("billing: insert: %w", err)
	}
	return nil
}

func (r *Repository) findOne(ctx context.Context, filter bson.D) (Bill, error) {
	var b Bill
	err := r.coll.FindOne(ctx, filter).Decode(&b)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Bill{}, ErrNotFound
	}
	if err != nil {
		return Bill{}, fmt.Errorf("billing: find: %w", err)
	}
	return b, nil
}

// FindInShop loads a bill of the shop.
func (r *Repository) FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Bill, error) {
	return r.findOne(ctx, inShop(shopID, id))
}

// FindByKey loads the shop's bill created with an idempotency key.
func (r *Repository) FindByKey(ctx context.Context, shopID bson.ObjectID, key string) (Bill, error) {
	return r.findOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "idempotencyKey", Value: key}})
}

// Cancel moves a completed bill to cancelled and returns it.
// ErrInvalidTransition if it is not completed; ErrNotFound if missing.
func (r *Repository) Cancel(ctx context.Context, shopID, id bson.ObjectID, by Actor, reason string, now time.Time) (Bill, error) {
	filter := append(inShop(shopID, id), bson.E{Key: "status", Value: StatusCompleted})
	var b Bill
	err := r.coll.FindOneAndUpdate(ctx, filter, bson.D{{Key: "$set", Value: bson.D{
		{Key: "status", Value: StatusCancelled}, {Key: "cancelledBy", Value: by}, {Key: "cancelReason", Value: reason},
		{Key: "cancelledAt", Value: now}, {Key: "updatedAt", Value: now},
	}}}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&b)
	if errors.Is(err, mongo.ErrNoDocuments) {
		if _, ferr := r.FindInShop(ctx, shopID, id); ferr != nil {
			return Bill{}, ferr
		}
		return Bill{}, ErrInvalidTransition
	}
	if err != nil {
		return Bill{}, fmt.Errorf("billing: cancel: %w", err)
	}
	return b, nil
}

// OpenDues lists a customer's completed bills with something due, oldest
// first (by bill date, then creation).
func (r *Repository) OpenDues(ctx context.Context, shopID, customerID bson.ObjectID) ([]Bill, error) {
	cur, err := r.coll.Find(ctx, bson.D{
		{Key: "shopId", Value: shopID}, {Key: "customer.shopCustomerId", Value: customerID},
		{Key: "status", Value: StatusCompleted}, {Key: "payment.duePaise", Value: bson.D{{Key: "$gt", Value: int64(0)}}},
	}, options.Find().
		SetSort(bson.D{{Key: "billDate", Value: 1}, {Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}).
		SetProjection(bson.D{{Key: "invoiceNumber", Value: 1}, {Key: "payment", Value: 1}, {Key: "status", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("billing: open dues: %w", err)
	}
	var out []Bill
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("billing: decode open dues: %w", err)
	}
	return out, nil
}

// ApplyPayment adds amount to a completed bill's paidPaise and subtracts
// it from duePaise (amount < 0 re-opens), recomputing the payment status,
// only when the result stays within 0..grandTotal. It reports whether the
// bill matched.
func (r *Repository) ApplyPayment(ctx context.Context, shopID, id bson.ObjectID, amount int64, now time.Time) (bool, error) {
	filter := append(inShop(shopID, id), bson.E{Key: "status", Value: StatusCompleted})
	if amount > 0 {
		filter = append(filter, bson.E{Key: "payment.duePaise", Value: bson.D{{Key: "$gte", Value: amount}}})
	} else {
		filter = append(filter, bson.E{Key: "payment.paidPaise", Value: bson.D{{Key: "$gte", Value: -amount}}})
	}
	paid := bson.D{{Key: "$add", Value: bson.A{"$payment.paidPaise", amount}}}
	due := bson.D{{Key: "$subtract", Value: bson.A{"$payment.duePaise", amount}}}
	pipeline := bson.A{
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "payment.paidPaise", Value: paid}, {Key: "payment.duePaise", Value: due}, {Key: "updatedAt", Value: now},
		}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "payment.status", Value: bson.D{{Key: "$switch", Value: bson.D{
			{Key: "branches", Value: bson.A{
				bson.D{{Key: "case", Value: bson.D{{Key: "$lte", Value: bson.A{"$payment.duePaise", 0}}}}, {Key: "then", Value: PaymentPaid}},
				bson.D{{Key: "case", Value: bson.D{{Key: "$lte", Value: bson.A{"$payment.paidPaise", 0}}}}, {Key: "then", Value: PaymentPending}},
			}},
			{Key: "default", Value: PaymentPartial},
		}}}}}}},
	}
	res, err := r.coll.UpdateOne(ctx, filter, pipeline)
	if err != nil {
		return false, fmt.Errorf("billing: apply payment: %w", err)
	}
	return res.MatchedCount == 1, nil
}

// Sort orders for bill lists.
const (
	SortNewest     = "-createdAt"
	SortGrandTotal = "-grandTotal"
)

// ListFilter selects bills of one shop.
type ListFilter struct {
	ShopID        bson.ObjectID
	Search        bson.A
	From, To      string // billDate range, inclusive
	Status        string
	PaymentStatus []string // any of
	PaymentMethod string
	CreatedBy     *bson.ObjectID
	CustomerID    *bson.ObjectID
	Sort          string
	Skip, Limit   int64
}

func (f ListFilter) filter() bson.D {
	q := bson.D{{Key: "shopId", Value: f.ShopID}}
	if len(f.Search) > 0 {
		q = append(q, bson.E{Key: "$or", Value: f.Search})
	}
	date := bson.D{}
	if f.From != "" {
		date = append(date, bson.E{Key: "$gte", Value: f.From})
	}
	if f.To != "" {
		date = append(date, bson.E{Key: "$lte", Value: f.To})
	}
	if len(date) > 0 {
		q = append(q, bson.E{Key: "billDate", Value: date})
	}
	if f.Status != "" {
		q = append(q, bson.E{Key: "status", Value: f.Status})
	}
	switch len(f.PaymentStatus) {
	case 0:
	case 1:
		q = append(q, bson.E{Key: "payment.status", Value: f.PaymentStatus[0]})
	default:
		q = append(q, bson.E{Key: "payment.status", Value: bson.D{{Key: "$in", Value: f.PaymentStatus}}})
	}
	if f.PaymentMethod != "" {
		q = append(q, bson.E{Key: "payment.method", Value: f.PaymentMethod})
	}
	if f.CreatedBy != nil {
		q = append(q, bson.E{Key: "createdBy.userId", Value: *f.CreatedBy})
	}
	if f.CustomerID != nil {
		q = append(q, bson.E{Key: "customer.shopCustomerId", Value: *f.CustomerID})
	}
	return q
}

// summaryProjection loads what a BillSummary needs.
var summaryProjection = bson.D{
	{Key: "shopId", Value: 1}, {Key: "invoiceNumber", Value: 1}, {Key: "billDate", Value: 1}, {Key: "status", Value: 1}, {Key: "customer", Value: 1},
	{Key: "items.productId", Value: 1}, {Key: "totals.grandTotalPaise", Value: 1}, {Key: "payment", Value: 1},
	{Key: "createdBy", Value: 1}, {Key: "createdAt", Value: 1},
}

// List returns one page of bills (summary fields only) and the total.
func (r *Repository) List(ctx context.Context, f ListFilter) ([]Bill, int64, error) {
	filter := f.filter()
	total, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("billing: count: %w", err)
	}
	sort := bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}
	if f.Sort == SortGrandTotal {
		sort = bson.D{{Key: "totals.grandTotalPaise", Value: -1}, {Key: "_id", Value: -1}}
	}
	cur, err := r.coll.Find(ctx, filter, options.Find().SetSort(sort).SetSkip(f.Skip).SetLimit(f.Limit).SetProjection(summaryProjection))
	if err != nil {
		return nil, 0, fmt.Errorf("billing: list: %w", err)
	}
	out := []Bill{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("billing: decode list: %w", err)
	}
	return out, total, nil
}

// ListSummary aggregates the completed bills matching f (cancelled bills
// are excluded, like every sales figure).
type ListSummary struct {
	Count           int64 `bson:"count" json:"count"`
	GrandTotalPaise int64 `bson:"grandTotalPaise" json:"grandTotalPaise"`
	PaidPaise       int64 `bson:"paidPaise" json:"paidPaise"`
	DuePaise        int64 `bson:"duePaise" json:"duePaise"`
}

// Summarize aggregates the completed bills matching f.
func (r *Repository) Summarize(ctx context.Context, f ListFilter) (ListSummary, error) {
	if f.Status == string(StatusCancelled) {
		return ListSummary{}, nil
	}
	match := f.filter()
	if f.Status == "" {
		match = append(match, bson.E{Key: "status", Value: StatusCompleted})
	}
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: match}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: nil},
			{Key: "count", Value: bson.D{{Key: "$sum", Value: int64(1)}}},
			{Key: "grandTotalPaise", Value: bson.D{{Key: "$sum", Value: "$totals.grandTotalPaise"}}},
			{Key: "paidPaise", Value: bson.D{{Key: "$sum", Value: "$payment.paidPaise"}}},
			{Key: "duePaise", Value: bson.D{{Key: "$sum", Value: "$payment.duePaise"}}},
		}}},
	})
	if err != nil {
		return ListSummary{}, fmt.Errorf("billing: summarize: %w", err)
	}
	var rows []ListSummary
	if err := cur.All(ctx, &rows); err != nil {
		return ListSummary{}, fmt.Errorf("billing: decode summary: %w", err)
	}
	if len(rows) == 0 {
		return ListSummary{}, nil
	}
	return rows[0], nil
}

// customersFilter matches bills of the given shop customer records, each
// within its own shop.
func customersFilter(refs []CustomerRef) bson.D {
	or := make(bson.A, 0, len(refs))
	for _, r := range refs {
		or = append(or, bson.D{{Key: "shopId", Value: r.ShopID}, {Key: "customer.shopCustomerId", Value: r.CustomerID}})
	}
	return bson.D{{Key: "$or", Value: or}}
}

// ListForCustomers returns one page of the bills (summary fields) of the
// given shop customer records, newest first, optionally only in one shop.
func (r *Repository) ListForCustomers(ctx context.Context, refs []CustomerRef, shopID *bson.ObjectID, skip, limit int64) ([]Bill, int64, error) {
	if shopID != nil {
		kept := refs[:0:0]
		for _, ref := range refs {
			if ref.ShopID == *shopID {
				kept = append(kept, ref)
			}
		}
		refs = kept
	}
	if len(refs) == 0 {
		return []Bill{}, 0, nil
	}
	filter := customersFilter(refs)
	total, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("billing: count account bills: %w", err)
	}
	cur, err := r.coll.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}).
		SetSkip(skip).SetLimit(limit).SetProjection(summaryProjection))
	if err != nil {
		return nil, 0, fmt.Errorf("billing: list account bills: %w", err)
	}
	out := []Bill{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("billing: decode account bills: %w", err)
	}
	return out, total, nil
}

// FindForCustomers loads a bill only if it belongs to one of the given
// shop customer records (in that record's shop). ErrNotFound otherwise.
func (r *Repository) FindForCustomers(ctx context.Context, refs []CustomerRef, id bson.ObjectID) (Bill, error) {
	if len(refs) == 0 {
		return Bill{}, ErrNotFound
	}
	return r.findOne(ctx, append(bson.D{{Key: "_id", Value: id}}, customersFilter(refs)...))
}
