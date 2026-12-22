package admin

import (
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
)

func TestMonthStartUsesIndianTime(t *testing.T) {
	// 2026-11-30 19:00 UTC is already 1 December in India.
	got := MonthStart(time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC))
	want := time.Date(2026, 11, 30, 18, 30, 0, 0, time.UTC) // 2026-12-01 00:00 IST
	if !got.Equal(want) {
		t.Errorf("MonthStart = %v, want %v", got, want)
	}
	got = MonthStart(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	if !got.Equal(want) {
		t.Errorf("mid-month MonthStart = %v, want %v", got, want)
	}
}

func TestDescribe(t *testing.T) {
	tests := []struct {
		action  string
		summary bson.M
		want    string
	}{
		{audit.ActionShopSuspended, bson.M{"reason": "Unpaid renewal"}, "Shop suspended: Unpaid renewal"},
		{audit.ActionShopCreated, bson.M{"name": "Sharma Kirana"}, "Shop created: Sharma Kirana"},
		{audit.ActionShopUpdated, bson.M{"changed": bson.A{"name", "validTo"}}, "Shop details updated (name, validTo)"},
		{audit.ActionInvitationAccepted, bson.M{"role": "owner"}, "Invitation accepted (owner)"},
		{audit.ActionShopActivated, nil, "Shop reactivated"},
		{"something.new", nil, "something.new"},
	}
	for _, tt := range tests {
		if got := Describe(tt.action, tt.summary); got != tt.want {
			t.Errorf("Describe(%s) = %q, want %q", tt.action, got, tt.want)
		}
	}
}

func TestPlainDetails(t *testing.T) {
	id := bson.NewObjectID()
	got := plainDetails(bson.M{"after": bson.D{{Key: "grant", Value: bson.A{"bill.discount"}}}, "id": id})
	after, ok := got["after"].(map[string]any)
	if !ok || got["id"] != id.Hex() {
		t.Fatalf("got %#v", got)
	}
	if l, ok := after["grant"].([]any); !ok || l[0] != "bill.discount" {
		t.Errorf("grant = %#v", after["grant"])
	}
}
