package staff

import (
	"errors"
	"slices"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
)

func TestValidateOverrides(t *testing.T) {
	tests := []struct {
		name       string
		in         membership.Overrides
		wantGrant  []string
		wantRevoke []string
		wantField  string
	}{
		{"empty", membership.Overrides{}, []string{}, []string{}, ""},
		{"grant discount", membership.Overrides{Grant: []string{"bill.discount"}}, []string{"bill.discount"}, []string{}, ""},
		{"revoke customer.create", membership.Overrides{Revoke: []string{"customer.create"}}, []string{}, []string{"customer.create"}, ""},
		{"no-ops dropped", membership.Overrides{Grant: []string{"customer.create"}, Revoke: []string{"bill.discount"}}, []string{}, []string{}, ""},
		{"duplicates dropped", membership.Overrides{Grant: []string{"bill.discount", "bill.discount"}}, []string{"bill.discount"}, []string{}, ""},
		{"escalation rejected", membership.Overrides{Grant: []string{"staff.manage"}}, nil, nil, "overrides.grant"},
		{"tax setting rejected", membership.Overrides{Grant: []string{"shop.settings.tax"}}, nil, nil, "overrides.grant"},
		{"unknown rejected", membership.Overrides{Revoke: []string{"everything"}}, nil, nil, "overrides.revoke"},
		{"non-toggle revoke rejected", membership.Overrides{Revoke: []string{"bill.create"}}, nil, nil, "overrides.revoke"},
		{"both lists", membership.Overrides{Grant: []string{"bill.discount"}, Revoke: []string{"bill.discount"}}, nil, nil, "overrides"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ValidateOverrides(tt.in)
			if tt.wantField != "" {
				var verr *validation.Error
				if !errors.As(err, &verr) || verr.Fields[0].Field != tt.wantField {
					t.Fatalf("err = %v, want field %s", err, tt.wantField)
				}
				return
			}
			if err != nil || !slices.Equal(got.Grant, tt.wantGrant) || !slices.Equal(got.Revoke, tt.wantRevoke) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestEffectivePermissionsFromToggles(t *testing.T) {
	o, err := ValidateOverrides(membership.Overrides{Grant: []string{"bill.discount"}, Revoke: []string{"customer.create"}})
	if err != nil {
		t.Fatal(err)
	}
	eff := membership.Effective(membership.RoleEmployee, o)
	if !slices.Contains(eff, "bill.discount") || slices.Contains(eff, "customer.create") || !slices.Contains(eff, "bill.create") {
		t.Errorf("effective = %v", eff)
	}
}

func TestInvitationStatus(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	uid := bson.NewObjectID()
	open := &invitation.Invitation{ExpiresAt: future}
	tests := []struct {
		name   string
		m      membership.Membership
		latest *invitation.Invitation
		want   shop.InvitationStatus
	}{
		{"joined", membership.Membership{UserID: uid, Status: membership.StatusActive}, nil, shop.InvitationAccepted},
		{"joined then disabled", membership.Membership{UserID: uid, Status: membership.StatusDisabled}, nil, shop.InvitationAccepted},
		{"invited with open link", membership.Membership{Status: membership.StatusInvited}, open, shop.InvitationPending},
		{"invited, link expired", membership.Membership{Status: membership.StatusInvited}, &invitation.Invitation{ExpiresAt: past}, shop.InvitationExpired},
		{"invited, link revoked", membership.Membership{Status: membership.StatusInvited}, &invitation.Invitation{ExpiresAt: future, RevokedAt: &past}, shop.InvitationExpired},
		{"invited, no link", membership.Membership{Status: membership.StatusInvited}, nil, shop.InvitationExpired},
		{"cancelled invite", membership.Membership{Status: membership.StatusDisabled}, open, shop.InvitationExpired},
	}
	for _, tt := range tests {
		if got := InvitationStatus(tt.m, tt.latest, now); got != tt.want {
			t.Errorf("%s: got %s, want %s", tt.name, got, tt.want)
		}
	}
}

func TestNormalizeOwnerContact(t *testing.T) {
	c, err := NormalizeOwnerContact("  Mohan   Sharma ", " Owner@Example.COM ", "9876543210")
	if err != nil || c.Name != "Mohan Sharma" || c.Email != "owner@example.com" || c.Phone != "+919876543210" {
		t.Fatalf("got %+v, %v", c, err)
	}
	if _, err := NormalizeOwnerContact("x", "not-an-email", ""); err == nil {
		t.Error("bad email accepted")
	}
}
