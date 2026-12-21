package membership

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Repository is the only code that touches the memberships collection.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the memberships repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "userId", Value: 1}, {Key: "shopId", Value: 1}}, Options: options.Index().SetName("user_shop_unique").SetUnique(true)},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "status", Value: 1}}, Options: options.Index().SetName("shop_status")},
	})
	if err != nil {
		return fmt.Errorf("membership: create indexes: %w", err)
	}
	return nil
}

// FindActive loads the user's active membership in the shop.
func (r *Repository) FindActive(ctx context.Context, userID, shopID bson.ObjectID) (Membership, error) {
	var m Membership
	err := r.coll.FindOne(ctx, bson.D{
		{Key: "userId", Value: userID}, {Key: "shopId", Value: shopID}, {Key: "status", Value: StatusActive},
	}).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Membership{}, ErrNotFound
	}
	if err != nil {
		return Membership{}, fmt.Errorf("membership: find: %w", err)
	}
	return m, nil
}

// ListActiveByUser lists the user's active memberships, oldest first.
func (r *Repository) ListActiveByUser(ctx context.Context, userID bson.ObjectID) ([]Membership, error) {
	cur, err := r.coll.Find(ctx,
		bson.D{{Key: "userId", Value: userID}, {Key: "status", Value: StatusActive}},
		options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("membership: list: %w", err)
	}
	var out []Membership
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("membership: decode: %w", err)
	}
	return out, nil
}

// Upsert creates the membership, or reactivates an existing one with the given role.
func (r *Repository) Upsert(ctx context.Context, in AddInput, now time.Time) (Membership, error) {
	set := bson.D{
		{Key: "role", Value: in.Role},
		{Key: "permissionOverrides", Value: in.Overrides},
		{Key: "status", Value: StatusActive},
		{Key: "joinedAt", Value: now},
		{Key: "updatedAt", Value: now},
	}
	if in.InvitedBy != nil {
		set = append(set, bson.E{Key: "invitedBy", Value: *in.InvitedBy})
	}
	var m Membership
	err := r.coll.FindOneAndUpdate(ctx,
		bson.D{{Key: "userId", Value: in.UserID}, {Key: "shopId", Value: in.ShopID}},
		bson.D{{Key: "$set", Value: set}, {Key: "$setOnInsert", Value: bson.D{{Key: "createdAt", Value: now}}}},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&m)
	if err != nil {
		return Membership{}, fmt.Errorf("membership: upsert: %w", err)
	}
	return m, nil
}
