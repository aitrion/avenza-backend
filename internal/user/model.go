// Package user owns the users collection: one global identity per person,
// shared by the customer, staff and platform-admin roles.
package user

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "users"

// Status is the account lifecycle state.
type Status string

// Account states.
const (
	StatusPendingVerification Status = "pending_verification"
	StatusActive              Status = "active"
	StatusDisabled            Status = "disabled"
)

// PlatformRoleSuperAdmin is the only platform role.
const PlatformRoleSuperAdmin = "super_admin"

// User is the users document. PasswordHash never leaves the backend.
type User struct {
	ID              bson.ObjectID `bson:"_id"`
	Email           string        `bson:"email"`
	Phone           string        `bson:"phone,omitempty"` // E.164
	Name            string        `bson:"name"`
	EmailVerifiedAt *time.Time    `bson:"emailVerifiedAt,omitempty"`
	PasswordHash    string        `bson:"passwordHash"`
	PlatformRole    string        `bson:"platformRole,omitempty"`
	Status          Status        `bson:"status"`
	LastLoginAt     *time.Time    `bson:"lastLoginAt,omitempty"`
	// SavedPinCode is the PIN code the customer last chose for the marketplace.
	SavedPinCode string    `bson:"savedPinCode,omitempty"`
	CreatedAt    time.Time `bson:"createdAt"`
	UpdatedAt    time.Time `bson:"updatedAt"`
}

// EmailVerified reports whether the email address has been verified.
func (u User) EmailVerified() bool { return u.EmailVerifiedAt != nil }

// Errors returned by this module.
var (
	ErrNotFound     = errors.New("user: not found")
	ErrEmailTaken   = errors.New("user: email already registered")
	ErrPhoneTaken   = errors.New("user: phone already registered")
	ErrRoleConflict = errors.New("user: email belongs to an account with a different role")
)

// View is the public JSON shape of a user (the API's User schema).
type View struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	Phone         *string   `json:"phone"`
	EmailVerified bool      `json:"emailVerified"`
	PlatformRole  *string   `json:"platformRole"`
	Status        Status    `json:"status"`
	CreatedAt     time.Time `json:"createdAt"`
	// SavedPinCode is the marketplace PIN code the user saved (additive, M6).
	SavedPinCode *string `json:"savedPinCode"`
}

// ToView converts a user to its public JSON shape.
func ToView(u User) View {
	v := View{
		ID:            u.ID.Hex(),
		Name:          u.Name,
		Email:         u.Email,
		EmailVerified: u.EmailVerified(),
		Status:        u.Status,
		CreatedAt:     u.CreatedAt.UTC(),
	}
	if u.Phone != "" {
		phone := u.Phone
		v.Phone = &phone
	}
	if u.PlatformRole != "" {
		role := u.PlatformRole
		v.PlatformRole = &role
	}
	if u.SavedPinCode != "" {
		pin := u.SavedPinCode
		v.SavedPinCode = &pin
	}
	return v
}
