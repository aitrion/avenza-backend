package shop

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// AssetsCollectionName is the MongoDB collection holding small shop files.
const AssetsCollectionName = "shop_assets"

// AssetKindPaymentQR is the shop's UPI QR image.
const AssetKindPaymentQR = "payment_qr"

// Asset is a small binary file owned by a shop (at most a few hundred KB).
type Asset struct {
	ID          bson.ObjectID `bson:"_id"`
	ShopID      bson.ObjectID `bson:"shopId"`
	Kind        string        `bson:"kind"`
	ContentType string        `bson:"contentType"`
	Data        []byte        `bson:"data"`
	SizeBytes   int           `bson:"sizeBytes"`
	UpdatedBy   bson.ObjectID `bson:"updatedBy"`
	UpdatedAt   time.Time     `bson:"updatedAt"`
}

// ErrAssetNotFound is returned when a shop has no asset of the kind.
var ErrAssetNotFound = errors.New("shop: asset not found")

// AssetRepository is the only code that touches shop_assets. Every method
// filters by shopId.
type AssetRepository struct {
	coll *mongo.Collection
}

// NewAssetRepository creates the shop assets repository.
func NewAssetRepository(db *mongo.Database) *AssetRepository {
	return &AssetRepository{coll: db.Collection(AssetsCollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *AssetRepository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "kind", Value: 1}}, Options: options.Index().SetName("shop_kind_unique").SetUnique(true),
	})
	if err != nil {
		return fmt.Errorf("shop: create asset indexes: %w", err)
	}
	return nil
}

// Put stores (or replaces) the shop's asset of a.Kind.
func (r *AssetRepository) Put(ctx context.Context, a Asset) error {
	_, err := r.coll.UpdateOne(ctx,
		bson.D{{Key: "shopId", Value: a.ShopID}, {Key: "kind", Value: a.Kind}},
		bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "contentType", Value: a.ContentType}, {Key: "data", Value: a.Data}, {Key: "sizeBytes", Value: a.SizeBytes},
				{Key: "updatedBy", Value: a.UpdatedBy}, {Key: "updatedAt", Value: a.UpdatedAt},
			}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "_id", Value: bson.NewObjectID()}}},
		},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("shop: put asset: %w", err)
	}
	return nil
}

// Get loads the shop's asset of the kind.
func (r *AssetRepository) Get(ctx context.Context, shopID bson.ObjectID, kind string) (Asset, error) {
	var a Asset
	err := r.coll.FindOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "kind", Value: kind}}).Decode(&a)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Asset{}, ErrAssetNotFound
	}
	if err != nil {
		return Asset{}, fmt.Errorf("shop: get asset: %w", err)
	}
	return a, nil
}

// Delete removes the shop's asset of the kind (no error if absent).
func (r *AssetRepository) Delete(ctx context.Context, shopID bson.ObjectID, kind string) error {
	if _, err := r.coll.DeleteOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "kind", Value: kind}}); err != nil {
		return fmt.Errorf("shop: delete asset: %w", err)
	}
	return nil
}
