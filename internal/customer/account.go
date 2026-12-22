package customer

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// This file links shop customers to registered users for online orders
// (M6) and lists a user's shop customers across shops (the customer's own
// bills and khata, D12/D13).

// UserRef is the registered user an online order belongs to.
type UserRef struct {
	ID    bson.ObjectID
	Name  string
	Phone string // E.164 or ""
	Email string
}

// ForUser returns the shop's customer record for a registered user: the
// one linked to the user, else the one with the user's phone (linking it
// to the user), else a new record created from the user's name, phone and
// email and linked to the user. It runs in the caller's transaction (ctx
// carries the session). ErrPhoneTaken means a concurrent request created
// the record first; retry.
func (s *Service) ForUser(ctx context.Context, shopID, createdBy bson.ObjectID, u UserRef) (Customer, error) {
	c, err := s.repo.FindByUser(ctx, shopID, u.ID)
	if err == nil || !errors.Is(err, ErrNotFound) {
		return c, err
	}
	if u.Phone != "" {
		c, err := s.repo.FindByPhone(ctx, shopID, u.Phone)
		switch {
		case err == nil && c.UserID == nil:
			return s.repo.Update(ctx, shopID, c.ID, bson.D{{Key: "userId", Value: u.ID}, {Key: "updatedAt", Value: s.now()}}, nil)
		case err == nil:
			// Linked to another account (its phone changed since); the
			// record belongs to this phone, so it is used as it is.
			return c, nil
		case !errors.Is(err, ErrNotFound):
			return Customer{}, err
		}
	}
	verr := &validation.Error{}
	name := clean(u.Name)
	if utf8.RuneCountInString(name) > maxNameLen {
		name = string([]rune(name)[:maxNameLen])
	}
	if name == "" {
		name = "Online customer"
	}
	email := checkEmail(verr, u.Email)
	if len(verr.Fields) > 0 {
		email = "" // keep the record; the account's email is optional here
	}
	uid := u.ID
	now := s.now()
	c = Customer{
		ID: bson.NewObjectID(), ShopID: shopID, UserID: &uid, Name: name, Phone: u.Phone, Email: email,
		CreatedAt: now, UpdatedAt: now,
	}
	if !createdBy.IsZero() {
		cb := createdBy
		c.CreatedBy = &cb
	}
	if err := s.repo.Insert(ctx, c); err != nil {
		return Customer{}, err
	}
	return c, nil
}

// ListByUser returns every shop customer linked to the user, in any shop.
func (s *Service) ListByUser(ctx context.Context, userID bson.ObjectID) ([]Customer, error) {
	return s.repo.ListByUser(ctx, userID)
}

// FindForUser returns the user's linked customer record in one shop.
// ErrNotFound when there is none.
func (s *Service) FindForUser(ctx context.Context, shopID, userID bson.ObjectID) (Customer, error) {
	return s.repo.FindByUser(ctx, shopID, userID)
}

// FindByUser loads the shop's customer linked to the user (the oldest, if
// several).
func (r *Repository) FindByUser(ctx context.Context, shopID, userID bson.ObjectID) (Customer, error) {
	var c Customer
	cur, err := r.coll.Find(ctx, bson.D{{Key: "userId", Value: userID}, {Key: "shopId", Value: shopID}},
		options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}).SetLimit(1))
	if err != nil {
		return Customer{}, fmt.Errorf("customer: find by user: %w", err)
	}
	var out []Customer
	if err := cur.All(ctx, &out); err != nil {
		return Customer{}, fmt.Errorf("customer: decode by user: %w", err)
	}
	if len(out) == 0 {
		return c, ErrNotFound
	}
	return out[0], nil
}

// ListByUser loads every customer linked to the user (at most 500), oldest first.
func (r *Repository) ListByUser(ctx context.Context, userID bson.ObjectID) ([]Customer, error) {
	cur, err := r.coll.Find(ctx, bson.D{{Key: "userId", Value: userID}},
		options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}).SetLimit(500))
	if err != nil {
		return nil, fmt.Errorf("customer: list by user: %w", err)
	}
	out := []Customer{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("customer: decode list by user: %w", err)
	}
	return out, nil
}
