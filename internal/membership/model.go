package membership

import (
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "memberships"

// Status is the membership state.
type Status string

// Membership states.
const (
	// StatusInvited: an invitation is out; there is no user yet (userId is
	// unset until the invitation is accepted).
	StatusInvited  Status = "invited"
	StatusActive   Status = "active"
	StatusDisabled Status = "disabled"
)

// Membership links a user to a shop with a role. A membership created by
// staff management starts as "invited" with the invitee's email, name and
// phone and no userId; accepting the invitation sets userId and makes it
// active.
type Membership struct {
	ID     bson.ObjectID `bson:"_id"`
	ShopID bson.ObjectID `bson:"shopId"`
	// UserID is zero (and not stored) while the membership is invited.
	UserID              bson.ObjectID  `bson:"userId,omitempty"`
	Role                Role           `bson:"role"`
	PermissionOverrides Overrides      `bson:"permissionOverrides"`
	Status              Status         `bson:"status"`
	Email               string         `bson:"email,omitempty"` // invited email (normalised)
	Name                string         `bson:"name,omitempty"`  // invitee's name
	Phone               string         `bson:"phone,omitempty"` // invitee's phone (E.164)
	InvitedBy           *bson.ObjectID `bson:"invitedBy,omitempty"`
	InvitedAt           *time.Time     `bson:"invitedAt,omitempty"`
	JoinedAt            *time.Time     `bson:"joinedAt,omitempty"`
	CreatedAt           time.Time      `bson:"createdAt"`
	UpdatedAt           time.Time      `bson:"updatedAt"`
}

// Joined reports whether a user has accepted this membership.
func (m Membership) Joined() bool { return !m.UserID.IsZero() }

// Errors returned by this module.
var (
	ErrNotFound     = errors.New("membership: not found")
	ErrShopInactive = errors.New("membership: shop is inactive")
	ErrShopExpired  = errors.New("membership: shop validity has ended")
	ErrInvalidRole  = errors.New("membership: invalid role")
	// ErrDuplicate: the email or user already has a membership in the shop.
	ErrDuplicate = errors.New("membership: already a member of this shop")
	// ErrStateChanged: a conditional update found the membership in another state.
	ErrStateChanged = errors.New("membership: state changed")
)

// View is the API's Membership schema.
type View struct {
	ShopID      string      `json:"shopId"`
	ShopName    string      `json:"shopName"`
	Role        Role        `json:"role"`
	Permissions []string    `json:"permissions"`
	ShopStatus  shop.Status `json:"shopStatus"`
	ShopValid   bool        `json:"shopValid"`
}
