// Package counter owns the counters collection: atomic per-shop sequences
// (generated SKUs now; invoice and order numbers in later milestones).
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

// Next atomically increments the shop's named sequence and returns the new
// value (the first call returns 1).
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
