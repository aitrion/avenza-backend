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
