package shop

import (
	"testing"
	"time"
)

func TestEvaluate(t *testing.T) {
	today := "2026-12-21"
	tests := []struct {
		name       string
		shop       Shop
		wantAccess Access
		wantValid  bool
	}{
		{"active, no dates", Shop{Status: StatusActive}, AccessOK, true},
		{"active, inside window", Shop{Status: StatusActive, ValidFrom: "2026-01-01", ValidTo: "2027-01-01"}, AccessOK, true},
		{"validFrom is today", Shop{Status: StatusActive, ValidFrom: today}, AccessOK, true},
		{"validTo is today (inclusive)", Shop{Status: StatusActive, ValidTo: today}, AccessOK, true},
		{"expired yesterday", Shop{Status: StatusActive, ValidTo: "2026-12-20"}, AccessExpired, false},
		{"starts tomorrow", Shop{Status: StatusActive, ValidFrom: "2026-12-22"}, AccessInactive, false},
		{"pending setup is usable", Shop{Status: StatusPendingSetup}, AccessOK, true},
		{"suspended", Shop{Status: StatusSuspended, ValidTo: "2027-01-01"}, AccessInactive, true},
		{"suspended and expired reports inactive", Shop{Status: StatusSuspended, ValidTo: "2026-01-01"}, AccessInactive, false},
		{"unknown status", Shop{Status: "closed"}, AccessInactive, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(tt.shop, today)
			if got.Access != tt.wantAccess || got.Valid != tt.wantValid {
				t.Errorf("Evaluate = access %q valid %v; want %q %v", got.Access, got.Valid, tt.wantAccess, tt.wantValid)
			}
		})
	}
}

func TestTodayUsesIndianTime(t *testing.T) {
	// 2026-12-20 20:00 UTC is 2026-12-21 01:30 in India.
	if got := Today(time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)); got != "2026-12-21" {
		t.Errorf("Today = %q, want 2026-12-21", got)
	}
}

func TestTodayAtISTMidnight(t *testing.T) {
	// India is UTC+5:30: the IST day changes at 18:30 UTC.
	before := time.Date(2026, 12, 21, 18, 29, 59, 0, time.UTC)
	after := time.Date(2026, 12, 21, 18, 30, 0, 0, time.UTC)
	if Today(before) != "2026-12-21" || Today(after) != "2026-12-22" {
		t.Fatalf("Today(before)=%s Today(after)=%s", Today(before), Today(after))
	}
	// A shop valid to 2026-12-21 is still usable at 23:59 IST and expired one second later.
	s := Shop{Status: StatusActive, ValidFrom: "2026-01-01", ValidTo: "2026-12-21"}
	if got := Evaluate(s, Today(before)); got.Access != AccessOK || IsExpired(s, Today(before)) {
		t.Errorf("last valid second: %+v", got)
	}
	if got := Evaluate(s, Today(after)); got.Access != AccessExpired || !IsExpired(s, Today(after)) {
		t.Errorf("first expired second: %+v", got)
	}
	// validFrom starts at 00:00 IST.
	f := Shop{Status: StatusActive, ValidFrom: "2026-12-22", ValidTo: "2027-12-22"}
	if Evaluate(f, Today(before)).Access != AccessInactive || Evaluate(f, Today(after)).Access != AccessOK {
		t.Error("validFrom boundary wrong")
	}
}

func TestViewFlags(t *testing.T) {
	today := "2026-12-21"
	tests := []struct {
		name                string
		shop                Shop
		expired, accessible bool
	}{
		{"active in window", Shop{Status: StatusActive, ValidFrom: "2026-01-01", ValidTo: "2027-01-01"}, false, true},
		{"expired", Shop{Status: StatusActive, ValidFrom: "2026-01-01", ValidTo: "2026-12-20"}, true, false},
		{"suspended", Shop{Status: StatusSuspended, ValidFrom: "2026-01-01", ValidTo: "2027-01-01"}, false, false},
		{"not started", Shop{Status: StatusActive, ValidFrom: "2026-12-22", ValidTo: "2027-01-01"}, false, false},
	}
	for _, tt := range tests {
		v := ToView(tt.shop, OwnerState{}, today)
		if v.IsExpired != tt.expired || v.IsAccessible != tt.accessible {
			t.Errorf("%s: isExpired=%v isAccessible=%v", tt.name, v.IsExpired, v.IsAccessible)
		}
		if v.Owner.InvitationStatus != InvitationExpired {
			t.Errorf("%s: missing owner state should read expired, got %s", tt.name, v.Owner.InvitationStatus)
		}
	}
	legacy := ToView(Shop{Status: StatusPendingSetup}, OwnerState{InvitationStatus: InvitationPending}, today)
	if legacy.Status != StatusActive || legacy.Settings.Invoice.Prefix != "INV" || legacy.Owner.InvitationStatus != InvitationPending {
		t.Errorf("legacy view = %+v", legacy)
	}
}
