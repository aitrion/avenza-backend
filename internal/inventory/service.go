package inventory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Products resolves products of a shop (implemented by the catalogue).
// Products not in the shop are missing from the result.
type Products interface {
	Refs(ctx context.Context, shopID bson.ObjectID, ids []bson.ObjectID) (map[bson.ObjectID]ProductRef, error)
}

// Users resolves actor names for movement snapshots.
type Users interface {
	FindByIDs(ctx context.Context, ids []bson.ObjectID) ([]user.User, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Deps are the service's collaborators.
type Deps struct {
	Repo     *Repository
	Products Products
	Users    Users
	Audit    Auditor
	Logger   *zap.Logger
}

// Service changes stock and reads the ledger.
type Service struct {
	repo     *Repository
	products Products
	users    Users
	audit    Auditor
	log      *zap.Logger
	now      func() time.Time
}

// NewService creates the inventory service.
func NewService(d Deps) *Service {
	log := d.Logger
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		repo: d.Repo, products: d.Products, users: d.Users, audit: d.Audit, log: log,
		now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) },
	}
}

// Applier is the interface bills (M4) and orders (M6) use to change stock.
// Declare a narrower copy in the consuming package if preferred.
type Applier interface {
	Apply(ctx context.Context, shopID bson.ObjectID, lines []Line, kind Kind, src Source, actor Actor) ([]Movement, error)
}

var _ Applier = (*Service)(nil)

// Limits.
const (
	// MaxApplyLines bounds the lines of one Apply call.
	MaxApplyLines = 500
	maxNoteLen    = 500
	maxCASRetries = 8
)

// Apply changes the stock of several products of one shop for a bill or an
// order, writing one movement per line. kind is one of KindSale,
// KindSaleReversal, KindReturn, KindOrderReserve, KindOrderRelease or
// KindOrderFulfil; every Line.Quantity is > 0 and the kind gives the
// direction (see Kind.Deltas).
//
// Each line is a conditional atomic update, so stock never goes below
// zero. Lines are applied in order; if one fails, the lines already
// applied are reverted and no movement is written, so the call changes
// all lines or none. When ctx carries a MongoDB session in a transaction,
// nothing is reverted by hand: the caller aborts the transaction.
//
// Errors: a *StockError wrapping ErrInsufficientStock or
// ErrInsufficientReserved (with the product and its current stock),
// ErrProductNotFound (wrapped, naming the product) when a product is not
// in the shop, ErrInvalidKind, or a *validation.Error for bad lines.
func (s *Service) Apply(ctx context.Context, shopID bson.ObjectID, lines []Line, kind Kind, src Source, actor Actor) ([]Movement, error) {
	if _, _, ok := kind.Deltas(1); !ok {
		return nil, ErrInvalidKind
	}
	if err := validateLines(lines); err != nil {
		return nil, err
	}
	if !src.Type.Valid() {
		return nil, validation.Field("source.type", "oneof", "Unknown movement source.")
	}
	ids := make([]bson.ObjectID, 0, len(lines))
	for _, l := range lines {
		ids = append(ids, l.ProductID)
	}
	refs, err := s.products.Refs(ctx, shopID, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, ok := refs[id]; !ok {
			return nil, fmt.Errorf("%w: %s", ErrProductNotFound, id.Hex())
		}
	}
	ma := s.movementActor(ctx, actor)
	now := s.now()
	rid := reqctx.From(ctx).RequestID

	movements := make([]Movement, 0, len(lines))
	var applied []change
	for _, l := range lines {
		da, dr, _ := kind.Deltas(l.Quantity)
		st, err := s.change(ctx, shopID, l.ProductID, da, dr, now)
		if err != nil {
			if errors.Is(err, errNoMatch) {
				err = s.stockError(ctx, shopID, l.ProductID, da, dr, l.Quantity)
			}
			s.compensate(ctx, shopID, applied, err)
			return nil, err
		}
		applied = append(applied, change{productID: l.ProductID, da: da, dr: dr})
		movements = append(movements, Movement{
			ID: bson.NewObjectID(), ShopID: shopID, ProductID: l.ProductID, ProductName: refs[l.ProductID].Name,
			Type: kind, AvailableDelta: da, ReservedDelta: dr, BalanceAfter: st.Available, ReservedAfter: st.Reserved,
			Source: src, Actor: ma, RequestID: rid, CreatedAt: now,
		})
	}
	if err := s.repo.InsertMovements(ctx, movements); err != nil {
		s.compensate(ctx, shopID, applied, err)
		return nil, err
	}
	return movements, nil
}

func validateLines(lines []Line) error {
	verr := &validation.Error{}
	switch {
	case len(lines) == 0:
		verr.Add("items", "required", "At least one item is required.")
	case len(lines) > MaxApplyLines:
		verr.Add("items", "max", fmt.Sprintf("At most %d items.", MaxApplyLines))
	}
	for i, l := range lines {
		if l.ProductID.IsZero() {
			verr.Add(fmt.Sprintf("items[%d].productId", i), "required", "This field is required.")
		}
		if l.Quantity < 1 || l.Quantity > MaxQuantity {
			verr.Add(fmt.Sprintf("items[%d].quantity", i), "range", "Must be a whole number of at least 1.")
		}
	}
	return verr.OrNil()
}

// change is one applied stock update, kept so it can be reverted.
type change struct {
	productID bson.ObjectID
	da, dr    int64
}

// change applies deltas, retrying once if two upserts of a missing record raced.
func (s *Service) change(ctx context.Context, shopID, productID bson.ObjectID, da, dr int64, now time.Time) (Stock, error) {
	st, err := s.repo.Change(ctx, shopID, productID, da, dr, now)
	if err != nil && mongo.IsDuplicateKeyError(err) {
		st, err = s.repo.Change(ctx, shopID, productID, da, dr, now)
	}
	return st, err
}

// compensate reverts applied changes (newest first) after a failure,
// unless a transaction will roll them back. A failed revert is logged: it
// leaves stock out of step with the ledger and needs a manual count.
func (s *Service) compensate(ctx context.Context, shopID bson.ObjectID, applied []change, cause error) {
	if len(applied) == 0 || mongo.SessionFromContext(ctx) != nil {
		return
	}
	cctx := context.WithoutCancel(ctx)
	now := s.now()
	for i := len(applied) - 1; i >= 0; i-- {
		c := applied[i]
		if _, err := s.change(cctx, shopID, c.productID, -c.da, -c.dr, now); err != nil {
			s.log.Error("inventory: compensation failed; stock differs from the ledger",
				zap.String("shopId", shopID.Hex()), zap.String("productId", c.productID.Hex()),
				zap.Int64("availableDelta", -c.da), zap.Int64("reservedDelta", -c.dr),
				zap.String("requestId", reqctx.From(ctx).RequestID), zap.NamedError("cause", cause), zap.Error(err))
		}
	}
}

// stockError explains a conditional update that matched nothing.
func (s *Service) stockError(ctx context.Context, shopID, productID bson.ObjectID, da, dr, qty int64) error {
	st, err := s.repo.FindStock(ctx, shopID, productID)
	if err != nil && !errors.Is(err, errNoMatch) {
		return err
	}
	e := &StockError{Err: ErrInsufficientStock, ProductID: productID, Available: st.Available, Reserved: st.Reserved, Requested: qty}
	if (da >= 0 || st.Available >= -da) && dr < 0 {
		e.Err = ErrInsufficientReserved
	}
	return e
}

func (s *Service) movementActor(ctx context.Context, a Actor) *MovementActor {
	if a.UserID.IsZero() {
		return nil
	}
	ma := &MovementActor{UserID: a.UserID, Name: a.Name}
	if ma.Name == "" && s.users != nil {
		if us, err := s.users.FindByIDs(ctx, []bson.ObjectID{a.UserID}); err == nil && len(us) == 1 {
			ma.Name = us[0].Name
		}
	}
	return ma
}

// ---- catalogue operations ----

// Open creates a new product's stock record with its opening stock and
// threshold, and an opening movement when opening > 0. On failure nothing
// is left behind.
func (s *Service) Open(ctx context.Context, shopID bson.ObjectID, p ProductRef, opening, threshold int64, actor Actor) error {
	if opening < 0 || opening > MaxQuantity || threshold < 0 || threshold > MaxQuantity {
		return validation.Field("openingStock", "range", "Must be a whole number from 0.")
	}
	now := s.now()
	if err := s.repo.InsertStock(ctx, Stock{
		ID: bson.NewObjectID(), ShopID: shopID, ProductID: p.ID, Available: opening,
		LowStockThreshold: threshold, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		return err
	}
	if opening == 0 {
		return nil
	}
	pid := p.ID
	err := s.repo.InsertMovements(ctx, []Movement{{
		ID: bson.NewObjectID(), ShopID: shopID, ProductID: p.ID, ProductName: p.Name, Type: KindOpening,
		AvailableDelta: opening, BalanceAfter: opening,
		Source: Source{Type: SourceProduct, ID: &pid, Label: "Opening stock"},
		Actor:  s.movementActor(ctx, actor), RequestID: reqctx.From(ctx).RequestID, CreatedAt: now,
	}})
	if err != nil {
		if derr := s.repo.DeleteStock(context.WithoutCancel(ctx), shopID, p.ID); derr != nil {
			err = errors.Join(err, derr)
		}
		return err
	}
	return nil
}

// StockInInput records received goods. The catalogue validates and
// applies the purchase price, batch and expiry to the product; they are
// also kept on the movement.
type StockInInput struct {
	Quantity           int64
	PurchasePricePaise *int64
	BatchNo            string
	ExpiryDate         string
	Note               string
}

// StockIn adds received stock to a product and records a stock_in
// movement. Audited.
func (s *Service) StockIn(ctx context.Context, shopID bson.ObjectID, p ProductRef, in StockInInput, actor Actor) (Movement, error) {
	verr := &validation.Error{}
	if in.Quantity < 1 || in.Quantity > MaxQuantity {
		verr.Add("quantity", "gt", "Must be a whole number greater than 0.")
	}
	note := cleanNote(verr, in.Note)
	if err := verr.OrNil(); err != nil {
		return Movement{}, err
	}
	now := s.now()
	st, err := s.change(ctx, shopID, p.ID, in.Quantity, 0, now)
	if err != nil {
		return Movement{}, err
	}
	m := Movement{
		ID: bson.NewObjectID(), ShopID: shopID, ProductID: p.ID, ProductName: p.Name, Type: KindStockIn,
		AvailableDelta: in.Quantity, BalanceAfter: st.Available, ReservedAfter: st.Reserved,
		Source: Source{Type: SourceStockIn}, Note: note, BatchNo: in.BatchNo, ExpiryDate: in.ExpiryDate,
		PurchasePrice: in.PurchasePricePaise,
		Actor:         s.movementActor(ctx, actor), RequestID: reqctx.From(ctx).RequestID, CreatedAt: now,
	}
	if err := s.repo.InsertMovements(ctx, []Movement{m}); err != nil {
		s.compensate(ctx, shopID, []change{{productID: p.ID, da: in.Quantity}}, err)
		return Movement{}, err
	}
	summary := bson.M{"quantity": in.Quantity, "balanceAfter": st.Available, "movementId": m.ID}
	if in.PurchasePricePaise != nil {
		summary["purchasePricePaise"] = *in.PurchasePricePaise
	}
	s.record(ctx, actor, audit.ActionInventoryStockIn, shopID, p.ID, summary)
	return m, nil
}

// Adjustment reasons.
const (
	ReasonDamage = "damage"
	ReasonExpiry = "expiry"
	ReasonCount  = "count"
	ReasonOther  = "other"
)

// AdjustInput corrects a product's stock: a signed Delta for damage,
// expiry or other, or the CountedQuantity found by a stock count.
type AdjustInput struct {
	Reason          string
	Delta           *int64
	CountedQuantity *int64
	Note            string
}

// ValidateAdjust checks an adjustment and returns its movement kind and
// cleaned note. Rules: reason is damage, expiry, count or other; exactly
// one of delta and countedQuantity; count uses countedQuantity (>= 0), the
// others use delta (non-zero); damage and expiry can only remove stock.
func ValidateAdjust(in AdjustInput) (Kind, string, error) {
	verr := &validation.Error{}
	var kind Kind
	switch in.Reason {
	case ReasonDamage:
		kind = KindAdjustDamage
	case ReasonExpiry:
		kind = KindAdjustExpiry
	case ReasonCount:
		kind = KindAdjustCount
	case ReasonOther:
		kind = KindAdjustOther
	case "":
		verr.Add("reason", "required", "This field is required.")
	default:
		verr.Add("reason", "oneof", "Must be one of: damage, expiry, count, other.")
	}
	switch {
	case in.Delta != nil && in.CountedQuantity != nil:
		verr.Add("countedQuantity", "excluded_with", "Send either delta or countedQuantity, not both.")
	case in.Reason == ReasonCount && in.Delta != nil:
		verr.Add("delta", "excluded", "A stock count uses countedQuantity, not delta.")
	case in.Reason == ReasonCount && in.CountedQuantity == nil:
		verr.Add("countedQuantity", "required", "A stock count needs countedQuantity.")
	case in.Reason != ReasonCount && in.Reason != "" && in.CountedQuantity != nil:
		verr.Add("countedQuantity", "excluded", "countedQuantity is only used when the reason is count.")
	case in.Reason != ReasonCount && in.Reason != "" && in.Delta == nil:
		verr.Add("delta", "required", "This field is required.")
	}
	if in.Delta != nil {
		d := *in.Delta
		switch {
		case d == 0:
			verr.Add("delta", "ne", "Must not be 0.")
		case d > MaxQuantity || d < -MaxQuantity:
			verr.Add("delta", "range", "Is too large.")
		case d > 0 && (in.Reason == ReasonDamage || in.Reason == ReasonExpiry):
			verr.Add("delta", "negative", "Damaged or expired stock can only be removed: use a negative delta.")
		}
	}
	if in.CountedQuantity != nil && (*in.CountedQuantity < 0 || *in.CountedQuantity > MaxQuantity) {
		verr.Add("countedQuantity", "gte", "Must be a whole number of at least 0.")
	}
	note := cleanNote(verr, in.Note)
	if err := verr.OrNil(); err != nil {
		return "", "", err
	}
	return kind, note, nil
}

// CountDelta is the change a stock count makes: counted - available.
func CountDelta(counted, available int64) int64 { return counted - available }

// Adjust applies an adjustment and records its movement. Stock never goes
// below zero (a *StockError wrapping ErrInsufficientStock). A count equal
// to what is available returns ErrNoChange and writes nothing. Audited.
func (s *Service) Adjust(ctx context.Context, shopID bson.ObjectID, p ProductRef, in AdjustInput, actor Actor) (Movement, error) {
	kind, note, err := ValidateAdjust(in)
	if err != nil {
		return Movement{}, err
	}
	now := s.now()
	var st Stock
	var delta int64
	if kind == KindAdjustCount {
		st, delta, err = s.applyCount(ctx, shopID, p.ID, *in.CountedQuantity, now)
	} else {
		delta = *in.Delta
		st, err = s.change(ctx, shopID, p.ID, delta, 0, now)
		if errors.Is(err, errNoMatch) {
			err = s.stockError(ctx, shopID, p.ID, delta, 0, -delta)
		}
	}
	if err != nil {
		return Movement{}, err
	}
	m := Movement{
		ID: bson.NewObjectID(), ShopID: shopID, ProductID: p.ID, ProductName: p.Name, Type: kind,
		AvailableDelta: delta, BalanceAfter: st.Available, ReservedAfter: st.Reserved,
		Source: Source{Type: SourceAdjustment}, Reason: in.Reason, Note: note,
		Actor: s.movementActor(ctx, actor), RequestID: reqctx.From(ctx).RequestID, CreatedAt: now,
	}
	if err := s.repo.InsertMovements(ctx, []Movement{m}); err != nil {
		s.compensate(ctx, shopID, []change{{productID: p.ID, da: delta}}, err)
		return Movement{}, err
	}
	summary := bson.M{"reason": in.Reason, "delta": delta, "balanceAfter": st.Available, "movementId": m.ID}
	if in.CountedQuantity != nil {
		summary["countedQuantity"] = *in.CountedQuantity
	}
	s.record(ctx, actor, audit.ActionInventoryAdjusted, shopID, p.ID, summary)
	return m, nil
}

// applyCount sets available to counted with a compare-and-set on the
// current value, retrying when another change lands in between.
func (s *Service) applyCount(ctx context.Context, shopID, productID bson.ObjectID, counted int64, now time.Time) (Stock, int64, error) {
	for attempt := 0; attempt < maxCASRetries; attempt++ {
		cur, err := s.repo.FindStock(ctx, shopID, productID)
		if errors.Is(err, errNoMatch) {
			// No record yet: create an empty one, then count against it.
			if _, err := s.change(ctx, shopID, productID, 0, 0, now); err != nil {
				return Stock{}, 0, err
			}
			continue
		}
		if err != nil {
			return Stock{}, 0, err
		}
		delta := CountDelta(counted, cur.Available)
		if delta == 0 {
			return cur, 0, ErrNoChange
		}
		st, err := s.repo.CompareAndAdd(ctx, shopID, productID, cur.Available, delta, now)
		if errors.Is(err, errNoMatch) {
			continue
		}
		if err != nil {
			return Stock{}, 0, err
		}
		return st, delta, nil
	}
	return Stock{}, 0, ErrConflict
}

// SetThreshold changes a product's low-stock threshold.
func (s *Service) SetThreshold(ctx context.Context, shopID, productID bson.ObjectID, n int64) error {
	if n < 0 || n > MaxQuantity {
		return validation.Field("lowStockThreshold", "gte", "Must be a whole number of at least 0.")
	}
	return s.repo.SetThreshold(ctx, shopID, productID, n, s.now())
}

// Levels returns the stock of several products of one shop. A product
// without a stock record gets zeros and the default threshold.
func (s *Service) Levels(ctx context.Context, shopID bson.ObjectID, productIDs []bson.ObjectID) (map[bson.ObjectID]Level, error) {
	found, err := s.repo.FindLevels(ctx, shopID, productIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range productIDs {
		if _, ok := found[id]; !ok {
			found[id] = Level{LowStockThreshold: DefaultLowStockThreshold}
		}
	}
	return found, nil
}

// LedgerBalance returns the sums of a product's movement deltas. They
// equal its available and reserved stock while the ledger is consistent.
func (s *Service) LedgerBalance(ctx context.Context, shopID, productID bson.ObjectID) (available, reserved int64, err error) {
	return s.repo.SumDeltas(ctx, shopID, productID)
}

// Flows returns each product's units in and out from movements created in
// [start, end) (see Flow).
func (s *Service) Flows(ctx context.Context, shopID bson.ObjectID, start, end time.Time) (map[bson.ObjectID]Flow, error) {
	return s.repo.Flows(ctx, shopID, start, end)
}

func (s *Service) record(ctx context.Context, actor Actor, action string, shopID, productID bson.ObjectID, summary bson.M) {
	if s.audit == nil {
		return
	}
	sid := shopID
	_ = s.audit.Record(ctx, audit.Entry{
		ShopID: &sid, Actor: &audit.Actor{UserID: actor.UserID, MembershipRole: actor.Role}, Action: action,
		Entity: &audit.Entity{Type: "product", ID: productID}, Summary: summary,
	})
}

func cleanNote(verr *validation.Error, note string) string {
	n := strings.TrimSpace(note)
	if utf8.RuneCountInString(n) > maxNoteLen {
		verr.Add("note", "max", fmt.Sprintf("Must be at most %d characters.", maxNoteLen))
	}
	return n
}
