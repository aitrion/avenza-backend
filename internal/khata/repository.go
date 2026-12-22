package khata

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const indexReversed = "shop_reversed_unique"

// Repository is the only code that touches khata_entries.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the khata repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "shopCustomerId", Value: 1}, {Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}},
			Options: options.Index().SetName("shop_customer_created"),
		},
		{
			Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "billId", Value: 1}},
			Options: options.Index().SetName("shop_bill").
				SetPartialFilterExpression(bson.D{{Key: "billId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}),
		},
		{
			// An entry can be reversed once.
			Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "reversedEntryId", Value: 1}},
			Options: options.Index().SetName(indexReversed).SetUnique(true).
				SetPartialFilterExpression(bson.D{{Key: "reversedEntryId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "type", Value: 1}, {Key: "entryDate", Value: 1}},
			Options: options.Index().SetName("shop_type_date"),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("shop_created")},
	})
	if err != nil {
		return fmt.Errorf("khata: create indexes: %w", err)
	}
	return nil
}

// Insert appends an entry. ErrAlreadyReversed when a reversal of the same
// entry exists.
func (r *Repository) Insert(ctx context.Context, e Entry) error {
	if _, err := r.coll.InsertOne(ctx, e); err != nil {
		if mongo.IsDuplicateKeyError(err) && e.ReversedEntryID != nil {
			return ErrAlreadyReversed
		}
		return fmt.Errorf("khata: insert: %w", err)
	}
	return nil
}

// FindInShop loads an entry of the shop.
func (r *Repository) FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Entry, error) {
	var e Entry
	err := r.coll.FindOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}}).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Entry{}, ErrEntryNotFound
	}
	if err != nil {
		return Entry{}, fmt.Errorf("khata: find: %w", err)
	}
	return e, nil
}

// ReversalsOf returns the IDs of the reversals of the given entries, keyed
// by the reversed entry.
func (r *Repository) ReversalsOf(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]bson.ObjectID, error) {
	out := map[bson.ObjectID]bson.ObjectID{}
	if len(ids) == 0 {
		return out, nil
	}
	cur, err := r.coll.Find(ctx, bson.D{
		{Key: "shopId", Value: shopID}, {Key: "reversedEntryId", Value: bson.D{{Key: "$in", Value: ids}}},
	}, options.Find().SetProjection(bson.D{{Key: "reversedEntryId", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("khata: find reversals: %w", err)
	}
	var docs []struct {
		ID       bson.ObjectID `bson:"_id"`
		Reversed bson.ObjectID `bson:"reversedEntryId"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("khata: decode reversals: %w", err)
	}
	for _, d := range docs {
		out[d.Reversed] = d.ID
	}
	return out, nil
}

// ListForCustomer returns one page of a customer's entries, newest first,
// and the total.
func (r *Repository) ListForCustomer(ctx context.Context, shopID, customerID bson.ObjectID, skip, limit int64) ([]Entry, int64, error) {
	filter := bson.D{{Key: "shopId", Value: shopID}, {Key: "shopCustomerId", Value: customerID}}
	total, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("khata: count: %w", err)
	}
	cur, err := r.coll.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}).SetSkip(skip).SetLimit(limit))
	if err != nil {
		return nil, 0, fmt.Errorf("khata: list: %w", err)
	}
	out := []Entry{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("khata: decode list: %w", err)
	}
	return out, total, nil
}

// Collected sums payments dated within [from, to] minus reversals (dated
// within the range) of payments.
func (r *Repository) Collected(ctx context.Context, shopID bson.ObjectID, from, to string) (int64, error) {
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{
			{Key: "shopId", Value: shopID},
			{Key: "type", Value: bson.D{{Key: "$in", Value: bson.A{TypePayment, TypeReversal}}}},
			{Key: "entryDate", Value: bson.D{{Key: "$gte", Value: from}, {Key: "$lte", Value: to}}},
		}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: nil},
			{Key: "total", Value: bson.D{{Key: "$sum", Value: collectedAmount}}},
		}}},
	})
	if err != nil {
		return 0, fmt.Errorf("khata: collected: %w", err)
	}
	var rows []struct {
		Total int64 `bson:"total"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return 0, fmt.Errorf("khata: decode collected: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return rows[0].Total, nil
}

// collectedAmount is the signed amount an entry adds to "collected":
// payments count, reversals of payments subtract, everything else is 0.
var collectedAmount = bson.D{{Key: "$switch", Value: bson.D{
	{Key: "branches", Value: bson.A{
		bson.D{{Key: "case", Value: bson.D{{Key: "$eq", Value: bson.A{"$type", TypePayment}}}}, {Key: "then", Value: "$amountPaise"}},
		bson.D{
			{Key: "case", Value: bson.D{{Key: "$eq", Value: bson.A{"$reversedType", TypePayment}}}},
			{Key: "then", Value: bson.D{{Key: "$multiply", Value: bson.A{"$amountPaise", -1}}}},
		},
	}},
	{Key: "default", Value: 0},
}}}

// CollectedByMethod is Collected split by payment method (a reversal
// carries its payment's method).
func (r *Repository) CollectedByMethod(ctx context.Context, shopID bson.ObjectID, from, to string) (map[string]int64, error) {
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{
			{Key: "shopId", Value: shopID},
			{Key: "type", Value: bson.D{{Key: "$in", Value: bson.A{TypePayment, TypeReversal}}}},
			{Key: "entryDate", Value: bson.D{{Key: "$gte", Value: from}, {Key: "$lte", Value: to}}},
		}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$method"},
			{Key: "total", Value: bson.D{{Key: "$sum", Value: collectedAmount}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("khata: collected by method: %w", err)
	}
	var rows []struct {
		Method string `bson:"_id"`
		Total  int64  `bson:"total"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("khata: decode collected by method: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.Method] += row.Total
	}
	return out, nil
}

// LastPayments returns, per customer, when their newest payment entry that
// has not been reversed was recorded. Customers without one are missing.
func (r *Repository) LastPayments(ctx context.Context, shopID bson.ObjectID, customerIDs []bson.ObjectID) (map[bson.ObjectID]time.Time, error) {
	out := make(map[bson.ObjectID]time.Time, len(customerIDs))
	if len(customerIDs) == 0 {
		return out, nil
	}
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{
			{Key: "shopId", Value: shopID},
			{Key: "shopCustomerId", Value: bson.D{{Key: "$in", Value: customerIDs}}},
			{Key: "type", Value: TypePayment},
		}}},
		// Drop reversed payments (shop_reversed_unique serves the lookup).
		{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: CollectionName},
			{Key: "let", Value: bson.D{{Key: "sid", Value: "$shopId"}, {Key: "eid", Value: "$_id"}}},
			{Key: "pipeline", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$shopId", "$$sid"}}},
					bson.D{{Key: "$eq", Value: bson.A{"$reversedEntryId", "$$eid"}}},
				}}}}}}},
				bson.D{{Key: "$limit", Value: 1}},
				bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 1}}}},
			}},
			{Key: "as", Value: "reversal"},
		}}},
		{{Key: "$match", Value: bson.D{{Key: "reversal", Value: bson.D{{Key: "$size", Value: 0}}}}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$shopCustomerId"},
			{Key: "at", Value: bson.D{{Key: "$max", Value: "$createdAt"}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("khata: last payments: %w", err)
	}
	var rows []struct {
		ID bson.ObjectID `bson:"_id"`
		At time.Time     `bson:"at"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("khata: decode last payments: %w", err)
	}
	for _, row := range rows {
		out[row.ID] = row.At
	}
	return out, nil
}

// NetAllocated sums, per bill, the khata payments allocated to it minus the
// reversals of such payments (a reversal copies its payment's allocations).
// Bills without allocations are missing from the map.
func (r *Repository) NetAllocated(ctx context.Context, shopID bson.ObjectID, billIDs []bson.ObjectID) (map[bson.ObjectID]int64, error) {
	out := make(map[bson.ObjectID]int64, len(billIDs))
	if len(billIDs) == 0 {
		return out, nil
	}
	in := bson.D{{Key: "$in", Value: billIDs}}
	sign := bson.D{{Key: "$switch", Value: bson.D{
		{Key: "branches", Value: bson.A{
			bson.D{{Key: "case", Value: bson.D{{Key: "$eq", Value: bson.A{"$type", TypePayment}}}}, {Key: "then", Value: "$allocations.amountPaise"}},
			bson.D{
				{Key: "case", Value: bson.D{{Key: "$eq", Value: bson.A{"$reversedType", TypePayment}}}},
				{Key: "then", Value: bson.D{{Key: "$multiply", Value: bson.A{"$allocations.amountPaise", -1}}}},
			},
		}},
		{Key: "default", Value: 0},
	}}}
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{
			{Key: "shopId", Value: shopID},
			{Key: "type", Value: bson.D{{Key: "$in", Value: bson.A{TypePayment, TypeReversal}}}},
			{Key: "allocations.billId", Value: in},
		}}},
		{{Key: "$unwind", Value: "$allocations"}},
		{{Key: "$match", Value: bson.D{{Key: "allocations.billId", Value: in}}}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$allocations.billId"},
			{Key: "net", Value: bson.D{{Key: "$sum", Value: sign}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("khata: net allocations: %w", err)
	}
	var rows []struct {
		ID  bson.ObjectID `bson:"_id"`
		Net int64         `bson:"net"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("khata: decode net allocations: %w", err)
	}
	for _, row := range rows {
		out[row.ID] = row.Net
	}
	return out, nil
}
