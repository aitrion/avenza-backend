# AVENZA — Role & Permission Matrix

> **Status: proposal.** The defaults for Manager and Cashier (who can discount, cancel bills, adjust stock or add customers) are open decision #4 in the product plan. Confirm before the identity and permissions phase.

## Model

Authorisation has two separate scopes:

1. **Platform scope:** `users.platformRole`. Only `super_admin` exists today.
2. **Shop scope:** a `memberships` document per user per shop, with a `role` and optional `permissionOverrides`.

**Effective shop permissions** = the role's default permissions + `grant` − `revoke`.

- Permissions are fine-grained strings (`resource.action`). Code checks **permissions, never role names**: `RequirePermission("bill.cancel")`, not `if role == "manager"`. This lets an owner customise a single employee without new roles.
- Roles are fixed templates defined in code for the MVP. Custom shop-defined roles can be added later without changing the checks.
- Permissions are resolved on the server for each request from the membership. The JWT carries identity only.
- A customer is any authenticated user acting on their **own** data (`/me`, `/orders`). No membership is needed.

## Roles

| Role | Scope | Summary |
|---|---|---|
| Super Admin | platform | Runs the platform: shops, plans, users, platform audit and reports. **No routine access to shops' private business data** (bills, customers, stock). |
| Owner | one shop | Full control of their own shop, including staff, tax and invoice settings, and ownership transfer. |
| Manager | one shop | Day-to-day operations and oversight. No staff management or tax settings unless granted. |
| Cashier | one shop | POS billing and the lookups needed for it. |
| Customer | own data | Marketplace, cart, own orders, own profile. |

## Shop permissions

| Permission | Description | Owner | Manager | Cashier |
|---|---|:-:|:-:|:-:|
| `shop.view` | View shop profile and settings | ✅ | ✅ | ✅ |
| `shop.update` | Edit profile, hours, marketplace visibility | ✅ | ❌ | ❌ |
| `shop.settings.tax` | Change GST and tax configuration | ✅ | ❌ | ❌ |
| `shop.settings.invoice` | Change invoice prefix, format, sequence | ✅ | ❌ | ❌ |
| `staff.view` | List staff and roles | ✅ | ✅ | ❌ |
| `staff.manage` | Invite, change role, grant/revoke permissions, deactivate | ✅ | ❌ | ❌ |
| `catalog.view` | View categories and products | ✅ | ✅ | ✅ |
| `catalog.manage` | Create, edit, archive categories and products | ✅ | ✅ | ❌ |
| `catalog.price.update` | Change selling price and tax category | ✅ | ✅ | ❌ |
| `catalog.cost.view` | See cost price and margins | ✅ | ✅ | ❌ |
| `inventory.view` | View stock levels and ledger | ✅ | ✅ | ✅ |
| `inventory.stock_in` | Record received stock | ✅ | ✅ | ❌ |
| `inventory.adjust` | Damage, expiry and count adjustments | ✅ | ✅ | ❌ |
| `bill.create` | Create POS bills | ✅ | ✅ | ✅ |
| `bill.view` | View bills and invoices | ✅ | ✅ | ✅ (own shift; see note) |
| `bill.discount` | Apply line or bill discounts | ✅ | ✅ | ❌ |
| `bill.cancel` | Cancel a bill (reverses stock) | ✅ | ✅ | ❌ |
| `bill.return` | Record a return or credit note | ✅ | ✅ | ❌ |
| `customer.view` | Search and view shop customers | ✅ | ✅ | ✅ |
| `customer.manage` | Add and edit shop customers | ✅ | ✅ | ✅ |
| `order.view` | View the pickup order queue | ✅ | ✅ | ✅ |
| `order.manage` | Accept, reject, mark ready, mark collected | ✅ | ✅ | ❌ |
| `report.sales.view` | Sales, payment and tax reports | ✅ | ✅ | ❌ |
| `report.inventory.view` | Stock and adjustment reports | ✅ | ✅ | ❌ |
| `audit.view` | Shop audit log | ✅ | ❌ | ❌ |
| `subscription.view` | View the shop's plan and limits | ✅ | ❌ | ❌ |

Note on cashier `bill.view`: whether cashiers see all bills or only their own is part of decision #4.

## Platform permissions (Super Admin)

| Permission | Description |
|---|---|
| `platform.shops.manage` | Create and onboard shops, invite the initial owner, edit shop records |
| `platform.shops.status` | Activate, suspend, reactivate (reason required, audited) |
| `platform.users.manage` | Find users, view role and status, disable and enable, start a password reset (no access to passwords) |
| `platform.plans.manage` | Define plans, limits and features; assign plans to shops |
| `platform.reports.view` | Platform aggregates (shop counts, order volumes), no individual shop customer data |
| `platform.audit.view` | Platform audit log |
| `platform.settings.manage` | Platform categories, business types, banners |

## Customer permissions (implicit)

| Action | Rule |
|---|---|
| Browse the marketplace | Public. Only `active` shops with `marketplace.visible` and `active` products are shown. |
| Place an order | Authenticated with a verified email. One shop per order. |
| View or cancel an order | Only orders where `customerUserId` is the caller. Cancel only in the allowed states. |
| Profile | Own `users` and `customers` documents only. |

## Hard rules

1. **Backend enforcement only.** Every protected route declares its permission. The frontend may hide controls, but that is never the security boundary.
2. **Tenant first, then permission.** The tenant middleware checks that the caller has an active membership in `{shopId}` and that the shop isn't suspended. Only then is the permission checked.
3. **No membership means 404** for that shop's resources. Missing permission within the caller's own shop gives 403.
4. **Owner protection.** A shop always has at least one active owner. Owners can't remove or demote the last owner, and ownership transfer is an explicit audited action.
5. **No privilege escalation.** Staff with `staff.manage` can't grant permissions they don't hold, and can't change their own role.
6. **Suspended shops** are read-only for staff and hidden from the marketplace. No billing or order actions are allowed.
7. **Disabled users or memberships** fail on their next request. Existing access tokens expire within 15 minutes, and refresh fails immediately.
8. **Audited:** role and permission changes, staff deactivation, stock adjustments, bill cancellations and returns, price changes, tax and invoice setting changes, shop status changes, and all Super Admin actions on users and shops.
9. **Super Admin support access** to a shop's private data, if ever needed, goes through an explicit, time-limited, audited support grant. It is not a default bypass.

## Required tests (identity and permissions phase)

- Each role × each permission: allowed and denied.
- Cross-shop: an owner of Shop A gets 404 on every Shop B endpoint, including with valid Shop B IDs.
- Overrides: a grant adds a permission, and a revoke removes a default one.
- Deactivated membership: the next request is refused.
- Escalation: a manager with `staff.manage` granted can't grant `shop.settings.tax`.
