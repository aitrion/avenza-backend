package customer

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
const indexShopPhone = "shop_phone_unique"

// Repository is the only code that touches the shop_customers collection.
// Every query of one shop's data filters by shopId.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the shop customers repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

var nameCollation = &options.Collation{Locale: "en", Strength: 2}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	stringPhone := bson.D{{Key: "phone", Value: bson.D{{Key: "$type", Value: "string"}}}}
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "phone", Value: 1}},
			Options: options.Index().SetName(indexShopPhone).SetUnique(true).SetPartialFilterExpression(stringPhone),
		},
		{
			// D12 linking across shops.
			Keys:    bson.D{{Key: "phone", Value: 1}},
			Options: options.Index().SetName("phone").SetPartialFilterExpression(stringPhone),
		},
		{
			Keys: bson.D{{Key: "userId", Value: 1}, {Key: "shopId", Value: 1}},
			Options: options.Index().SetName("user_shop").
				SetPartialFilterExpression(bson.D{{Key: "userId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "name", Value: 1}},
			Options: options.Index().SetName("shop_name_ci").SetCollation(nameCollation),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "stats.lastPurchaseAt", Value: -1}}, Options: options.Index().SetName("shop_last_purchase")},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "khata.balancePaise", Value: -1}}, Options: options.Index().SetName("shop_balance")},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "khata.lastEntryAt", Value: -1}}, Options: options.Index().SetName("shop_last_entry")},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("shop_created")},
	})
	if err != nil {
		return fmt.Errorf("customer: create indexes: %w", err)
	}
	return nil
}

func inShop(shopID, id bson.ObjectID) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}}
}

func mapWriteErr(op string, err error) error {
	var we mongo.WriteException
	if errors.As(err, &we) {
		for _, e := range we.WriteErrors {
			if e.Code == 11000 && strings.Contains(e.Message, indexShopPhone) {
				return ErrPhoneTaken
			}
		}
	}
	var ce mongo.CommandError
	if errors.As(err, &ce) && ce.Code == 11000 && strings.Contains(ce.Message, indexShopPhone) {
		return ErrPhoneTaken
	}
	return fmt.Errorf("customer: %s: %w", op, err)
}

// Insert stores a new customer. ErrPhoneTaken if the phone is used in the shop.
func (r *Repository) Insert(ctx context.Context, c Customer) error {
	if _, err := r.coll.InsertOne(ctx, c); err != nil {
		return mapWriteErr("insert", err)
	}
	return nil
}

func (r *Repository) findOne(ctx context.Context, filter bson.D) (Customer, error) {
	var c Customer
	err := r.coll.FindOne(ctx, filter).Decode(&c)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Customer{}, ErrNotFound
	}
	if err != nil {
		return Customer{}, fmt.Errorf("customer: find: %w", err)
	}
	return c, nil
}

// FindInShop loads a customer of the shop.
func (r *Repository) FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Customer, error) {
	return r.findOne(ctx, inShop(shopID, id))
}

// FindByPhone loads the shop's customer with this E.164 phone.
func (r *Repository) FindByPhone(ctx context.Context, shopID bson.ObjectID, phone string) (Customer, error) {
	return r.findOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "phone", Value: phone}})
}

// Update applies $set and $unset to a customer of the shop and returns it.
func (r *Repository) Update(ctx context.Context, shopID, id bson.ObjectID, set, unset bson.D) (Customer, error) {
	update := bson.D{{Key: "$set", Value: set}}
	if len(unset) > 0 {
		update = append(update, bson.E{Key: "$unset", Value: unset})
	}
	var c Customer
	err := r.coll.FindOneAndUpdate(ctx, inShop(shopID, id), update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&c)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Customer{}, ErrNotFound
	}
	if err != nil {
		return Customer{}, mapWriteErr("update", err)
	}
	return c, nil
}

// AddBill adds to a customer's purchase stats (count and amount may be
// negative when a bill is cancelled). lastPurchaseAt only moves forward.
func (r *Repository) AddBill(ctx context.Context, shopID, id bson.ObjectID, count, amount int64, at *time.Time, now time.Time) error {
	set := bson.D{{Key: "updatedAt", Value: now}}
	update := bson.D{
		{Key: "$inc", Value: bson.D{{Key: "stats.billCount", Value: count}, {Key: "stats.totalBilledPaise", Value: amount}}},
		{Key: "$set", Value: set},
	}
	if at != nil {
		update = append(update, bson.E{Key: "$max", Value: bson.D{{Key: "stats.lastPurchaseAt", Value: *at}}})
	}
	res, err := r.coll.UpdateOne(ctx, inShop(shopID, id), update)
	if err != nil {
		return fmt.Errorf("customer: add bill: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

// ApplyKhata applies a khata change and returns the customer after it.
// With RequireBalance set, nothing changes unless the balance is at least
// that much (ErrInsufficientBalance).
func (r *Repository) ApplyKhata(ctx context.Context, shopID, id bson.ObjectID, ch KhataChange) (Customer, error) {
	filter := inShop(shopID, id)
	if ch.RequireBalance != nil {
		filter = append(filter, bson.E{Key: "khata.balancePaise", Value: bson.D{{Key: "$gte", Value: *ch.RequireBalance}}})
	}
	update := bson.D{
		{Key: "$inc", Value: bson.D{
			{Key: "khata.balancePaise", Value: ch.BalanceDelta},
			{Key: "khata.totalDebitPaise", Value: ch.DebitDelta},
			{Key: "khata.totalPaidPaise", Value: ch.PaidDelta},
		}},
		{Key: "$set", Value: bson.D{{Key: "updatedAt", Value: ch.At}}},
		{Key: "$max", Value: bson.D{{Key: "khata.lastEntryAt", Value: ch.At}}},
	}
	var c Customer
	err := r.coll.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&c)
	if errors.Is(err, mongo.ErrNoDocuments) {
		if ch.RequireBalance != nil {
			if _, ferr := r.FindInShop(ctx, shopID, id); ferr == nil {
				return Customer{}, ErrInsufficientBalance
			}
		}
		return Customer{}, ErrNotFound
	}
	if err != nil {
		return Customer{}, fmt.Errorf("customer: apply khata: %w", err)
	}
	return c, nil
}

// Sort orders for lists.
const (
	SortName         = "name"
	SortLastPurchase = "-lastPurchaseAt"
	SortKhataBalance = "-khataBalance"
	SortBalance      = "-balance"
	SortLastEntry    = "-lastEntryAt"
)

// ListFilter selects one page of a shop's customers.
type ListFilter struct {
	ShopID bson.ObjectID
	// Search is the $or clauses of a name/phone search (nil = all).
	Search bson.A
	// HasBalance keeps customers who owe the shop (balance > 0).
	HasBalance bool
	// WithKhata keeps customers that have at least one khata entry.
	WithKhata   bool
	Sort        string
	Skip, Limit int64
}

func (f ListFilter) filter() bson.D {
	q := bson.D{{Key: "shopId", Value: f.ShopID}}
	if len(f.Search) > 0 {
		q = append(q, bson.E{Key: "$or", Value: f.Search})
	}
	if f.HasBalance {
		q = append(q, bson.E{Key: "khata.balancePaise", Value: bson.D{{Key: "$gt", Value: int64(0)}}})
	}
	if f.WithKhata {
		q = append(q, bson.E{Key: "khata.lastEntryAt", Value: bson.D{{Key: "$type", Value: "date"}}})
	}
	return q
}

// List returns one page of customers and the total matching.
func (r *Repository) List(ctx context.Context, f ListFilter) ([]Customer, int64, error) {
	filter := f.filter()
	total, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("customer: count: %w", err)
	}
	opts := options.Find().SetSkip(f.Skip).SetLimit(f.Limit)
	switch f.Sort {
	case SortLastPurchase:
		opts.SetSort(bson.D{{Key: "stats.lastPurchaseAt", Value: -1}, {Key: "_id", Value: -1}})
	case SortKhataBalance, SortBalance:
		opts.SetSort(bson.D{{Key: "khata.balancePaise", Value: -1}, {Key: "_id", Value: -1}})
	case SortLastEntry:
		opts.SetSort(bson.D{{Key: "khata.lastEntryAt", Value: -1}, {Key: "_id", Value: -1}})
	default:
		opts.SetSort(bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}).SetCollation(nameCollation)
	}
	cur, err := r.coll.Find(ctx, filter, opts)
	if err != nil {
		return nil, 0, fmt.Errorf("customer: list: %w", err)
	}
	out := []Customer{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("customer: decode list: %w", err)
	}
	return out, total, nil
}

// PendingTotals returns the sum of positive balances and how many
// customers have one.
func (r *Repository) PendingTotals(ctx context.Context, shopID bson.ObjectID) (int64, int64, error) {
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: "shopId", Value: shopID}, {Key: "khata.balancePaise", Value: bson.D{{Key: "$gt", Value: int64(0)}}}}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: nil},
			{Key: "total", Value: bson.D{{Key: "$sum", Value: "$khata.balancePaise"}}},
			{Key: "count", Value: bson.D{{Key: "$sum", Value: int64(1)}}},
		}}},
	})
	if err != nil {
		return 0, 0, fmt.Errorf("customer: pending totals: %w", err)
	}
	var rows []struct {
		Total int64 `bson:"total"`
		Count int64 `bson:"count"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return 0, 0, fmt.Errorf("customer: decode pending totals: %w", err)
	}
	if len(rows) == 0 {
		return 0, 0, nil
	}
	return rows[0].Total, rows[0].Count, nil
}

// SyncUserPhone links every shop customer with this phone (in any shop)
// to userID and unlinks the user's customers whose phone differs. An empty
// phone unlinks all of the user's customers.
func (r *Repository) SyncUserPhone(ctx context.Context, userID bson.ObjectID, phone string, now time.Time) error {
	unlink := bson.D{{Key: "userId", Value: userID}}
	if phone != "" {
		unlink = append(unlink, bson.E{Key: "phone", Value: bson.D{{Key: "$ne", Value: phone}}})
	}
	if _, err := r.coll.UpdateMany(ctx, unlink, bson.D{
		{Key: "$unset", Value: bson.D{{Key: "userId", Value: ""}}},
		{Key: "$set", Value: bson.D{{Key: "updatedAt", Value: now}}},
	}); err != nil {
		return fmt.Errorf("customer: unlink user: %w", err)
	}
	if phone == "" {
		return nil
	}
	if _, err := r.coll.UpdateMany(ctx,
		bson.D{{Key: "phone", Value: phone}, {Key: "userId", Value: bson.D{{Key: "$ne", Value: userID}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "userId", Value: userID}, {Key: "updatedAt", Value: now}}}},
	); err != nil {
		return fmt.Errorf("customer: link user: %w", err)
	}
	return nil
}

// Counts returns how many customers the shop has, and how many were
// created at or after since.
func (r *Repository) Counts(ctx context.Context, shopID bson.ObjectID, since time.Time) (total, created int64, err error) {
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: "shopId", Value: shopID}}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: nil},
			{Key: "total", Value: bson.D{{Key: "$sum", Value: int64(1)}}},
			{Key: "created", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$gte", Value: bson.A{"$createdAt", since}}}, int64(1), int64(0),
			}}}}}},
		}}},
	})
	if err != nil {
		return 0, 0, fmt.Errorf("customer: counts: %w", err)
	}
	var rows []struct {
		Total   int64 `bson:"total"`
		Created int64 `bson:"created"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return 0, 0, fmt.Errorf("customer: decode counts: %w", err)
	}
	if len(rows) == 0 {
		return 0, 0, nil
	}
	return rows[0].Total, rows[0].Created, nil
}

// WithBalance returns every customer of the shop with a positive khata
// balance, largest first.
func (r *Repository) WithBalance(ctx context.Context, shopID bson.ObjectID) ([]Customer, error) {
	cur, err := r.coll.Find(ctx, ListFilter{ShopID: shopID, HasBalance: true}.filter(),
		options.Find().SetSort(bson.D{{Key: "khata.balancePaise", Value: -1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("customer: with balance: %w", err)
	}
	out := []Customer{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("customer: decode with balance: %w", err)
	}
	return out, nil
}
