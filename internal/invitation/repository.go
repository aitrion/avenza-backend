package invitation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Repository is the only code that touches the invitations collection.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the invitations repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "tokenHash", Value: 1}}, Options: options.Index().SetName("token_unique").SetUnique(true)},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "email", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("shop_email_created")},
		{
			Keys: bson.D{{Key: "membershipId", Value: 1}, {Key: "createdAt", Value: -1}},
			Options: options.Index().SetName("membership_created").
				SetPartialFilterExpression(bson.D{{Key: "membershipId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}),
		},
	})
	if err != nil {
		return fmt.Errorf("invitation: create indexes: %w", err)
	}
	return nil
}

// Insert stores a new invitation.
func (r *Repository) Insert(ctx context.Context, inv Invitation) error {
	if _, err := r.coll.InsertOne(ctx, inv); err != nil {
		return fmt.Errorf("invitation: insert: %w", err)
	}
	return nil
}

// FindByTokenHash loads an invitation by token hash.
func (r *Repository) FindByTokenHash(ctx context.Context, hash string) (Invitation, error) {
	var inv Invitation
	err := r.coll.FindOne(ctx, bson.D{{Key: "tokenHash", Value: hash}}).Decode(&inv)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Invitation{}, ErrNotFound
	}
	if err != nil {
		return Invitation{}, fmt.Errorf("invitation: find: %w", err)
	}
	return inv, nil
}

// RevokePending revokes every open invitation for the shop and email.
func (r *Repository) RevokePending(ctx context.Context, shopID bson.ObjectID, email string, now time.Time) error {
	_, err := r.coll.UpdateMany(ctx,
		bson.D{{Key: "shopId", Value: shopID}, {Key: "email", Value: email}, {Key: "acceptedAt", Value: nil}, {Key: "revokedAt", Value: nil}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "revokedAt", Value: now}}}})
	if err != nil {
		return fmt.Errorf("invitation: revoke: %w", err)
	}
	return nil
}

// Consume atomically marks an open, unexpired invitation accepted. It
// reports false when the invitation was already used, revoked or expired.
func (r *Repository) Consume(ctx context.Context, id bson.ObjectID, now time.Time) (bool, error) {
	res, err := r.coll.UpdateOne(ctx,
		bson.D{
			{Key: "_id", Value: id}, {Key: "acceptedAt", Value: nil}, {Key: "revokedAt", Value: nil},
			{Key: "expiresAt", Value: bson.D{{Key: "$gt", Value: now}}},
		},
		bson.D{{Key: "$set", Value: bson.D{{Key: "acceptedAt", Value: now}}}})
	if err != nil {
		return false, fmt.Errorf("invitation: consume: %w", err)
	}
	return res.ModifiedCount == 1, nil
}

// Unconsume reverts a Consume made at the given time (compensation when a
// later step of acceptance fails).
func (r *Repository) Unconsume(ctx context.Context, id bson.ObjectID, at time.Time) error {
	_, err := r.coll.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: id}, {Key: "acceptedAt", Value: at}, {Key: "acceptedBy", Value: nil}},
		bson.D{{Key: "$unset", Value: bson.D{{Key: "acceptedAt", Value: ""}}}})
	if err != nil {
		return fmt.Errorf("invitation: unconsume: %w", err)
	}
	return nil
}

// SetAcceptedBy records which user accepted the invitation.
func (r *Repository) SetAcceptedBy(ctx context.Context, id, userID bson.ObjectID) error {
	_, err := r.coll.UpdateByID(ctx, id, bson.D{{Key: "$set", Value: bson.D{{Key: "acceptedBy", Value: userID}}}})
	if err != nil {
		return fmt.Errorf("invitation: set accepted by: %w", err)
	}
	return nil
}

// LatestByMemberships returns the newest invitation of each membership.
func (r *Repository) LatestByMemberships(ctx context.Context, ids []bson.ObjectID) (map[bson.ObjectID]Invitation, error) {
	out := make(map[bson.ObjectID]Invitation, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	cur, err := r.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: "membershipId", Value: bson.D{{Key: "$in", Value: ids}}}}}},
		{{Key: "$sort", Value: bson.D{{Key: "membershipId", Value: 1}, {Key: "createdAt", Value: -1}}}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$membershipId"}, {Key: "doc", Value: bson.D{{Key: "$first", Value: "$$ROOT"}}}}}},
	})
	if err != nil {
		return nil, fmt.Errorf("invitation: latest: %w", err)
	}
	var rows []struct {
		Doc Invitation `bson:"doc"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("invitation: decode: %w", err)
	}
	for _, row := range rows {
		if row.Doc.MembershipID != nil {
			out[*row.Doc.MembershipID] = row.Doc
		}
	}
	return out, nil
}

// RevokeForMembership revokes every open invitation of a membership.
func (r *Repository) RevokeForMembership(ctx context.Context, shopID, membershipID bson.ObjectID, now time.Time) error {
	_, err := r.coll.UpdateMany(ctx,
		bson.D{{Key: "shopId", Value: shopID}, {Key: "membershipId", Value: membershipID}, {Key: "acceptedAt", Value: nil}, {Key: "revokedAt", Value: nil}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "revokedAt", Value: now}}}})
	if err != nil {
		return fmt.Errorf("invitation: revoke for membership: %w", err)
	}
	return nil
}
