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
	StatusActive   Status = "active"
	StatusDisabled Status = "disabled"
)

// Membership links a user to a shop with a role.
type Membership struct {
	ID                  bson.ObjectID  `bson:"_id"`
	ShopID              bson.ObjectID  `bson:"shopId"`
	UserID              bson.ObjectID  `bson:"userId"`
	Role                Role           `bson:"role"`
	PermissionOverrides Overrides      `bson:"permissionOverrides"`
	Status              Status         `bson:"status"`
	InvitedBy           *bson.ObjectID `bson:"invitedBy,omitempty"`
	JoinedAt            time.Time      `bson:"joinedAt"`
	CreatedAt           time.Time      `bson:"createdAt"`
	UpdatedAt           time.Time      `bson:"updatedAt"`
}

// Errors returned by this module.
var (
	ErrNotFound     = errors.New("membership: not found")
	ErrShopInactive = errors.New("membership: shop is inactive")
	ErrShopExpired  = errors.New("membership: shop validity has ended")
	ErrInvalidRole  = errors.New("membership: invalid role")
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
