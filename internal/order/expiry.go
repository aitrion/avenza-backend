package order

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/notification"
)

// Expiry settings.
const (
	SweepInterval   = time.Minute
	sweepBatch      = 100
	expiryNote      = "Not accepted by the shop within 24 hours."
	sweepMaxBatches = 50
)

// ExpireDue expires placed orders whose reservation has run out, each in
// its own transaction: a conditional update placed -> expired (also
// requiring stockState reserved and reservationExpiresAt <= now) and the
// stock release. If another instance or the shop got there first the
// conditional update matches nothing and the order is skipped, so stock is
// released exactly once however many sweepers run. Each expired customer
// is emailed. It returns how many orders it expired.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	expired := 0
	for range sweepMaxBatches {
		now := s.now()
		due, err := s.repo.DueForExpiry(ctx, now, sweepBatch)
		if err != nil {
			return expired, err
		}
		moved := 0
		for _, d := range due {
			if ctx.Err() != nil {
				return expired, ctx.Err()
			}
			o, err := s.move(ctx, ShopScope(d.ShopID), d.ID, step{
				to: StatusExpired, who: bySweeper, note: expiryNote,
				where: bson.D{{Key: "reservationExpiresAt", Value: bson.D{{Key: "$lte", Value: now}}}},
			}, nil, nil)
			var se *StatusError
			switch {
			case errors.As(err, &se), errors.Is(err, ErrNotFound):
				continue // accepted, cancelled or expired elsewhere meanwhile
			case err != nil:
				s.log.Error("order: expiry failed", zap.String("orderId", d.ID.Hex()), zap.Error(err))
				continue
			}
			expired++
			moved++
			s.notifyCustomer(ctx, notification.OrderExpired, o, "")
		}
		if len(due) < sweepBatch || moved == 0 {
			break
		}
	}
	return expired, nil
}

// Sweeper runs ExpireDue every SweepInterval until stopped.
type Sweeper struct {
	svc      *Service
	interval time.Duration
	log      *zap.Logger

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewSweeper creates a stopped sweeper.
func NewSweeper(svc *Service, log *zap.Logger) *Sweeper {
	if log == nil {
		log = zap.NewNop()
	}
	return &Sweeper{svc: svc, interval: SweepInterval, log: log}
}

// Start runs the sweeper in the background (a no-op if it is running).
func (w *Sweeper) Start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel, w.done = cancel, make(chan struct{})
	go w.run(ctx, w.done)
}

func (w *Sweeper) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		w.sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *Sweeper) sweep(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			w.log.Error("order: expiry sweep panicked", zap.Any("panic", r))
		}
	}()
	n, err := w.svc.ExpireDue(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		w.log.Error("order: expiry sweep failed", zap.Error(err))
	}
	if n > 0 {
		w.log.Info("order: expired stale orders", zap.Int("count", n))
	}
}

// Stop stops the sweeper and waits for a running sweep to finish or for
// ctx to end.
func (w *Sweeper) Stop(ctx context.Context) {
	w.mu.Lock()
	cancel, done := w.cancel, w.done
	w.cancel, w.done = nil, nil
	w.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
