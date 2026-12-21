package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// otpRetention keeps expired codes for a day for abuse investigation.
const otpRetention = 24 * time.Hour

// SessionRepository is the only code that touches the sessions collection.
type SessionRepository struct {
	coll *mongo.Collection
}

// NewSessionRepository creates the sessions repository.
func NewSessionRepository(db *mongo.Database) *SessionRepository {
	return &SessionRepository{coll: db.Collection(SessionsCollection)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *SessionRepository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "tokenHash", Value: 1}}, Options: options.Index().SetName("token_unique").SetUnique(true)},
		{Keys: bson.D{{Key: "userId", Value: 1}, {Key: "revokedAt", Value: 1}}, Options: options.Index().SetName("user_revoked")},
		{Keys: bson.D{{Key: "familyId", Value: 1}}, Options: options.Index().SetName("family")},
		{Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: options.Index().SetName("expires_ttl").SetExpireAfterSeconds(0)},
	})
	if err != nil {
		return fmt.Errorf("auth: create session indexes: %w", err)
	}
	return nil
}

// Insert stores a session record.
func (r *SessionRepository) Insert(ctx context.Context, s SessionRecord) error {
	if _, err := r.coll.InsertOne(ctx, s); err != nil {
		return fmt.Errorf("auth: insert session: %w", err)
	}
	return nil
}

// FindByTokenHash loads a session record by token hash.
func (r *SessionRepository) FindByTokenHash(ctx context.Context, hash string) (SessionRecord, error) {
	var s SessionRecord
	err := r.coll.FindOne(ctx, bson.D{{Key: "tokenHash", Value: hash}}).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return SessionRecord{}, errNotFound
	}
	if err != nil {
		return SessionRecord{}, fmt.Errorf("auth: find session: %w", err)
	}
	return s, nil
}

// MarkReplaced atomically marks a live record as rotated. It reports false
// when the record was already rotated or revoked (a concurrent refresh).
func (r *SessionRepository) MarkReplaced(ctx context.Context, id, newID bson.ObjectID, now time.Time) (bool, error) {
	res, err := r.coll.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: id}, {Key: "replacedBy", Value: nil}, {Key: "revokedAt", Value: nil}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "replacedBy", Value: newID}, {Key: "replacedAt", Value: now}, {Key: "lastUsedAt", Value: now}}}})
	if err != nil {
		return false, fmt.Errorf("auth: rotate session: %w", err)
	}
	return res.ModifiedCount == 1, nil
}

// RevokeFamily revokes every record in a family.
func (r *SessionRepository) RevokeFamily(ctx context.Context, familyID bson.ObjectID, now time.Time) error {
	return r.revoke(ctx, bson.D{{Key: "familyId", Value: familyID}}, now)
}

// RevokeAllForUser revokes every session of a user.
func (r *SessionRepository) RevokeAllForUser(ctx context.Context, userID bson.ObjectID, now time.Time) error {
	return r.revoke(ctx, bson.D{{Key: "userId", Value: userID}}, now)
}

// RevokeAllForUserExcept revokes every session of a user except one family.
func (r *SessionRepository) RevokeAllForUserExcept(ctx context.Context, userID, keepFamily bson.ObjectID, now time.Time) error {
	return r.revoke(ctx, bson.D{{Key: "userId", Value: userID}, {Key: "familyId", Value: bson.D{{Key: "$ne", Value: keepFamily}}}}, now)
}

func (r *SessionRepository) revoke(ctx context.Context, filter bson.D, now time.Time) error {
	filter = append(filter, bson.E{Key: "revokedAt", Value: nil})
	if _, err := r.coll.UpdateMany(ctx, filter, bson.D{{Key: "$set", Value: bson.D{{Key: "revokedAt", Value: now}}}}); err != nil {
		return fmt.Errorf("auth: revoke sessions: %w", err)
	}
	return nil
}

// OTPRepository is the only code that touches the otp_verifications collection.
type OTPRepository struct {
	coll *mongo.Collection
}

// NewOTPRepository creates the OTP repository.
func NewOTPRepository(db *mongo.Database) *OTPRepository {
	return &OTPRepository{coll: db.Collection(OTPCollection)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *OTPRepository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "destination", Value: 1}, {Key: "purpose", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("destination_purpose_created")},
		{Keys: bson.D{{Key: "destination", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("destination_created")},
		{Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: options.Index().SetName("expires_ttl").SetExpireAfterSeconds(int32(otpRetention.Seconds()))},
	})
	if err != nil {
		return fmt.Errorf("auth: create otp indexes: %w", err)
	}
	return nil
}

// Insert stores a code record.
func (r *OTPRepository) Insert(ctx context.Context, o OTPRecord) error {
	if _, err := r.coll.InsertOne(ctx, o); err != nil {
		return fmt.Errorf("auth: insert otp: %w", err)
	}
	return nil
}

// Latest loads the newest code for an email and purpose.
func (r *OTPRepository) Latest(ctx context.Context, destination, purpose string) (OTPRecord, error) {
	var o OTPRecord
	err := r.coll.FindOne(ctx,
		bson.D{{Key: "destination", Value: destination}, {Key: "purpose", Value: purpose}},
		options.FindOne().SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}),
	).Decode(&o)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return OTPRecord{}, errNotFound
	}
	if err != nil {
		return OTPRecord{}, fmt.Errorf("auth: find otp: %w", err)
	}
	return o, nil
}

// CountSince counts codes sent to an email (any purpose) since a time.
func (r *OTPRepository) CountSince(ctx context.Context, destination string, since time.Time) (int64, error) {
	n, err := r.coll.CountDocuments(ctx, bson.D{{Key: "destination", Value: destination}, {Key: "createdAt", Value: bson.D{{Key: "$gte", Value: since}}}})
	if err != nil {
		return 0, fmt.Errorf("auth: count otps: %w", err)
	}
	return n, nil
}

// IncrementAttempts atomically counts one verification attempt on a live
// code with attempts left. ok is false otherwise.
func (r *OTPRepository) IncrementAttempts(ctx context.Context, id bson.ObjectID) (OTPRecord, bool, error) {
	var o OTPRecord
	err := r.coll.FindOneAndUpdate(ctx,
		bson.D{
			{Key: "_id", Value: id}, {Key: "consumedAt", Value: nil},
			{Key: "$expr", Value: bson.D{{Key: "$lt", Value: bson.A{"$attempts", "$maxAttempts"}}}},
		},
		bson.D{{Key: "$inc", Value: bson.D{{Key: "attempts", Value: 1}}}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&o)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return OTPRecord{}, false, nil
	}
	if err != nil {
		return OTPRecord{}, false, fmt.Errorf("auth: count otp attempt: %w", err)
	}
	return o, true, nil
}

// Consume atomically marks a code used. ok is false if it was already used.
func (r *OTPRepository) Consume(ctx context.Context, id bson.ObjectID, now time.Time) (bool, error) {
	res, err := r.coll.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: id}, {Key: "consumedAt", Value: nil}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "consumedAt", Value: now}}}})
	if err != nil {
		return false, fmt.Errorf("auth: consume otp: %w", err)
	}
	return res.ModifiedCount == 1, nil
}
