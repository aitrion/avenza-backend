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
| `shop.settings.payment` | Change accepted payment modes, UPI ID, bank details and the payment QR image (M2 addendum) | ✅ | ❌ |
| `staff.view` | List employees | ✅ | ❌ |
| `staff.manage` | Invite, change permissions, deactivate employees | ✅ | ❌ |
| `catalog.view` | View categories and products | ✅ | ✅ |
| `catalog.manage` | Create, edit and deactivate categories and products | ✅ | ❌ |
| `catalog.cost.view` | See purchase prices, margins and stock value (`purchasePricePaise` and `stockValuePaise` are null without it) | ✅ | ❌ |
| `catalog.price.update` | Change a product's selling price, MRP, purchase price or GST rate (M3; not an employee toggle) | ✅ | ❌ |
| `inventory.view` | View stock levels and movements | ✅ | ✅ |
| `inventory.stock_in` | Record received stock | ✅ | ❌ |
| `inventory.adjust` | Damage, expiry and count adjustments | ✅ | ❌ |
| `bill.create` | Create bills | ✅ | ✅ |
| `bill.view_own` | View bills the caller created | ✅ | ✅ |
| `bill.view_all` | View every bill of the shop; set a bill date other than today (never in the future) | ✅ | ❌ |
| `bill.discount` | Apply a bill discount or change an item's unit price on a bill (an employee toggle, off by default) | ✅ | ❌ |
| `bill.cancel` | Cancel a bill (reverses stock and Khata) | ✅ | ❌ |
| `customer.view` | Search and view shop customers | ✅ | ✅ |
| `customer.create` | Add a shop customer (on by default; the owner can revoke it per employee) | ✅ | ✅ |
| `customer.manage` | Edit shop customers | ✅ | ❌ |
| `khata.view` | View Khata balances and entries | ✅ | ✅ |
| `khata.manage` | Record manual debits (credit sales) and payments, and reverse them | ✅ | ❌ |
| `order.view` | View the online order queue (employee toggle, off by default) | ✅ | ❌ |
| `order.manage` | Accept, reject, prepare, mark ready, cancel and complete orders, confirm UPI / bank payments or mark them not received (employee toggle, off by default) | ✅ | ❌ |
| `report.view` | Sales, product, employee, payment, inventory and Khata reports, and the owner dashboard | ✅ | ❌ |
| `audit.view` | The shop's audit log | ✅ | ❌ |

## Employee permission toggles (M2)

The owner customises an employee only through the toggles returned by `GET /shops/{shopId}/employees/permission-options`. An override for any other permission is rejected with `400 validation_failed`, so no employee can be given `staff.manage`, a settings permission or any other owner-only permission. This closes the escalation path in hard rule 6 by construction.

| Toggle key | Label | On by default |
|---|---|:-:|
| `customer.create` | Add customers | ✅ (an off toggle is stored as a `revoke`) |
| `bill.discount` | Give discounts | ❌ (an on toggle is stored as a `grant`) |
| `order.view` | View online orders | ❌ (M6; an on toggle is stored as a `grant`) |
| `order.manage` | Manage online orders | ❌ (M6; an on toggle is stored as a `grant`) |

A toggle set to its default is stored as no override. A key may not appear in both `grant` and `revoke`.

Staff rules enforced by `internal/staff`:

- Owner memberships cannot be edited, disabled or enabled through the employees endpoints (`403 forbidden`), so the last-owner rule (hard rule 5) cannot be broken from there. Owners are created only by the platform onboarding invite.
- A member cannot edit, disable or enable their own membership (`403 forbidden`).
- An email that already has a membership in the shop (invited, active or disabled) cannot be invited again (`409 email_taken`).
- Disabling an invited employee also revokes their pending invitation links.

## Shop-scoped routes (M2)

| Route | Permission |
|---|---|
| `GET /shops/{shopId}` | `shop.view` |
| `PATCH /shops/{shopId}` | `shop.update` |
| `PATCH /shops/{shopId}/settings/tax` | `shop.settings.tax` |
| `PATCH /shops/{shopId}/settings/invoice` | `shop.settings.invoice` |
| `PATCH /shops/{shopId}/settings/marketplace` | `shop.update` |
| `PATCH /shops/{shopId}/settings/payment` | `shop.settings.payment` |
| `GET /shops/{shopId}/settings/payment/qr` | `shop.view` |
| `PUT`, `DELETE /shops/{shopId}/settings/payment/qr` | `shop.settings.payment` |
| `GET /shops/{shopId}/employees`, `GET .../employees/permission-options` | `staff.view` |
| `POST /shops/{shopId}/employees`, `PATCH .../employees/{membershipId}`, `POST .../{membershipId}/disable`, `.../enable`, `.../resend-invite` | `staff.manage` |
| `GET /marketplace/shops/{shopId}/payment-qr` | public; 404 unless the platform marketplace is on and the shop is visible, active, within its validity dates and has a QR image |

## Shop-scoped routes (M3)

| Route | Permission |
|---|---|
| `GET /shops/{shopId}/categories` | `catalog.view` |
| `POST /shops/{shopId}/categories`, `PATCH .../categories/{categoryId}` | `catalog.manage` |
| `GET /shops/{shopId}/products`, `GET .../products/lookup`, `GET .../products/{productId}` | `catalog.view` |
| `POST /shops/{shopId}/products`, `POST .../products/{productId}/deactivate`, `.../activate` | `catalog.manage` |
| `PATCH /shops/{shopId}/products/{productId}` | `catalog.manage`, plus `catalog.price.update` to change `sellingPricePaise`, `mrpPaise`, `purchasePricePaise` or `taxRateBps` (`403 forbidden` otherwise; resending an unchanged value is allowed). Sending `purchasePricePaise` also needs `catalog.cost.view`. |
| `POST /shops/{shopId}/products/{productId}/stock-in` | `inventory.stock_in` |
| `POST /shops/{shopId}/products/{productId}/adjust` | `inventory.adjust` |
| `GET /shops/{shopId}/stock-movements`, `GET .../inventory/summary`, `GET .../inventory/low-stock` | `inventory.view` |

Creating a product needs only `catalog.manage` (its prices are part of creating it). Purchase prices are redacted in every product response, list and summary for callers without `catalog.cost.view`. `catalog.price.update` is part of the owner's defaults, so existing owner memberships have it with no migration (effective permissions are computed per request).

## Shop-scoped routes (M4)

| Route | Permission |
|---|---|
| `GET /shops/{shopId}/customers`, `GET .../customers/lookup`, `GET .../customers/{customerId}` | `customer.view` |
| `POST /shops/{shopId}/customers` | `customer.create` |
| `PATCH /shops/{shopId}/customers/{customerId}` | `customer.manage` |
| `GET /shops/{shopId}/customers/{customerId}/bills` | `customer.view`; without `bill.view_all` only bills the caller created are listed |
| `POST /shops/{shopId}/bills/preview`, `POST /shops/{shopId}/bills` | `bill.create`; plus `bill.discount` for a discount or a unit price different from the selling price, and `bill.view_all` for a `billDate` other than today (`403 forbidden` otherwise). A walk-in customer with a phone becomes a shop customer only when the caller has `customer.create`. |
| `GET /shops/{shopId}/bills`, `GET .../bills/{billId}` | `bill.view_own` or `bill.view_all`. Without `bill.view_all` the list is forced to `createdBy = caller` (whatever `createdBy` the client sends) and another member's bill is `404`. |
| `POST /shops/{shopId}/bills/{billId}/cancel` | `bill.cancel` |
| `GET /shops/{shopId}/khata`, `GET .../khata/summary`, `GET .../customers/{customerId}/khata` | `khata.view` |
| `POST /shops/{shopId}/customers/{customerId}/khata/debits`, `.../khata/payments`, `POST /shops/{shopId}/khata/entries/{entryId}/reverse` | `khata.manage` |

So with the defaults an employee can bill (at list prices, today, walk-in customers created), see their own bills, look up and add customers and read the khata, but cannot cancel bills, give discounts, edit customers or write the khata. The bill-view check is a route middleware that accepts either permission; the "own bills only" rule is enforced in the billing service, not by the client.

## Shop-scoped routes (M5)

| Route | Permission |
|---|---|
| `GET /shops/{shopId}/dashboard` | `report.view` |
| `GET /shops/{shopId}/dashboard/me` | `bill.create`; only bills the caller created |
| `GET /shops/{shopId}/reports/sales`, `.../products`, `.../employees`, `.../payments`, `.../tax`, `.../inventory`, `.../khata` (JSON or `?format=csv`) | `report.view`; cost, profit, purchase price and stock value are `null` without `catalog.cost.view` |

`report.view` is owner-only: it is not in the employee toggles, so `permission-options` can never grant it. Employees use `/dashboard/me` and see no reports.

## Shop-scoped routes (M6)

| Route | Permission |
|---|---|
| `GET /shops/{shopId}/orders`, `GET .../orders/{orderId}` | `order.view` |
| `POST /shops/{shopId}/orders/{orderId}/accept`, `/preparing`, `/ready`, `/reject`, `/cancel`, `/confirm-payment`, `/payment-not-received`, `/complete` | `order.manage` |

Completing an order creates its bill and, when needed, a shop customer linked to the ordering account, **regardless of the caller's `customer.create` or `bill.create`** (M6 clarification): `order.manage` is the permission for the whole completion. Another shop's order is `404` (orders are loaded by `{_id, shopId}` with the tenant's shop).

## Customer and public routes (M6)

| Route | Rule |
|---|---|
| `GET /marketplace/shops`, `GET /marketplace/shops/{shopIdOrSlug}`, `GET /marketplace/shops/{shopId}/products`, `GET /marketplace/products/search`, `GET /marketplace/categories` | Public, rate-limited per IP (120 a minute across them). Only marketplace shops (platform switch on, shop accessible, `marketplace.visible`) and `active` + `marketplaceVisible` products. Never exact stock, purchase prices or bank details. |
| `GET /marketplace/shops/{shopId}/payment-options` | Any signed-in user. Only modes enabled and filled in; bank details only here. |
| `GET /me/bills`, `GET /me/bills/{billId}`, `GET /me/khata`, `GET /me/khata/{shopId}` | Signed in with a verified email (`403 email_not_verified`). Only bills and khata of shop customers linked to the caller (`shop_customers.userId`); anything else is `404`. Read-only. |
| `POST /orders/preview`, `POST /orders`, `GET /orders`, `GET /orders/{orderId}`, `POST /orders/{orderId}/payment-reference`, `POST /orders/{orderId}/cancel` | Signed in with a verified email. Orders are loaded by `{_id, customer.userId}`: another customer's order is `404`. Shop staff may order as customers, but never at a shop where they hold a non-disabled membership (`403 cannot_order_own_shop`). |

## Platform (Super Admin)

Every `/admin/*` route requires `platformRole == "super_admin"` (`RequirePlatformRole("super_admin")`); any other signed-in user gets `403 forbidden`. Finer platform permissions are not needed while there is one platform role. Every Super Admin write is audited.

Implemented in M2: `GET /admin/dashboard`; `GET`, `POST /admin/shops`; `GET`, `PATCH /admin/shops/{shopId}`; `POST /admin/shops/{shopId}/suspend`, `/activate`, `/resend-invite`; `GET /admin/customers`, `GET /admin/customers/{userId}`; `GET`, `PATCH /admin/settings`; `GET /admin/audit-logs`.

The Super Admin does not get shop-scoped access by being Super Admin: `/shops/{shopId}/*` still requires a membership.

## Customer rules (implicit)

| Action | Rule |
|---|---|
| Browse the marketplace | Public. Only shops that are active, within their validity dates and visible are shown. |
| Place an order | Authenticated with a verified email. One shop per order. |
| View orders, bills and Khata | Only the caller's own: orders where `customer.userId` is the caller; bills and Khata through shop customers linked to the caller's account. Verified email required. |
| Profile | Own `users` document only. |

## Hard rules

1. **Backend enforcement only.** Every protected route declares its permission (`x-permission` in the OpenAPI spec). Hiding a control in the UI is never the security boundary.
2. **Tenant first, then permission.** `TenantContext` checks for an active membership in `{shopId}`, then the shop's status and validity dates. Only then is the permission checked.
3. **No membership means 404** for that shop. A missing permission within the caller's own shop gives `403 forbidden`.
4. **Suspended or out-of-validity shops:** staff get `403 shop_inactive` (suspended, or before `validFrom`) or `403 shop_expired` (after `validTo`) on every shop-scoped endpoint. The shop is hidden from the marketplace.
5. **Owner protection.** A shop always has at least one active owner. The last owner cannot be removed or demoted.
6. **No privilege escalation.** A user with `staff.manage` cannot grant permissions they do not hold, and cannot change their own permissions.
7. **Disabled users or memberships** fail on their next shop-scoped request. Existing access tokens expire within 15 minutes, and refresh fails immediately.
8. **Audited:** staff invitations, permission changes, staff deactivation and reactivation, payment detail changes, product price changes, product deactivation and activation, stock-in, stock adjustments, bill cancellations, Khata payments, manual debits and reversals, tax and invoice setting changes, shop status and validity changes, and all Super Admin actions on shops and users.
9. **Super Admin support access** to a shop's private data, if ever needed, goes through an explicit, time-limited, audited grant. It is not a default bypass.

## Required tests

- Each role × each permission: allowed and denied.
- Cross-shop: an owner of Shop A gets 404 on every Shop B endpoint, including with valid Shop B IDs.
- Overrides: a grant adds a permission, and a revoke removes a default one.
- Deactivated membership, suspended shop and expired shop: the next request is refused.
- Escalation: an employee granted `staff.manage` cannot grant `shop.settings.tax`.
