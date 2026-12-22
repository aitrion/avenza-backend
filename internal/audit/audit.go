// Package audit owns the append-only audit_logs collection: a record of
// sensitive actions with the actor and request ID. Entries never contain
// secrets (passwords, codes, tokens).
package audit

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
)

// CollectionName is the MongoDB collection owned by this module.
const CollectionName = "audit_logs"

// Actions recorded in M1. Add new ones here; never rename an existing one.
const (
	ActionPasswordChanged      = "auth.password_changed"
	ActionPasswordReset        = "auth.password_reset"
	ActionRefreshReuseDetected = "auth.refresh_reuse_detected"
	ActionLoginLocked          = "auth.login_locked"
	ActionInvitationAccepted   = "invitation.accepted"
	ActionSuperAdminCreated    = "user.super_admin_created"
)

// Actions recorded from M2.
const (
	ActionShopCreated                = "shop.created"
	ActionShopUpdated                = "shop.updated"
	ActionShopSuspended              = "shop.suspended"
	ActionShopActivated              = "shop.activated"
	ActionShopOwnerInviteResent      = "shop.owner_invite_resent"
	ActionShopProfileUpdated         = "shop.profile_updated"
	ActionShopTaxSettingsUpdated     = "shop.tax_settings_updated"
	ActionShopInvoiceSettingsUpdated = "shop.invoice_settings_updated"
	ActionShopMarketplaceUpdated     = "shop.marketplace_updated"
	ActionShopPaymentSettingsUpdated = "shop.payment_settings_updated"
	ActionShopPaymentQRUpdated       = "shop.payment_qr_updated"
	ActionShopPaymentQRRemoved       = "shop.payment_qr_removed"
	ActionStaffInvited               = "staff.invited"
	ActionStaffPermissionsUpdated    = "staff.permissions_updated"
	ActionStaffDisabled              = "staff.disabled"
	ActionStaffEnabled               = "staff.enabled"
	ActionStaffInviteResent          = "staff.invite_resent"
	ActionPlatformSettingsUpdated    = "platform.settings_updated"
)

// Actions recorded from M3 (catalogue and inventory).
const (
	ActionProductPriceChanged = "product.price_changed"
	ActionProductDeactivated  = "product.deactivated"
	ActionProductActivated    = "product.activated"
	ActionInventoryStockIn    = "inventory.stock_in"
	ActionInventoryAdjusted   = "inventory.adjusted"
)

// Actions recorded from M4 (bills and khata).
const (
	ActionBillCancelled        = "bill.cancelled"
	ActionKhataDebitRecorded   = "khata.debit_recorded"
	ActionKhataPaymentRecorded = "khata.payment_recorded"
	ActionKhataEntryReversed   = "khata.entry_reversed"
)

// Actions recorded from M6 (online orders).
const (
	ActionOrderPlaced                = "order.placed"
	ActionOrderAccepted              = "order.accepted"
	ActionOrderPreparing             = "order.preparing"
	ActionOrderReady                 = "order.ready"
	ActionOrderCompleted             = "order.completed"
	ActionOrderRejected              = "order.rejected"
	ActionOrderCancelled             = "order.cancelled"
	ActionOrderExpired               = "order.expired"
	ActionOrderBillCreated           = "order.bill_created"
	ActionOrderPaymentReferenceAdded = "order.payment_reference_added"
	ActionOrderPaymentConfirmed      = "order.payment_confirmed"
	ActionOrderPaymentNotReceived    = "order.payment_not_received"
)

// Actor is who performed the action.
type Actor struct {
	UserID         bson.ObjectID `bson:"userId"`
	PlatformRole   string        `bson:"platformRole,omitempty"`
	MembershipRole string        `bson:"membershipRole,omitempty"`
}

// Entity is what the action was performed on.
type Entity struct {
	Type string        `bson:"type"`
	ID   bson.ObjectID `bson:"id"`
}

// Entry is one audit log document.
type Entry struct {
	ID        bson.ObjectID  `bson:"_id"`
	ShopID    *bson.ObjectID `bson:"shopId,omitempty"`
	Actor     *Actor         `bson:"actor,omitempty"`
	Action    string         `bson:"action"`
	Entity    *Entity        `bson:"entity,omitempty"`
	Summary   bson.M         `bson:"summary,omitempty"`
	RequestID string         `bson:"requestId,omitempty"`
	IP        string         `bson:"ip,omitempty"`
	CreatedAt time.Time      `bson:"createdAt"`
}

// Repository stores audit entries.
type Repository struct {
	coll *mongo.Collection
}

// NewRepository creates the audit repository.
func NewRepository(db *mongo.Database) *Repository {
	return &Repository{coll: db.Collection(CollectionName)}
}

// EnsureIndexes creates the collection's indexes (idempotent).
func (r *Repository) EnsureIndexes(ctx context.Context) error {
	_, err := r.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "shopId", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("shop_created")},
		{Keys: bson.D{{Key: "actor.userId", Value: 1}, {Key: "createdAt", Value: -1}}, Options: options.Index().SetName("actor_created")},
		{Keys: bson.D{{Key: "createdAt", Value: -1}}, Options: options.Index().SetName("created")},
	})
	if err != nil {
		return fmt.Errorf("audit: create indexes: %w", err)
	}
	return nil
}

// Insert appends an entry.
func (r *Repository) Insert(ctx context.Context, e Entry) error {
	if _, err := r.coll.InsertOne(ctx, e); err != nil {
		return fmt.Errorf("audit: insert: %w", err)
	}
	return nil
}

// ListFilter narrows an audit log listing.
type ListFilter struct {
	ShopID *bson.ObjectID
}

// List returns one page of entries, newest first, and the total count.
func (r *Repository) List(ctx context.Context, f ListFilter, skip, limit int64) ([]Entry, int64, error) {
	filter := bson.D{}
	if f.ShopID != nil {
		filter = append(filter, bson.E{Key: "shopId", Value: *f.ShopID})
	}
	total, err := r.coll.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("audit: count: %w", err)
	}
	cur, err := r.coll.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "createdAt", Value: -1}, {Key: "_id", Value: -1}}).SetSkip(skip).SetLimit(limit))
	if err != nil {
		return nil, 0, fmt.Errorf("audit: list: %w", err)
	}
	var out []Entry
	if err := cur.All(ctx, &out); err != nil {
		return nil, 0, fmt.Errorf("audit: decode: %w", err)
	}
	return out, total, nil
}

// Store is the persistence the service needs.
type Store interface {
	Insert(ctx context.Context, e Entry) error
}

// Service records audit entries.
type Service struct {
	store Store
	log   *zap.Logger
	now   func() time.Time
}

// NewService creates the audit service.
func NewService(store Store, log *zap.Logger) *Service {
	return &Service{store: store, log: log, now: time.Now}
}

// Record appends an entry, filling its ID, timestamp, request ID and IP from
// the request context. A failure is logged and returned; callers whose
// primary action already succeeded usually continue.
func (s *Service) Record(ctx context.Context, e Entry) error {
	meta := reqctx.From(ctx)
	if e.ID.IsZero() {
		e.ID = bson.NewObjectID()
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = s.now().UTC()
	}
	if e.RequestID == "" {
		e.RequestID = meta.RequestID
	}
	if e.IP == "" {
		e.IP = meta.IP
	}
	// The audit write must not be lost because the client disconnected.
	if err := s.store.Insert(context.WithoutCancel(ctx), e); err != nil {
		s.log.Error("audit write failed", zap.String("action", e.Action), zap.String("requestId", e.RequestID), zap.Error(err))
		return err
	}
	return nil
}
