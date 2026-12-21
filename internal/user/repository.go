package user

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

// Index names. Duplicate-key errors are mapped by name, so keep them stable.
const (
	indexEmail = "email_unique"
	indexPhone = "phone_unique"
)

// Repository is the only code that touches the users collection.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the users repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "email", Value: 1}}, Options: options.Index().SetName(indexEmail).SetUnique(true)},
		{
			Keys: bson.D{{Key: "phone", Value: 1}},
			Options: options.Index().SetName(indexPhone).SetUnique(true).
				SetPartialFilterExpression(bson.D{{Key: "phone", Value: bson.D{{Key: "$type", Value: "string"}}}}),
		},
	})
	if err != nil {
		return fmt.Errorf("user: create indexes: %w", err)
	}
	return nil
}

// Insert stores a new user.
func (r *Repository) Insert(ctx context.Context, u User) error {
	if _, err := r.coll.InsertOne(ctx, u); err != nil {
		return mapWriteError("insert", err)
	}
	return nil
}

// FindByID loads a user by ID.
func (r *Repository) FindByID(ctx context.Context, id bson.ObjectID) (User, error) {
	return r.findOne(ctx, bson.D{{Key: "_id", Value: id}})
}

// FindByEmail loads a user by normalised email.
func (r *Repository) FindByEmail(ctx context.Context, email string) (User, error) {
	return r.findOne(ctx, bson.D{{Key: "email", Value: email}})
}

// FindByPhone loads a user by E.164 phone.
func (r *Repository) FindByPhone(ctx context.Context, phone string) (User, error) {
	return r.findOne(ctx, bson.D{{Key: "phone", Value: phone}})
}

func (r *Repository) findOne(ctx context.Context, filter bson.D) (User, error) {
	var u User
	err := r.coll.FindOne(ctx, filter).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("user: find: %w", err)
	}
	return u, nil
}

// ReplacePending overwrites the registration data of an account that is
// still pending verification. ErrNotFound if it is no longer pending.
func (r *Repository) ReplacePending(ctx context.Context, id bson.ObjectID, name, phone, hash string, now time.Time) (User, error) {
	return r.update(ctx,
		bson.D{{Key: "_id", Value: id}, {Key: "status", Value: StatusPendingVerification}},
		setPhone(bson.D{{Key: "name", Value: name}, {Key: "passwordHash", Value: hash}, {Key: "updatedAt", Value: now}}, phone))
}

// ActivatePending turns a pending account into a verified, active one with
// new registration data (used when an invitation proves email ownership).
func (r *Repository) ActivatePending(ctx context.Context, id bson.ObjectID, name, phone, hash string, now time.Time) (User, error) {
	return r.update(ctx,
		bson.D{{Key: "_id", Value: id}, {Key: "status", Value: StatusPendingVerification}},
		setPhone(bson.D{
			{Key: "name", Value: name}, {Key: "passwordHash", Value: hash},
			{Key: "status", Value: StatusActive}, {Key: "emailVerifiedAt", Value: now}, {Key: "updatedAt", Value: now},
		}, phone))
}

// MarkEmailVerified sets emailVerifiedAt (if unset) and activates a pending
// account. Disabled accounts stay disabled.
func (r *Repository) MarkEmailVerified(ctx context.Context, id bson.ObjectID, now time.Time) (User, error) {
	return r.updatePipeline(ctx, bson.D{{Key: "_id", Value: id}}, verifySet(now, bson.D{{Key: "updatedAt", Value: now}}))
}

// SetPassword replaces the password hash; with verify, it also verifies the
// email and activates a pending account.
func (r *Repository) SetPassword(ctx context.Context, id bson.ObjectID, hash string, verify bool, now time.Time) (User, error) {
	set := bson.D{{Key: "passwordHash", Value: hash}, {Key: "updatedAt", Value: now}}
	if !verify {
		return r.update(ctx, bson.D{{Key: "_id", Value: id}}, bson.D{{Key: "$set", Value: set}})
	}
	return r.updatePipeline(ctx, bson.D{{Key: "_id", Value: id}}, verifySet(now, set))
}

// SetLastLogin records a successful login.
func (r *Repository) SetLastLogin(ctx context.Context, id bson.ObjectID, now time.Time) error {
	_, err := r.coll.UpdateByID(ctx, id, bson.D{{Key: "$set", Value: bson.D{{Key: "lastLoginAt", Value: now}}}})
	if err != nil {
		return fmt.Errorf("user: set last login: %w", err)
	}
	return nil
}

// UpdateProfile changes the name and/or phone. A nil pointer leaves the field
// unchanged; an empty phone removes it.
func (r *Repository) UpdateProfile(ctx context.Context, id bson.ObjectID, name, phone *string, now time.Time) (User, error) {
	set := bson.D{{Key: "updatedAt", Value: now}}
	if name != nil {
		set = append(set, bson.E{Key: "name", Value: *name})
	}
	update := bson.D{{Key: "$set", Value: set}}
	if phone != nil {
		update = setPhone(set, *phone)
	}
	return r.update(ctx, bson.D{{Key: "_id", Value: id}}, update)
}

// SetPhoneIfEmpty sets the phone only when the user has none. It returns the
// current user either way.
func (r *Repository) SetPhoneIfEmpty(ctx context.Context, id bson.ObjectID, phone string, now time.Time) (User, error) {
	u, err := r.update(ctx,
		bson.D{{Key: "_id", Value: id}, {Key: "phone", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "phone", Value: phone}, {Key: "updatedAt", Value: now}}}})
	if errors.Is(err, ErrNotFound) {
		return r.FindByID(ctx, id)
	}
	return u, err
}

// setPhone builds an update that sets the fields in set and sets or removes phone.
func setPhone(set bson.D, phone string) bson.D {
	if phone == "" {
		return bson.D{{Key: "$set", Value: set}, {Key: "$unset", Value: bson.D{{Key: "phone", Value: ""}}}}
	}
	return bson.D{{Key: "$set", Value: append(set, bson.E{Key: "phone", Value: phone})}}
}

// verifySet is an aggregation-pipeline update that verifies the email
// (keeping the first verification time) and activates a pending account.
// Values in extra are wrapped in $literal: inside a pipeline a string that
// starts with "$" (every argon2 hash does) would be read as a field path.
func verifySet(now time.Time, extra bson.D) bson.A {
	literal := make(bson.D, 0, len(extra))
	for _, e := range extra {
		literal = append(literal, bson.E{Key: e.Key, Value: bson.D{{Key: "$literal", Value: e.Value}}})
	}
	set := bson.D{
		{Key: "emailVerifiedAt", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$emailVerifiedAt", now}}}},
		{Key: "status", Value: bson.D{{Key: "$cond", Value: bson.A{
			bson.D{{Key: "$eq", Value: bson.A{"$status", StatusPendingVerification}}}, StatusActive, "$status",
		}}}},
	}
	return bson.A{bson.D{{Key: "$set", Value: append(set, literal...)}}}
}

func (r *Repository) update(ctx context.Context, filter bson.D, update bson.D) (User, error) {
	return r.findOneAndUpdate(ctx, filter, update)
}

func (r *Repository) updatePipeline(ctx context.Context, filter bson.D, pipeline bson.A) (User, error) {
	return r.findOneAndUpdate(ctx, filter, pipeline)
}

func (r *Repository) findOneAndUpdate(ctx context.Context, filter bson.D, update any) (User, error) {
	var u User
	err := r.coll.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, mapWriteError("update", err)
	}
	return u, nil
}

func mapWriteError(op string, err error) error {
	if mongo.IsDuplicateKeyError(err) {
		switch {
		case strings.Contains(err.Error(), indexPhone):
			return ErrPhoneTaken
		case strings.Contains(err.Error(), indexEmail):
			return ErrEmailTaken
		}
	}
	return fmt.Errorf("user: %s: %w", op, err)
}
