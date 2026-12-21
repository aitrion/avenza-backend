package customer

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"
)

// Linker keeps shop_customers.userId in step with registered users'
// phones (decision D12). The user module calls it (through its own
// PhoneLinker interface) when a verified account's phone is set, changed
// or removed. It only needs this module's repository, so it can be built
// before the user service.
type Linker struct {
	repo *Repository
	log  *zap.Logger
	now  func() time.Time
}

// NewLinker creates the linker.
func NewLinker(repo *Repository, log *zap.Logger) *Linker {
	if log == nil {
		log = zap.NewNop()
	}
	return &Linker{repo: repo, log: log, now: func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }}
}

// SyncUserPhone links the user to every shop customer with this E.164
// phone and unlinks customers whose phone no longer matches. An empty
// phone unlinks all of them. Failures are logged (never the phone): the
// user's own change has already succeeded.
func (l *Linker) SyncUserPhone(ctx context.Context, userID bson.ObjectID, phone string) {
	if err := l.repo.SyncUserPhone(ctx, userID, phone, l.now()); err != nil {
		l.log.Error("customer: D12 phone link failed", zap.String("userId", userID.Hex()), zap.Error(err))
	}
}
