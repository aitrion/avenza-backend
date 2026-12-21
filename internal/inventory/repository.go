package inventory

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// errNoMatch means a conditional stock update matched nothing: the record
// is missing or its stock did not satisfy the condition.
var errNoMatch = errors.New("inventory: no matching stock record")

// Repository is the only code that writes the inventory and
// stock_movements collections.
type Repository struct {
	stock     *mongo.Collection
	movements *mongo.Collection
}

// NewRepository creates the inventory repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{stock: db.Collection(CollectionStock), movements: db.Collection(CollectionMovements)}
}

// EnsureIndexes creates both collections' indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	if _, err := r.stock.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "productId", Value: 1}},
			Options: options.Index().SetName("shop_product_unique").SetUnique(true),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "available", Value: 1}}, Options: options.Index().SetName("shop_available")},
	}); err != nil {
		return fmt.Errorf("inventory: create stock indexes: %w", err)
	}
	if _, err := r.movements.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}},
			Options: options.Index().SetName("shop_created"),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "productId", Value: 1}, {Key: "createdAt", Value: -1}},
			Options: options.Index().SetName("shop_product_created"),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "type", Value: 1}, {Key: "createdAt", Value: -1}},
			Options: options.Index().SetName("shop_type_created"),
		},
		{
			Keys:    bson.D{{Key: "shopId", Value: 1}, {Key: "source.type", Value: 1}, {Key: "source.id", Value: 1}},
			Options: options.Index().SetName("shop_source"),
		},
	}); err != nil {
		return fmt.Errorf("inventory: create movement indexes: %w", err)
	}
	return nil
}

func stockKey(shopID, productID bson.ObjectID) bson.D {
	return bson.D{{Key: "shopId", Value: shopID}, {Key: "productId", Value: productID}}
}

// InsertStock creates a product's stock record.
func (r *Repository) InsertStock(ctx context.Context, s Stock) error {
	if _, err := r.stock.InsertOne(ctx, s); err != nil {
		return fmt.Errorf("inventory: insert stock: %w", err)
	}
	return nil
}

// DeleteStock removes a stock record. Only used to undo a product creation
// that failed before anything else referenced it.
func (r *Repository) DeleteStock(ctx context.Context, shopID, productID bson.ObjectID) error {
	if _, err := r.stock.DeleteOne(ctx, stockKey(shopID, productID)); err != nil {
		return fmt.Errorf("inventory: delete stock: %w", err)
	}
	return nil
}

// FindStock loads a product's stock record. errNoMatch if there is none.
func (r *Repository) FindStock(ctx context.Context, shopID, productID bson.ObjectID) (Stock, error) {
	var s Stock
	err := r.stock.FindOne(ctx, stockKey(shopID, productID)).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Stock{}, errNoMatch
	}
	if err != nil {
		return Stock{}, fmt.Errorf("inventory: find stock: %w", err)
	}
	return s, nil
}

// FindLevels loads the stock of several products of one shop. Products
// without a record are missing from the map.
func (r *Repository) FindLevels(ctx context.Context, shopID bson.ObjectID, productIDs []bson.ObjectID) (map[bson.ObjectID]Level, error) {
	out := make(map[bson.ObjectID]Level, len(productIDs))
	if len(productIDs) == 0 {
		return out, nil
	}
	cur, err := r.stock.Find(ctx, bson.D{
		{Key: "shopId", Value: shopID},
		{Key: "productId", Value: bson.D{{Key: "$in", Value: productIDs}}},
	})
	if err != nil {
		return nil, fmt.Errorf("inventory: find levels: %w", err)
	}
	var docs []Stock
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("inventory: decode levels: %w", err)
	}
	for _, d := range docs {
		out[d.ProductID] = Level{Available: d.Available, Reserved: d.Reserved, LowStockThreshold: d.LowStockThreshold}
	}
	return out, nil
}

// Change adds the deltas to a product's stock in one atomic update that
// only matches when the result stays at or above zero (available >= -da,
// reserved >= -dr). It returns the record after the change, or errNoMatch.
// When both deltas are non-negative a missing record is created.
func (r *Repository) Change(ctx context.Context, shopID, productID bson.ObjectID, da, dr int64, now time.Time) (Stock, error) {
	filter := stockKey(shopID, productID)
	if da < 0 {
		filter = append(filter, bson.E{Key: "available", Value: bson.D{{Key: "$gte", Value: -da}}})
	}
	if dr < 0 {
		filter = append(filter, bson.E{Key: "reserved", Value: bson.D{{Key: "$gte", Value: -dr}}})
	}
	upsert := da >= 0 && dr >= 0
	update := bson.D{
		{Key: "$inc", Value: bson.D{{Key: "available", Value: da}, {Key: "reserved", Value: dr}}},
		{Key: "$set", Value: bson.D{{Key: "updatedAt", Value: now}}},
	}
	if upsert {
		update = append(update, bson.E{Key: "$setOnInsert", Value: bson.D{
			{Key: "lowStockThreshold", Value: DefaultLowStockThreshold}, {Key: "createdAt", Value: now},
		}})
	}
	return r.findOneAndUpdate(ctx, filter, update, upsert)
}

// CompareAndAdd adds da to available only if available is still expect
// (a stock count). errNoMatch if it changed meanwhile.
func (r *Repository) CompareAndAdd(ctx context.Context, shopID, productID bson.ObjectID, expect, da int64, now time.Time) (Stock, error) {
	filter := append(stockKey(shopID, productID), bson.E{Key: "available", Value: expect})
	update := bson.D{
		{Key: "$inc", Value: bson.D{{Key: "available", Value: da}}},
		{Key: "$set", Value: bson.D{{Key: "updatedAt", Value: now}}},
	}
	return r.findOneAndUpdate(ctx, filter, update, false)
}

func (r *Repository) findOneAndUpdate(ctx context.Context, filter, update bson.D, upsert bool) (Stock, error) {
	var s Stock
	err := r.stock.FindOneAndUpdate(ctx, filter, update,
		options.FindOneAndUpdate().SetReturnDocument(options.After).SetUpsert(upsert)).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Stock{}, errNoMatch
	}
	if err != nil {
		return Stock{}, fmt.Errorf("inventory: update stock: %w", err)
	}
	return s, nil
}

// SetThreshold changes a product's low-stock threshold, creating the
// record if it is missing.
func (r *Repository) SetThreshold(ctx context.Context, shopID, productID bson.ObjectID, n int64, now time.Time) error {
	_, err := r.stock.UpdateOne(ctx, stockKey(shopID, productID), bson.D{
		{Key: "$set", Value: bson.D{{Key: "lowStockThreshold", Value: n}, {Key: "updatedAt", Value: now}}},
		{Key: "$setOnInsert", Value: bson.D{
			{Key: "available", Value: int64(0)}, {Key: "reserved", Value: int64(0)}, {Key: "createdAt", Value: now},
		}},
	}, options.UpdateOne().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("inventory: set threshold: %w", err)
	}
	return nil
}

// InsertMovements appends movements to the ledger.
func (r *Repository) InsertMovements(ctx context.Context, ms []Movement) error {
	if len(ms) == 0 {
		return nil
	}
	docs := make([]any, len(ms))
	for i := range ms {
		docs[i] = ms[i]
	}
	if _, err := r.movements.InsertMany(ctx, docs); err != nil {
		return fmt.Errorf("inventory: insert movements: %w", err)
	}
	return nil
}

// MovementFilter narrows a movement listing. ShopID is required.
type MovementFilter struct {
	ShopID    bson.ObjectID
	ProductID *bson.ObjectID
	Type      Kind
	From, To  *time.Time // createdAt >= From, < To
}

func (f MovementFilter) bson() bson.D {
	filter := bson.D{{Key: "shopId", Value: f.ShopID}}
	if f.ProductID != nil {
		filter = append(filter, bson.E{Key: "productId", Value: *f.ProductID})
	}
	if f.Type != "" {
		filter = append(filter, bson.E{Key: "type", Value: f.Type})
	}
	if f.From != nil || f.To != nil {
		rng := bson.D{}
		if f.From != nil {
			rng = append(rng, bson.E{Key: "$gte", Value: *f.From})
		}
		if f.To != nil {
			rng = append(rng, bson.E{Key: "$lt", Value: *f.To})
		}
		filter = append(filter, bson.E{Key: "createdAt", Value: rng})
	}
	return filter
}

// ListMovements returns one page of movements, newest first, and the total.
func (r *Repository) ListMovements(ctx context.Context, f MovementFilter, skip, limit int64) ([]Movement, int64, error) {
	filter := f.bson()
	total, err := r.movements.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("inventory: count movements: %w", err)
	}
	cur, err := r.movements.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}).SetSkip(skip).SetLimit(limit))
	if err != nil {
		return nil, 0, fmt.Errorf("inventory: list movements: %w", err)
	}
	out := []Movement{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("inventory: decode movements: %w", err)
	}
	return out, total, nil
}

// SumDeltas returns the sums of a product's movement deltas (the ledger
// balance, for consistency checks).
func (r *Repository) SumDeltas(ctx context.Context, shopID, productID bson.ObjectID) (available, reserved int64, err error) {
	cur, err := r.movements.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: stockKey(shopID, productID)}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: nil},
			{Key: "available", Value: bson.D{{Key: "$sum", Value: "$availableDelta"}}},
			{Key: "reserved", Value: bson.D{{Key: "$sum", Value: "$reservedDelta"}}},
		}}},
	})
	if err != nil {
		return 0, 0, fmt.Errorf("inventory: sum movements: %w", err)
	}
	var rows []struct {
		Available int64 `bson:"available"`
		Reserved  int64 `bson:"reserved"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return 0, 0, fmt.Errorf("inventory: decode sums: %w", err)
	}
	if len(rows) == 0 {
		return 0, 0, nil
	}
	return rows[0].Available, rows[0].Reserved, nil
}

// Flow is the units that came into and went out of a shop's stock for one
// product. A movement's on-hand change (available + reserved deltas) is
// counted as in when positive and out when negative, so reserving or
// releasing order stock (available <-> reserved) is neither.
type Flow struct {
	In  int64 `bson:"in"`
	Out int64 `bson:"out"`
}

// Flows returns each product's units in and out from movements created in
// [start, end). Products without movements are missing from the map.
func (r *Repository) Flows(ctx context.Context, shopID bson.ObjectID, start, end time.Time) (map[bson.ObjectID]Flow, error) {
	onHand := bson.D{{Key: "$add", Value: bson.A{"$availableDelta", "$reservedDelta"}}}
	cur, err := r.movements.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: MovementFilter{ShopID: shopID, From: &start, To: &end}.bson()}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$productId"},
			{Key: "in", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$max", Value: bson.A{onHand, 0}}}}}},
			{Key: "out", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$max", Value: bson.A{
				bson.D{{Key: "$multiply", Value: bson.A{onHand, -1}}}, 0,
			}}}}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("inventory: flows: %w", err)
	}
	var rows []struct {
		ProductID bson.ObjectID `bson:"_id"`
		Flow      `bson:",inline"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("inventory: decode flows: %w", err)
	}
	out := make(map[bson.ObjectID]Flow, len(rows))
	for _, row := range rows {
		out[row.ProductID] = row.Flow
	}
	return out, nil
}
