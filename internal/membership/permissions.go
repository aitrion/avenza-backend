// Package membership owns the memberships collection (user ↔ shop role and
// permissions), resolves effective permissions, and provides the tenant and
// permission middleware. See docs/ROLE_PERMISSION_MATRIX.md; the role
// defaults below must match that table exactly.
package membership

import (
	"fmt"
	"slices"
)

// Role is a shop role (decision D1).
type Role string

// Shop roles.
const (
	RoleOwner    Role = "owner"
	RoleEmployee Role = "employee"
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r == RoleOwner || r == RoleEmployee }

// Shop permissions. Code checks these, never role names. Never rename one;
// add new permissions instead (and update the matrix doc and the OpenAPI spec).
const (
	PermShopView            = "shop.view"
	PermShopUpdate          = "shop.update"
	PermShopSettingsTax     = "shop.settings.tax"
	PermShopSettingsInvoice = "shop.settings.invoice"
	PermStaffView           = "staff.view"
	PermStaffManage         = "staff.manage"
	PermCatalogView         = "catalog.view"
	PermCatalogManage       = "catalog.manage"
	PermCatalogCostView     = "catalog.cost.view"
	PermInventoryView       = "inventory.view"
	PermInventoryStockIn    = "inventory.stock_in"
	PermInventoryAdjust     = "inventory.adjust"
	PermBillCreate          = "bill.create"
	PermBillViewOwn         = "bill.view_own"
	PermBillViewAll         = "bill.view_all"
	PermBillDiscount        = "bill.discount"
	PermBillCancel          = "bill.cancel"
	PermCustomerView        = "customer.view"
	PermCustomerCreate      = "customer.create"
	PermCustomerManage      = "customer.manage"
	PermKhataView           = "khata.view"
	PermKhataManage         = "khata.manage"
	PermOrderView           = "order.view"
	PermOrderManage         = "order.manage"
	PermReportView          = "report.view"
	PermAuditView           = "audit.view"
)

// AllPermissions lists every shop permission, sorted.
var AllPermissions = sortedCopy([]string{
	PermShopView, PermShopUpdate, PermShopSettingsTax, PermShopSettingsInvoice,
	PermStaffView, PermStaffManage,
	PermCatalogView, PermCatalogManage, PermCatalogCostView,
	PermInventoryView, PermInventoryStockIn, PermInventoryAdjust,
	PermBillCreate, PermBillViewOwn, PermBillViewAll, PermBillDiscount, PermBillCancel,
	PermCustomerView, PermCustomerCreate, PermCustomerManage,
	PermKhataView, PermKhataManage,
	PermOrderView, PermOrderManage,
	PermReportView, PermAuditView,
})

// employeeDefaults is decision D2.
var employeeDefaults = sortedCopy([]string{
	PermShopView, PermCatalogView, PermInventoryView,
	PermBillCreate, PermBillViewOwn,
	PermCustomerView, PermCustomerCreate,
	PermKhataView,
})

// DefaultPermissions returns a copy of the role's default permissions.
// The owner has every shop permission.
func DefaultPermissions(r Role) []string {
	switch r {
	case RoleOwner:
		return slices.Clone(AllPermissions)
	case RoleEmployee:
		return slices.Clone(employeeDefaults)
	}
	return nil
}

// IsKnown reports whether p is a defined shop permission.
func IsKnown(p string) bool {
	_, found := slices.BinarySearch(AllPermissions, p)
	return found
}

// Overrides adjusts a role's defaults for one membership.
type Overrides struct {
	Grant  []string `bson:"grant" json:"grant"`
	Revoke []string `bson:"revoke" json:"revoke"`
}

// Validate rejects unknown permission strings (for M2's permission editor).
func (o Overrides) Validate() error {
	for _, p := range slices.Concat(o.Grant, o.Revoke) {
		if !IsKnown(p) {
			return fmt.Errorf("membership: unknown permission %q", p)
		}
	}
	return nil
}

// Effective returns the sorted effective permissions: role defaults plus
// grants, minus revokes. A revoke wins over a grant; unknown strings are ignored.
func Effective(r Role, o Overrides) []string {
	set := map[string]struct{}{}
	for _, p := range DefaultPermissions(r) {
		set[p] = struct{}{}
	}
	for _, p := range o.Grant {
		if IsKnown(p) {
			set[p] = struct{}{}
		}
	}
	for _, p := range o.Revoke {
		delete(set, p)
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}
