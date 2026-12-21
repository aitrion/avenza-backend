# AVENZA — Role & Permission Matrix

> **Status: decided for V1** (decisions D1 and D2 in `avenza/V1_BUILD_SPEC.md`). Implemented in `internal/membership/permissions.go`; this table and that file must stay identical.

## Model

Authorisation has two separate scopes:

1. **Platform scope:** `users.platformRole`. Only `super_admin` exists.
2. **Shop scope:** one `memberships` document per user per shop, with a `role` (`owner` or `employee`) and optional `permissionOverrides`.

**Effective shop permissions** = the role's default permissions + `grant` − `revoke`. A revoke wins over a grant of the same permission. Unknown permission strings are ignored.

- Permissions are fine-grained strings (`resource.action`). Code checks **permissions, never role names**: `RequirePermission("bill.cancel")`, not `if role == "owner"`. An owner can customise a single employee without new roles.
- Roles are fixed templates defined in code.
- Permissions are resolved on the server for each request from the membership. The JWT carries identity only, so a change applies on the next request.
- A customer is any authenticated user acting on their **own** data (`/me`, their orders, their bills and Khata). No membership is needed.

## Roles

| Role | Scope | Summary |
|---|---|---|
| Super Admin | platform | Onboards and manages shops, validity and status, invites owners, views customers, platform settings. **No routine access to a shop's private data** (bills, customers, Khata, stock). |
| Owner | one shop | Everything in their own shop. |
| Employee | one shop | Billing and the lookups it needs, their own bills, read-only Khata. |
| Customer | own data | Marketplace, cart, own orders, own bills and Khata, own profile. |

## Shop permissions

| Permission | Description | Owner | Employee |
|---|---|:-:|:-:|
| `shop.view` | View the shop profile and settings | ✅ | ✅ |
| `shop.update` | Edit profile, address, contact, marketplace options | ✅ | ❌ |
| `shop.settings.tax` | Change GST details and tax configuration | ✅ | ❌ |
| `shop.settings.invoice` | Change invoice prefix, format and footer | ✅ | ❌ |
| `staff.view` | List employees | ✅ | ❌ |
| `staff.manage` | Invite, change permissions, deactivate employees | ✅ | ❌ |
| `catalog.view` | View categories and products | ✅ | ✅ |
| `catalog.manage` | Create, edit and deactivate categories and products, change prices | ✅ | ❌ |
| `catalog.cost.view` | See purchase prices and margins | ✅ | ❌ |
| `inventory.view` | View stock levels and movements | ✅ | ✅ |
| `inventory.stock_in` | Record received stock | ✅ | ❌ |
| `inventory.adjust` | Damage, expiry and count adjustments | ✅ | ❌ |
| `bill.create` | Create bills | ✅ | ✅ |
| `bill.view_own` | View bills the caller created | ✅ | ✅ |
| `bill.view_all` | View every bill of the shop | ✅ | ❌ |
| `bill.discount` | Apply line or bill discounts | ✅ | ❌ |
| `bill.cancel` | Cancel a bill (reverses stock and Khata) | ✅ | ❌ |
| `customer.view` | Search and view shop customers | ✅ | ✅ |
| `customer.create` | Add a shop customer (on by default; the owner can revoke it per employee) | ✅ | ✅ |
| `customer.manage` | Edit shop customers | ✅ | ❌ |
| `khata.view` | View Khata balances and entries | ✅ | ✅ |
| `khata.manage` | Record credit entries and payments | ✅ | ❌ |
| `order.view` | View the online order queue | ✅ | ❌ |
| `order.manage` | Accept, reject, prepare, mark ready, cancel and complete orders (recording the payment method at pickup or delivery) | ✅ | ❌ |
| `report.view` | Sales, product, employee, payment, inventory and Khata reports, and the owner dashboard | ✅ | ❌ |
| `audit.view` | The shop's audit log | ✅ | ❌ |

## Platform (Super Admin)

Every `/admin/*` route requires `platformRole == "super_admin"` (`RequirePlatformRole("super_admin")`). Finer platform permissions are not needed while there is one platform role. Super Admin actions on shops and users are audited.

## Customer rules (implicit)

| Action | Rule |
|---|---|
| Browse the marketplace | Public. Only shops that are active, within their validity dates and visible are shown. |
| Place an order | Authenticated with a verified email. One shop per order. |
| View orders, bills and Khata | Only the caller's own: orders where `customerUserId` is the caller; bills and Khata through shop customers linked to the caller's account. |
| Profile | Own `users` document only. |

## Hard rules

1. **Backend enforcement only.** Every protected route declares its permission (`x-permission` in the OpenAPI spec). Hiding a control in the UI is never the security boundary.
2. **Tenant first, then permission.** `TenantContext` checks for an active membership in `{shopId}`, then the shop's status and validity dates. Only then is the permission checked.
3. **No membership means 404** for that shop. A missing permission within the caller's own shop gives `403 forbidden`.
4. **Suspended or out-of-validity shops:** staff get `403 shop_inactive` (suspended, or before `validFrom`) or `403 shop_expired` (after `validTo`) on every shop-scoped endpoint. The shop is hidden from the marketplace.
5. **Owner protection.** A shop always has at least one active owner. The last owner cannot be removed or demoted.
6. **No privilege escalation.** A user with `staff.manage` cannot grant permissions they do not hold, and cannot change their own permissions.
7. **Disabled users or memberships** fail on their next shop-scoped request. Existing access tokens expire within 15 minutes, and refresh fails immediately.
8. **Audited:** permission changes, staff deactivation, stock adjustments, bill cancellations, Khata payments, tax and invoice setting changes, shop status and validity changes, and all Super Admin actions on shops and users.
9. **Super Admin support access** to a shop's private data, if ever needed, goes through an explicit, time-limited, audited grant. It is not a default bypass.

## Required tests

- Each role × each permission: allowed and denied.
- Cross-shop: an owner of Shop A gets 404 on every Shop B endpoint, including with valid Shop B IDs.
- Overrides: a grant adds a permission, and a revoke removes a default one.
- Deactivated membership, suspended shop and expired shop: the next request is refused.
- Escalation: an employee granted `staff.manage` cannot grant `shop.settings.tax`.
