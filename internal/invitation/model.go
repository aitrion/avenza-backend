// Package invitation owns the invitations collection: email invitations
// that create shop owner and employee accounts (decision D6). There is no
// public create endpoint; shop onboarding and staff management (M2) call
// Service.Create.
package invitation

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/membership"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "invitations"

// TTL is how long an invitation link stays valid.
const TTL = 7 * 24 * time.Hour

// Invitation is the invitations document. The plain token is never stored.
type Invitation struct {
	ID     bson.ObjectID `bson:"_id"`
	ShopID bson.ObjectID `bson:"shopId"`
	// MembershipID is the invited membership this invitation activates
	// (set by staff management and shop onboarding). Without it, accepting
	// creates or reactivates a membership directly (M1 behaviour).
	MembershipID        *bson.ObjectID       `bson:"membershipId,omitempty"`
	Email               string               `bson:"email"`
	Phone               string               `bson:"phone,omitempty"`
	Name                string               `bson:"name,omitempty"`
	Role                membership.Role      `bson:"role"`
	PermissionOverrides membership.Overrides `bson:"permissionOverrides"`
	TokenHash           string               `bson:"tokenHash"`
	InvitedBy           bson.ObjectID        `bson:"invitedBy"`
	ExpiresAt           time.Time            `bson:"expiresAt"`
	AcceptedAt          *time.Time           `bson:"acceptedAt,omitempty"`
	AcceptedBy          *bson.ObjectID       `bson:"acceptedBy,omitempty"`
	RevokedAt           *time.Time           `bson:"revokedAt,omitempty"`
	CreatedAt           time.Time            `bson:"createdAt"`
}

// Errors returned by this module.
var (
	ErrNotFound        = errors.New("invitation: not found")
	ErrExpired         = errors.New("invitation: expired")
	ErrAccountDisabled = errors.New("invitation: account is disabled")
	// ErrInvalidCredentials: the invited email has an account and the
	// password given does not match it.
	ErrInvalidCredentials = errors.New("invitation: invalid credentials")
	ErrShopNotFound       = errors.New("invitation: shop not found")
)

// State is an invitation's status for display.
type State string

// Invitation states.
const (
	StatePending  State = "pending"
	StateAccepted State = "accepted"
	StateExpired  State = "expired" // expired or revoked
)

// StateAt returns the invitation's state at the given time.
func (i Invitation) StateAt(now time.Time) State {
	switch {
	case i.AcceptedAt != nil:
		return StateAccepted
	case i.RevokedAt != nil || !now.Before(i.ExpiresAt):
		return StateExpired
	}
	return StatePending
}

// maxTokenLen bounds tokens accepted from clients (ours are 43 characters).
const maxTokenLen = 128

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
