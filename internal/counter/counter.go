// Package counter owns the counters collection: atomic per-shop sequences
// (generated SKUs, invoice numbers per financial year; order numbers in M6).
// A sequence is one document incremented with findOneAndUpdate, so two
// concurrent callers never get the same number.
package counter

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

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "counters"

// Sequence names. Add new ones here; never rename one (the name is part of
// the stored document ID).
const (
	SequenceSKU = "sku"
	// SequenceInvoicePrefix + financial year ("invoice:2026-27") numbers a
	// shop's bills; it restarts every financial year.
	SequenceInvoicePrefix = "invoice:"
	// SequenceOrder numbers a shop's online orders (ORD-000001, ...).
	SequenceOrder = "order"
)

// Repository is the only code that touches the counters collection.
type Repository struct {
	coll *mongo.Collection
	now  func() time.Time
}

// NewRepository creates the counters repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName), now: time.Now}
}

// EnsureIndexes creates the collection's indexes (idempotent). Documents
// are addressed by _id ("{shopId}:{name}"); shopId is indexed for
// per-shop maintenance.
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "shopId", Value: 1}}, Options: options.Index().SetName("shop"),
	})
	if err != nil {
		return fmt.Errorf("counter: create indexes: %w", err)
	}
	return nil
}

// Key is the document ID of a shop's sequence.
func Key(shopID bson.ObjectID, name string) string {
	return shopID.Hex() + ":" + name
}

// Ensure creates the shop's named sequence at 0 if it does not exist,
// without changing an existing one. Call it outside a transaction before
// Next runs inside one, so concurrent transactions never race to insert
// the same counter document (a duplicate-key error would abort them).
func (r *Repository) Ensure(ctx context.Context, shopID bson.ObjectID, name string) error {
	if shopID.IsZero() || strings.TrimSpace(name) == "" {
		return errors.New("counter: shop and name are required")
	}
	_, err := r.coll.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: Key(shopID, name)}},
		bson.D{{Key: "$setOnInsert", Value: bson.D{
			{Key: "shopId", Value: shopID}, {Key: "name", Value: name}, {Key: "seq", Value: int64(0)}, {Key: "updatedAt", Value: r.now().UTC()},
		}}},
		options.UpdateOne().SetUpsert(true),
	)
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("counter: ensure %s: %w", name, err)
	}
	return nil
}

// Next atomically increments the shop's named sequence and returns the new
// value (the first call returns 1). Inside a transaction the increment
// commits or rolls back with it, so an aborted bill leaves no gap.
func (r *Repository) Next(ctx context.Context, shopID bson.ObjectID, name string) (int64, error) {
	if shopID.IsZero() || strings.TrimSpace(name) == "" {
		return 0, errors.New("counter: shop and name are required")
	}
	var doc struct {
		Seq int64 `bson:"seq"`
	}
	var err error
	// Two first calls can race on the upsert; the loser retries once and
	// then finds the document.
	for attempt := 0; attempt < 2; attempt++ {
		err = r.coll.FindOneAndUpdate(ctx,
			bson.D{{Key: "_id", Value: Key(shopID, name)}},
			bson.D{
				{Key: "$inc", Value: bson.D{{Key: "seq", Value: int64(1)}}},
				{Key: "$set", Value: bson.D{{Key: "updatedAt", Value: r.now().UTC()}}},
				{Key: "$setOnInsert", Value: bson.D{{Key: "shopId", Value: shopID}, {Key: "name", Value: name}}},
			},
			options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
		).Decode(&doc)
		if err == nil || !mongo.IsDuplicateKeyError(err) {
			break
		}
	}
	if err != nil {
		return 0, fmt.Errorf("counter: next %s: %w", name, err)
	}
	return doc.Seq, nil
}
