package shop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Index names. Duplicate-key errors are mapped by name, so keep them stable.
const indexSlug = "slug_unique"

// nameCollation sorts and matches names case-insensitively.
var nameCollation = &options.Collation{Locale: "en", Strength: 2}

// Repository is the only code that touches the shops collection.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the shops repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "slug", Value: 1}},
			Options: options.Index().SetName(indexSlug).SetUnique(true).
				SetPartialFilterExpression(bson.D{{Key: "slug", Value: bson.D{{Key: "$type", Value: "string"}}}}),
		},
		{Keys: bson.D{{Key: "createdAt", Value: -1}}, Options: options.Index().SetName("created")},
		{Keys: bson.D{{Key: "status", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("status_created")},
		{Keys: bson.D{{Key: "validTo", Value: 1}}, Options: options.Index().SetName("valid_to")},
		{Keys: bson.D{{Key: "name", Value: 1}}, Options: options.Index().SetName("name_ci").SetCollation(nameCollation)},
		{
			Keys:    bson.D{{Key: "address.pinCode", Value: 1}, {Key: "status", Value: 1}, {Key: "marketplace.visible", Value: 1}},
			Options: options.Index().SetName("pin_status_visible"),
		},
	})
	if err != nil {
		return fmt.Errorf("shop: create indexes: %w", err)
	}
	return nil
}

// Insert stores a new shop. ErrSlugTaken if the slug is in use.
func (r *Repository) Insert(ctx context.Context, s Shop) error {
	if _, err := r.coll.InsertOne(ctx, s); err != nil {
		if mongo.IsDuplicateKeyError(err) && strings.Contains(err.Error(), indexSlug) {
			return ErrSlugTaken
		}
		return fmt.Errorf("shop: insert: %w", err)
	}
	return nil
}

// Delete removes a shop. It is only used to undo a creation whose owner
// invitation could not be stored (nothing else references the shop yet).
func (r *Repository) Delete(ctx context.Context, id bson.ObjectID) error {
	if _, err := r.coll.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}}); err != nil {
		return fmt.Errorf("shop: delete: %w", err)
	}
	return nil
}

// FindByID loads a shop.
func (r *Repository) FindByID(ctx context.Context, id bson.ObjectID) (Shop, error) {
	var s Shop
	err := r.coll.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Shop{}, ErrNotFound
	}
	if err != nil {
		return Shop{}, fmt.Errorf("shop: find: %w", err)
	}
	return s, nil
}

// FindBySlug loads a shop by its slug.
func (r *Repository) FindBySlug(ctx context.Context, slug string) (Shop, error) {
	var s Shop
	err := r.coll.FindOne(ctx, bson.D{{Key: "slug", Value: slug}}).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Shop{}, ErrNotFound
	}
	if err != nil {
		return Shop{}, fmt.Errorf("shop: find by slug: %w", err)
	}
	return s, nil
}

// FindByIDs loads the shops with the given IDs (summary fields only).
// Missing IDs are skipped.
func (r *Repository) FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]Shop, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	cur, err := r.coll.Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}},
		options.Find().SetProjection(bson.D{{Key: "name", Value: 1}, {Key: "status", Value: 1}, {Key: "validFrom", Value: 1}, {Key: "validTo", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("shop: find: %w", err)
	}
	var shops []Shop
	if err := cur.All(ctx, &shops); err != nil {
		return nil, fmt.Errorf("shop: decode: %w", err)
	}
	return shops, nil
}

// Replace writes next over the stored document only if the stored version
// is still expectVersion. ErrConflict if it changed (or the shop is gone).
func (r *Repository) Replace(ctx context.Context, expectVersion int64, next Shop) error {
	filter := bson.D{{Key: "_id", Value: next.ID}, versionFilter(expectVersion)}
	res, err := r.coll.ReplaceOne(ctx, filter, next)
	if err != nil {
		if mongo.IsDuplicateKeyError(err) && strings.Contains(err.Error(), indexSlug) {
			return ErrSlugTaken
		}
		return fmt.Errorf("shop: replace: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrConflict
	}
	return nil
}

// versionFilter matches a version; version 0 also matches documents
// written before the field existed.
func versionFilter(v int64) bson.E {
	if v == 0 {
		return bson.E{Key: "version", Value: bson.D{{Key: "$in", Value: bson.A{int64(0), nil}}}}
	}
	return bson.E{Key: "version", Value: v}
}

// ListOptions are a validated list query.
type ListOptions struct {
	Filter bson.D
	Sort   bson.D
	// Collate sorts names case-insensitively.
	Collate bool
	Skip    int64
	Limit   int64
}

// List returns one page of shops matching the filter, and the total count.
func (r *Repository) List(ctx context.Context, o ListOptions) ([]Shop, int64, error) {
	filter := o.Filter
	if filter == nil {
		filter = bson.D{}
	}
	total, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("shop: count: %w", err)
	}
	fo := options.Find().SetSort(o.Sort).SetSkip(o.Skip).SetLimit(o.Limit)
	if o.Collate {
		fo.SetCollation(nameCollation)
	}
	cur, err := r.coll.Find(ctx, filter, fo)
	if err != nil {
		return nil, 0, fmt.Errorf("shop: list: %w", err)
	}
	var out []Shop
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("shop: decode: %w", err)
	}
	return out, total, nil
}

// Count counts shops matching the filter.
func (r *Repository) Count(ctx context.Context, filter bson.D) (int64, error) {
	n, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return 0, fmt.Errorf("shop: count: %w", err)
	}
	return n, nil
}
