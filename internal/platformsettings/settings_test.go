package platformsettings

import (
	"errors"
	"testing"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/patch"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

func ptr[T any](v T) *T { return &v }

func TestApply(t *testing.T) {
	tests := []struct {
		name      string
		p         Patch
		wantField string
		check     func(Settings) bool
	}{
		{"empty patch keeps defaults", Patch{}, "", func(s Settings) bool { return s == Defaults() }},
		{"validity in range", Patch{DefaultValidityDays: ptr(30)}, "", func(s Settings) bool { return s.DefaultValidityDays == 30 }},
		{"validity zero", Patch{DefaultValidityDays: ptr(0)}, "defaultValidityDays", nil},
		{"validity too long", Patch{DefaultValidityDays: ptr(4000)}, "defaultValidityDays", nil},
		{"blank name", Patch{PlatformName: ptr("  ")}, "platformName", nil},
		{"bad email", Patch{SupportEmail: patch.Of("nope")}, "supportEmail", nil},
		{"email normalised", Patch{SupportEmail: patch.Of(" Help@Avenza.Example ")}, "", func(s Settings) bool { return s.SupportEmail == "help@avenza.example" }},
		{"phone normalised", Patch{SupportPhone: patch.Of("9876543210")}, "", func(s Settings) bool { return s.SupportPhone == "+919876543210" }},
		{"null clears phone", Patch{SupportPhone: patch.Null[string]()}, "", func(s Settings) bool { return s.SupportPhone == "" }},
		{"marketplace off", Patch{MarketplaceEnabled: ptr(false)}, "", func(s Settings) bool { return !s.MarketplaceEnabled }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, err := apply(Defaults(), tt.p)
			if tt.wantField != "" {
				var verr *validation.Error
				if !errors.As(err, &verr) || verr.Fields[0].Field != tt.wantField {
					t.Fatalf("err = %v, want field %s", err, tt.wantField)
				}
				return
			}
			if err != nil || !tt.check(got) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
