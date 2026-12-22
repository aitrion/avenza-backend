package membership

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

// Repository is the only code that touches the memberships collection.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the memberships repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// Index names. Duplicate-key errors are mapped by name, so keep them stable.
const (
	indexUserShop  = "user_shop_unique"
	indexShopEmail = "shop_email_unique"
)

// EnsureIndexes creates the collection's indexes (idempotent).
//
// user_shop_unique is partial (only documents with a userId) so several
// invited memberships without a user can exist in one shop. M1 created it
// without the filter; that version is dropped and recreated here.
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	if err := r.dropLegacyUserShopIndex(ctx); err != nil {
		return err
	}
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "userId", Value: 1}, {Key: "shopId", Value: 1}},
			Options: options.Index().SetName(indexUserShop).SetUnique(true).
				SetPartialFilterExpression(bson.D{{Key: "userId", Value: bson.D{{Key: "$type", Value: "objectId"}}}}),
		},
		{
			Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "email", Value: 1}},
			Options: options.Index().SetName(indexShopEmail).SetUnique(true).
				SetPartialFilterExpression(bson.D{{Key: "email", Value: bson.D{{Key: "$type", Value: "string"}}}}),
		},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "status", Value: 1}}, Options: options.Index().SetName("shop_status")},
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "role", Value: 1}}, Options: options.Index().SetName("shop_role")},
	})
	if err != nil {
		return fmt.Errorf("membership: create indexes: %w", err)
	}
	return nil
}

func (r *Repository) dropLegacyUserShopIndex(ctx context.Context) error {
	cur, err := r.coll.Indexes().List(ctx)
	if err != nil {
		return fmt.Errorf("membership: list indexes: %w", err)
	}
	var specs []bson.M
	if err := cur.All(ctx, &specs); err != nil {
		return fmt.Errorf("membership: list indexes: %w", err)
	}
	for _, spec := range specs {
		if spec["name"] == indexUserShop && spec["partialFilterExpression"] == nil {
			if err := r.coll.Indexes().DropOne(ctx, indexUserShop); err != nil {
				return fmt.Errorf("membership: drop legacy index: %w", err)
			}
		}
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
		return Membership{}, mapWriteError("upsert", err)
	}
	return m, nil
}

func mapWriteError(op string, err error) error {
	if mongo.IsDuplicateKeyError(err) && (strings.Contains(err.Error(), indexUserShop) || strings.Contains(err.Error(), indexShopEmail)) {
		return ErrDuplicate
	}
	return fmt.Errorf("membership: %s: %w", op, err)
}

// InsertInvited stores a new invited membership. ErrDuplicate if the
// email already has a membership in the shop.
func (r *Repository) InsertInvited(ctx context.Context, m Membership) error {
	if _, err := r.coll.InsertOne(ctx, m); err != nil {
		return mapWriteError("insert", err)
	}
	return nil
}

// DeleteInvited removes an invited membership that never became active
// (compensation when its invitation could not be stored).
func (r *Repository) DeleteInvited(ctx context.Context, shopID, id bson.ObjectID) error {
	_, err := r.coll.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}, {Key: "status", Value: StatusInvited}})
	if err != nil {
		return fmt.Errorf("membership: delete invited: %w", err)
	}
	return nil
}

// ActivateInvited attaches the user to an invited membership and makes it
// active. ErrStateChanged if it is no longer invited; ErrDuplicate if the
// user already has a membership in the shop.
func (r *Repository) ActivateInvited(ctx context.Context, shopID, id, userID bson.ObjectID, now time.Time) (Membership, error) {
	return r.findOneAndUpdate(ctx, "activate",
		bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}, {Key: "status", Value: StatusInvited}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "userId", Value: userID}, {Key: "status", Value: StatusActive}, {Key: "joinedAt", Value: now}, {Key: "updatedAt", Value: now},
		}}})
}

// FindInShop loads a membership by ID within a shop (any status).
func (r *Repository) FindInShop(ctx context.Context, shopID, id bson.ObjectID) (Membership, error) {
	return r.findOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}})
}

// FindByShopUser loads the user's membership in the shop (any status).
func (r *Repository) FindByShopUser(ctx context.Context, shopID, userID bson.ObjectID) (Membership, error) {
	return r.findOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "userId", Value: userID}})
}

// FindByShopEmail loads the membership invited with this email in the shop (any status).
func (r *Repository) FindByShopEmail(ctx context.Context, shopID bson.ObjectID, email string) (Membership, error) {
	return r.findOne(ctx, bson.D{{Key: "shopId", Value: shopID}, {Key: "email", Value: email}})
}

func (r *Repository) findOne(ctx context.Context, filter bson.D) (Membership, error) {
	var m Membership
	err := r.coll.FindOne(ctx, filter).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Membership{}, ErrNotFound
	}
	if err != nil {
		return Membership{}, fmt.Errorf("membership: find: %w", err)
	}
	return m, nil
}

// ListByShop lists the shop's memberships (optionally of one status),
// owners first, then oldest first.
func (r *Repository) ListByShop(ctx context.Context, shopID bson.ObjectID, status Status) ([]Membership, error) {
	filter := bson.D{{Key: "shopId", Value: shopID}}
	if status != "" {
		filter = append(filter, bson.E{Key: "status", Value: status})
	}
	cur, err := r.coll.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "role", Value: -1}, {Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("membership: list: %w", err)
	}
	var out []Membership
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("membership: decode: %w", err)
	}
	return out, nil
}

// ListOwners lists owner memberships (any status) of the given shops, oldest first.
func (r *Repository) ListOwners(ctx context.Context, shopIDs []bson.ObjectID) ([]Membership, error) {
	if len(shopIDs) == 0 {
		return nil, nil
	}
	cur, err := r.coll.Find(ctx,
		bson.D{{Key: "shopId", Value: bson.D{{Key: "$in", Value: shopIDs}}}, {Key: "role", Value: RoleOwner}},
		options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("membership: list owners: %w", err)
	}
	var out []Membership
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("membership: decode: %w", err)
	}
	return out, nil
}

// UpdateOverrides replaces an employee membership's overrides.
// ErrNotFound if there is no employee membership with this ID in the shop.
func (r *Repository) UpdateOverrides(ctx context.Context, shopID, id bson.ObjectID, o Overrides, now time.Time) (Membership, error) {
	m, err := r.findOneAndUpdate(ctx, "update overrides",
		bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}, {Key: "role", Value: RoleEmployee}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "permissionOverrides", Value: o}, {Key: "updatedAt", Value: now}}}})
	if errors.Is(err, ErrStateChanged) {
		return Membership{}, ErrNotFound
	}
	return m, err
}

// Transition moves an employee membership from one status to another.
// ErrStateChanged if it is not an employee membership in status from.
func (r *Repository) Transition(ctx context.Context, shopID, id bson.ObjectID, from, to Status, now time.Time) (Membership, error) {
	return r.findOneAndUpdate(ctx, "transition",
		bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}, {Key: "role", Value: RoleEmployee}, {Key: "status", Value: from}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "status", Value: to}, {Key: "updatedAt", Value: now}}}})
}

// TouchInvited records a re-sent invitation on an invited membership.
func (r *Repository) TouchInvited(ctx context.Context, shopID, id bson.ObjectID, now time.Time) error {
	_, err := r.coll.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: id}, {Key: "shopId", Value: shopID}, {Key: "status", Value: StatusInvited}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "invitedAt", Value: now}, {Key: "updatedAt", Value: now}}}})
	if err != nil {
		return fmt.Errorf("membership: touch: %w", err)
	}
	return nil
}

// UserIDsWithMembership returns the distinct users that belong to any
// shop (any status). Used to tell customers from staff.
func (r *Repository) UserIDsWithMembership(ctx context.Context) ([]bson.ObjectID, error) {
	res := r.coll.Distinct(ctx, "userId", bson.D{{Key: "userId", Value: bson.D{{Key: "$type", Value: "objectId"}}}})
	if err := res.Err(); err != nil {
		return nil, fmt.Errorf("membership: distinct users: %w", err)
	}
	var ids []bson.ObjectID
	if err := res.Decode(&ids); err != nil {
		return nil, fmt.Errorf("membership: decode users: %w", err)
	}
	return ids, nil
}

// HasAny reports whether the user has a membership in any shop (any status).
func (r *Repository) HasAny(ctx context.Context, userID bson.ObjectID) (bool, error) {
	n, err := r.coll.CountDocuments(ctx, bson.D{{Key: "userId", Value: userID}}, options.Count().SetLimit(1))
	if err != nil {
		return false, fmt.Errorf("membership: count: %w", err)
	}
	return n > 0, nil
}

func (r *Repository) findOneAndUpdate(ctx context.Context, op string, filter, update bson.D) (Membership, error) {
	var m Membership
	err := r.coll.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Membership{}, ErrStateChanged
	}
	if err != nil {
		return Membership{}, mapWriteError(op, err)
	}
	return m, nil
}
