package audit

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/reqctx"
)

type fakeStore struct {
	entries []Entry
	err     error
}

func (f *fakeStore) Insert(_ context.Context, e Entry) error {
	if f.err != nil {
		return f.err
	}
	f.entries = append(f.entries, e)
	return nil
}

func TestRecordFillsMetadata(t *testing.T) {
	store := &fakeStore{}
	svc := NewService(store, zap.NewNop())
	fixed := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixed }

	ctx := reqctx.With(context.Background(), reqctx.Meta{RequestID: "req-1", IP: "203.0.113.5"})
	uid := bson.NewObjectID()
	if err := svc.Record(ctx, Entry{Action: ActionPasswordReset, Actor: &Actor{UserID: uid}}); err != nil {
		t.Fatal(err)
	}

	if len(store.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(store.entries))
	}
	e := store.entries[0]
	if e.ID.IsZero() || !e.CreatedAt.Equal(fixed) || e.RequestID != "req-1" || e.IP != "203.0.113.5" {
		t.Errorf("metadata not filled: %+v", e)
	}
}

func TestRecordReturnsStoreError(t *testing.T) {
	svc := NewService(&fakeStore{err: errors.New("down")}, zap.NewNop())
	if err := svc.Record(context.Background(), Entry{Action: ActionLoginLocked}); err == nil {
		t.Fatal("expected an error")
	}
}
