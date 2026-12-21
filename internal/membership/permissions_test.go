package membership

import (
	"slices"
	"testing"
)

func TestDefaultsMatchDecisionD2(t *testing.T) {
	want := []string{
		"bill.create", "bill.view_own", "catalog.view", "customer.create",
		"customer.view", "inventory.view", "khata.view", "shop.view",
	}
	if got := DefaultPermissions(RoleEmployee); !slices.Equal(got, want) {
		t.Errorf("employee defaults = %v\nwant %v", got, want)
	}
	if got := DefaultPermissions(RoleOwner); !slices.Equal(got, AllPermissions) {
		t.Errorf("owner defaults = %v, want every permission", got)
	}
	if DefaultPermissions("cashier") != nil {
		t.Error("unknown role has permissions")
	}
	// Employees must never hold these by default (V1 plan, section 3).
	for _, p := range []string{PermShopUpdate, PermShopSettingsTax, PermStaffManage, PermInventoryAdjust, PermInventoryStockIn, PermCatalogManage, PermKhataManage, PermBillCancel, PermBillViewAll, PermReportView} {
		if slices.Contains(DefaultPermissions(RoleEmployee), p) {
			t.Errorf("employee has %s by default", p)
		}
	}
}

func TestDefaultPermissionsReturnsCopy(t *testing.T) {
	d := DefaultPermissions(RoleOwner)
	d[0] = "mutated"
	if AllPermissions[0] == "mutated" {
		t.Fatal("DefaultPermissions exposes the shared slice")
	}
}

func TestEffective(t *testing.T) {
	tests := []struct {
		name      string
		role      Role
		overrides Overrides
		mustHave  []string
		mustLack  []string
	}{
		{"employee defaults", RoleEmployee, Overrides{}, []string{PermBillCreate, PermKhataView}, []string{PermKhataManage, PermBillViewAll}},
		{"grant adds", RoleEmployee, Overrides{Grant: []string{PermBillDiscount}}, []string{PermBillDiscount, PermBillCreate}, nil},
		{"revoke removes a default", RoleEmployee, Overrides{Revoke: []string{PermCustomerCreate}}, []string{PermCustomerView}, []string{PermCustomerCreate}},
		{"revoke wins over grant", RoleEmployee, Overrides{Grant: []string{PermOrderView}, Revoke: []string{PermOrderView}}, nil, []string{PermOrderView}},
		{"unknown grant ignored", RoleEmployee, Overrides{Grant: []string{"platform.everything"}}, nil, []string{"platform.everything"}},
		{"owner revoke", RoleOwner, Overrides{Revoke: []string{PermBillCancel}}, []string{PermStaffManage}, []string{PermBillCancel}},
		{"unknown role gets only grants", "cashier", Overrides{Grant: []string{PermShopView}}, []string{PermShopView}, []string{PermBillCreate}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Effective(tt.role, tt.overrides)
			if !slices.IsSorted(got) {
				t.Errorf("result not sorted: %v", got)
			}
			if len(slices.Compact(slices.Clone(got))) != len(got) {
				t.Errorf("duplicates in %v", got)
			}
			for _, p := range tt.mustHave {
				if !slices.Contains(got, p) {
					t.Errorf("missing %s in %v", p, got)
				}
			}
			for _, p := range tt.mustLack {
				if slices.Contains(got, p) {
					t.Errorf("unexpected %s in %v", p, got)
				}
			}
		})
	}
}

func TestOverridesValidate(t *testing.T) {
	if err := (Overrides{Grant: []string{PermBillDiscount}, Revoke: []string{PermCustomerCreate}}).Validate(); err != nil {
		t.Errorf("valid overrides rejected: %v", err)
	}
	if err := (Overrides{Grant: []string{"bill.delete"}}).Validate(); err == nil {
		t.Error("unknown permission accepted")
	}
}

func TestAllPermissionsSortedAndKnown(t *testing.T) {
	if !slices.IsSorted(AllPermissions) {
		t.Fatal("AllPermissions must be sorted for binary search")
	}
	for _, p := range AllPermissions {
		if !IsKnown(p) {
			t.Errorf("IsKnown(%q) = false", p)
		}
	}
	if IsKnown("nope") {
		t.Error("IsKnown(nope) = true")
	}
}
