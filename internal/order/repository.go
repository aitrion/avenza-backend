package order

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Index names. Duplicate-key errors are mapped by name, so keep them stable.
const (
	indexIdempotency = "user_idempotency_unique"
	indexNumber      = "shop_order_number_unique"
)

// Repository is the only code that touches the orders collection. Shop
// reads and writes filter by shopId; customer reads and writes filter by
// customer.userId; only the expiry sweeper scans across shops.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the orders repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "orderNumber", Value: 1}}, Options: options.Index().SetName(indexNumber).SetUnique(true)},
		{
			Keys:    bson.D{{Key: "customer.userId", Value: 1}, {Key: "idempotencyKey", Value: 1}},
			Options: options.Index().SetName(indexIdempotency).SetUnique(true),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}, Options: options.Index().SetName("shop_created")},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "status", Value: 1}, {Key: "createdAt", Value: -1}},
			Options: options.Index().SetName("shop_status_created"),
		},
		{
			Keys:    bson.D{{Key: "customer.userId", Value: 1}, {Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}},
			Options: options.Index().SetName("user_created"),
		},
		{
			// The expiry sweeper: placed orders by reservation expiry.
			Keys: bson.D{{Key: "reservationExpiresAt", Value: 1}},
			Options: options.Index().SetName("placed_expiry").
				SetPartialFilterExpression(bson.D{{Key: "status", Value: StatusPlaced}}),
		},
	})
	if err != nil {
		return fmt.Errorf("order: create indexes: %w", err)
	}
	return nil
}

func isDup(err error, index string) bool {
	return mongo.IsDuplicateKeyError(err) && strings.Contains(err.Error(), index)
}

// Insert stores a new order. errDuplicateKey if the user's idempotency key exists.
func (r *Repository) Insert(ctx context.Context, o Order) error {
	if _, err := r.coll.InsertOne(ctx, o); err != nil {
		if isDup(err, indexIdempotency) {
			return errDuplicateKey
		}
		return fmt.Errorf("order: insert: %w", err)
	}
	return nil
}

func (r *Repository) findOne(ctx context.Context, filter bson.D) (Order, error) {
	var o Order
	err := r.coll.FindOne(ctx, filter).Decode(&o)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Order{}, ErrNotFound
	}
	if err != nil {
		return Order{}, fmt.Errorf("order: find: %w", err)
	}
	return o, nil
}

// Scope selects whose order it is: a shop's (shop routes) or a customer's
// (customer routes). Exactly one field is set.
type Scope struct {
	ShopID *bson.ObjectID
	UserID *bson.ObjectID
}

// ShopScope is a shop's orders.
func ShopScope(id bson.ObjectID) Scope { return Scope{ShopID: &id} }

// UserScope is a customer's orders.
func UserScope(id bson.ObjectID) Scope { return Scope{UserID: &id} }

func (s Scope) filter(id bson.ObjectID) bson.D {
	f := bson.D{{Key: "_id", Value: id}}
	switch {
	case s.ShopID != nil:
		f = append(f, bson.E{Key: "shopId", Value: *s.ShopID})
	case s.UserID != nil:
		f = append(f, bson.E{Key: "customer.userId", Value: *s.UserID})
	default:
		// A scope is always required; match nothing rather than everything.
		f = append(f, bson.E{Key: "shopId", Value: bson.NilObjectID})
	}
	return f
}

// Find loads an order within a scope.
func (r *Repository) Find(ctx context.Context, sc Scope, id bson.ObjectID) (Order, error) {
	return r.findOne(ctx, sc.filter(id))
}

// FindByKey loads the user's order created with an idempotency key.
func (r *Repository) FindByKey(ctx context.Context, userID bson.ObjectID, key string) (Order, error) {
	return r.findOne(ctx, bson.D{{Key: "customer.userId", Value: userID}, {Key: "idempotencyKey", Value: key}})
}

// Update is a conditional change of one order.
type Update struct {
	// Where adds conditions (current status, stock state, payment state).
	Where bson.D
	Set   bson.D
	Unset []string
	Push  *HistoryEntry
}

// Apply runs a conditional update in a scope and returns the order after
// it. errNoMatch when the order is missing or a condition failed.
func (r *Repository) Apply(ctx context.Context, sc Scope, id bson.ObjectID, u Update, now time.Time) (Order, error) {
	filter := append(sc.filter(id), u.Where...)
	set := append(bson.D{{Key: "updatedAt", Value: now}}, u.Set...)
	update := bson.D{{Key: "$set", Value: set}}
	if len(u.Unset) > 0 {
		unset := bson.D{}
		for _, f := range u.Unset {
			unset = append(unset, bson.E{Key: f, Value: ""})
		}
		update = append(update, bson.E{Key: "$unset", Value: unset})
	}
	if u.Push != nil {
		update = append(update, bson.E{Key: "$push", Value: bson.D{{Key: "statusHistory", Value: *u.Push}}})
	}
	var o Order
	err := r.coll.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&o)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Order{}, errNoMatch
	}
	if err != nil {
		return Order{}, fmt.Errorf("order: update: %w", err)
	}
	return o, nil
}

// ListFilter selects orders of one shop or one customer.
type ListFilter struct {
	Scope    Scope
	Statuses []Status
	Text     string
	Skip     int64
	Limit    int64
}

func (f ListFilter) filter() bson.D {
	var q bson.D
	switch {
	case f.Scope.ShopID != nil:
		q = bson.D{{Key: "shopId", Value: *f.Scope.ShopID}}
	case f.Scope.UserID != nil:
		q = bson.D{{Key: "customer.userId", Value: *f.Scope.UserID}}
	default:
		q = bson.D{{Key: "shopId", Value: bson.NilObjectID}}
	}
	switch len(f.Statuses) {
	case 0:
	case 1:
		q = append(q, bson.E{Key: "status", Value: f.Statuses[0]})
	default:
		q = append(q, bson.E{Key: "status", Value: bson.D{{Key: "$in", Value: f.Statuses}}})
	}
	if f.Text != "" {
		p := bson.Regex{Pattern: regexp.QuoteMeta(f.Text), Options: "i"}
		q = append(q, bson.E{Key: "$or", Value: bson.A{
			bson.D{{Key: "orderNumber", Value: p}}, bson.D{{Key: "customer.name", Value: p}},
			bson.D{{Key: "customer.phone", Value: p}}, bson.D{{Key: "customer.email", Value: p}},
		}})
	}
	return q
}

// List returns one page of orders, newest first, and the total.
func (r *Repository) List(ctx context.Context, f ListFilter) ([]Order, int64, error) {
	filter := f.filter()
	total, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("order: count: %w", err)
	}
	cur, err := r.coll.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}).SetSkip(f.Skip).SetLimit(f.Limit))
	if err != nil {
		return nil, 0, fmt.Errorf("order: list: %w", err)
	}
	out := []Order{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("order: decode list: %w", err)
	}
	return out, total, nil
}

// StatusCounts counts a shop's orders by status.
func (r *Repository) StatusCounts(ctx context.Context, shopID bson.ObjectID) (map[Status]int64, error) {
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: "shopId", Value: shopID}}}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$status"}, {Key: "n", Value: bson.D{{Key: "$sum", Value: int64(1)}}}}}},
	})
	if err != nil {
		return nil, fmt.Errorf("order: status counts: %w", err)
	}
	var rows []struct {
		ID Status `bson:"_id"`
		N  int64  `bson:"n"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("order: decode status counts: %w", err)
	}
	out := make(map[Status]int64, len(AllStatuses))
	for _, row := range rows {
		out[row.ID] = row.N
	}
	return out, nil
}

// DueForExpiry returns up to limit placed orders whose reservation ended
// at or before now, oldest first (across shops: the sweeper's scan).
func (r *Repository) DueForExpiry(ctx context.Context, now time.Time, limit int64) ([]Order, error) {
	cur, err := r.coll.Find(ctx,
		bson.D{{Key: "status", Value: StatusPlaced}, {Key: "reservationExpiresAt", Value: bson.D{{Key: "$lte", Value: now}}}},
		options.Find().SetSort(bson.D{{Key: "reservationExpiresAt", Value: 1}}).SetLimit(limit).
			SetProjection(bson.D{{Key: "_id", Value: 1}, {Key: "shopId", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("order: due for expiry: %w", err)
	}
	out := []Order{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("order: decode due for expiry: %w", err)
	}
	return out, nil
}
