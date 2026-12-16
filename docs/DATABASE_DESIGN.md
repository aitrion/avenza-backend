# AVENZA — Database Design

MongoDB with **shared collections and shop-level tenant isolation**. Every shop-owned document carries `shopId`.

> **Status:** design only. No collections or indexes have been created yet. Each module creates its own indexes at startup when it is implemented, using idempotent `createIndexes` calls. Review this document before adding a collection.

## Conventions

| Topic | Rule |
|---|---|
| IDs | `ObjectId`, serialised to clients as 24-character hex strings |
| Field names | camelCase |
| Timestamps | `createdAt` and `updatedAt` as BSON dates in UTC |
| Money | `int64` **paise**, field suffix `Paise` (`pricePaise: 4999` means ₹49.99). Never use floats. |
| Tax rates | basis points (`taxRateBps: 1800` means 18%) |
| Quantities | `int64` in the product's base unit. Fractional units (kg, litre) are stored in milli-units, to be decided when weighed products are in scope. |
| Soft delete | products and categories are archived (`status: "archived"`), never deleted. Bills, orders, stock movements and audit logs are never deleted. |
| Strings | emails are stored lowercased and trimmed. Phone numbers are stored in E.164 (`+919876543210`). |

## Collections

### Identity and access

**`users`**: one global identity per person. The same account can be a customer, a shop employee and (rarely) a Super Admin.

```
_id, email (unique, lowercased), emailVerifiedAt?, phone?, name,
passwordHash (argon2id), platformRole: null | "super_admin",
status: "pending_verification" | "active" | "disabled",
lastLoginAt?, createdAt, updatedAt
```

**`memberships`**: links a user to a shop. This is the foundation of RBAC and tenant access.

```
_id, shopId, userId, role: "owner" | "manager" | "cashier",
permissionOverrides: { grant: [string], revoke: [string] },
status: "invited" | "active" | "disabled",
invitedBy?, joinedAt?, createdAt, updatedAt
```

**`sessions`**: refresh-token sessions (see [AUTH_DESIGN.md](AUTH_DESIGN.md)).

```
_id, userId, familyId, tokenHash (SHA-256), expiresAt, revokedAt?, replacedBy?,
client: "web" | "mobile", userAgent?, ip?, createdAt, lastUsedAt
```

**`otp_verifications`**

```
_id, purpose: "verify_email" | "reset_password", destination (email), userId?,
codeHash (HMAC-SHA256), expiresAt, attempts, maxAttempts, consumedAt?,
lastSentAt, sendCount, createdAt
```

**`invitations`**: shop admin and staff invites.

```
_id, shopId, email, role, tokenHash, invitedBy, expiresAt, acceptedAt?, revokedAt?, createdAt
```

### Shops and customers

**`shops`**

```
_id, name, slug (unique), legalName?, businessType, gstin?,
contact: { phone, email },
address: { line1, line2?, city, state, pinCode, country: "IN" },
location?: GeoJSON Point            // later, for distance-based discovery
businessHours: [{ day, open, close }],
status: "pending_setup" | "active" | "suspended" | "closed",
marketplace: { visible: bool, acceptsOrders: bool, pickupInstructions? },
settings: {
  tax: { pricesIncludeTax: bool, gstRegistered: bool, ... },
  invoice: { prefix, footerNote?, resetSequence: "financial_year" | "never" }
},
createdBy, createdAt, updatedAt
```

**`customers`**: global customer profile, 1:1 with a `users` document that shops on the marketplace.

```
_id, userId (unique), savedPinCode?, defaultName?, createdAt, updatedAt
```

**`shop_customers`**: a shop's own customer record. `userId` is **optional**, because most POS customers are walk-ins without an AVENZA account.

```
_id, shopId, userId?, name, phone?, email?, notes?,
stats: { billCount, lifetimeValuePaise, lastPurchaseAt? },
createdAt, updatedAt
```

### Catalogue and inventory

**`categories`**

```
_id, shopId, name, slug, parentId?, sortOrder, status: "active" | "archived", createdAt, updatedAt
```

**`products`**

```
_id, shopId, categoryId?, name, description?, brand?, sku, barcode?,
unit ("pcs", "kg", ...), packSize?, pricePaise, mrpPaise?, costPaise?,
taxRateBps, hsnCode?, images: [{ url, publicId }],
status: "active" | "archived", marketplaceVisible: bool, createdAt, updatedAt
```

**`inventory`**: one document per product per shop. It is written **only** by the inventory module.

```
_id, shopId, productId, available, reserved, lowStockThreshold?, updatedAt
// on hand = available + reserved
```

**`stock_movements`**: append-only ledger. The sum of movements must equal current stock.

```
_id, shopId, productId,
type: "opening" | "stock_in" | "sale" | "sale_reversal" | "order_reserve" | "order_release"
      | "order_fulfil" | "adjust_damage" | "adjust_expiry" | "adjust_count" | "return",
availableDelta, reservedDelta,
source: { type: "bill" | "order" | "adjustment", id },
reason?, actorUserId, requestId, createdAt
```

### Billing and orders

**`bills`**: line items are **embedded**, not stored in a separate `bill_items` collection (see the decision below).

```
_id, shopId, invoiceNumber (e.g. "AVZ/2026-27/000123"), invoiceSeq, financialYear,
status: "completed" | "cancelled",
customer?: { shopCustomerId?, name?, phone? }          // snapshot
items: [{ productId, name, sku, unit, quantity, unitPricePaise, discountPaise,
          taxRateBps, taxablePaise, taxPaise, totalPaise, hsnCode? }]   // immutable snapshot
totals: { subtotalPaise, discountPaise, taxPaise, roundOffPaise, grandTotalPaise },
taxBreakdown: [{ rateBps, taxablePaise, cgstPaise, sgstPaise, igstPaise }],
payment: { method: "cash" | "upi" | "card" | "other", reference? },
idempotencyKey, createdBy, cancelledBy?, cancelReason?, cancelledAt?, createdAt
```

**`counters`**: atomic per-shop sequences.

```
_id: "<shopId>:invoice:<financialYear>", seq
```

**`orders`**: line items are embedded.

```
_id, shopId, customerUserId, orderNumber,
status: "placed" | "accepted" | "rejected" | "ready" | "collected" | "cancelled" | "expired",
items: [{ productId, name, sku, unit, quantity, unitPricePaise, taxRateBps, totalPaise }],
totals: { subtotalPaise, taxPaise, grandTotalPaise },
pickup: { note?, preferredAt? }, reservationExpiresAt,
statusHistory: [{ status, at, byUserId?, reason? }],
billId?,  // set when collected and billed at the counter
idempotencyKey, createdAt, updatedAt
```

### Platform

**`plans`** and **`subscriptions`**

```
plans:         _id, code, name, limits: { products, staff, ... }, features: [string], status
subscriptions: _id, shopId, planCode, status: "trial" | "active" | "past_due" | "cancelled",
               startsAt, endsAt?, trialEndsAt?, createdAt, updatedAt
```

**`audit_logs`**: append-only.

```
_id, shopId?, actor: { userId, platformRole?, membershipRole? },
action (e.g. "membership.role_changed", "bill.cancelled", "shop.suspended"),
entity: { type, id }, summary (safe before/after of changed fields, no secrets),
requestId, ip?, createdAt
```

## Relationships

```
users 1─* memberships *─1 shops
users 1─1 customers
users 1─* sessions
shops 1─* categories 1─* products 1─1 inventory
products 1─* stock_movements *─1 (bills | orders | adjustments)
shops 1─* shop_customers *─0..1 users
shops 1─* bills, orders, audit_logs, invitations
shops 1─1 subscriptions *─1 plans
```

References are by `ObjectId`. MongoDB doesn't enforce them, so **services must validate that every referenced ID belongs to the same `shopId`** before writing. For example, a bill may only contain products from the bill's shop.

## Tenant isolation

1. Every shop-owned document has a required `shopId`.
2. `shopId` comes from the **authorised membership** that the tenant middleware resolves, never from the request body.
3. Every repository method for a shop-owned collection takes `shopId` as a parameter and includes it in **every** filter. A lookup by `_id` alone is a bug. Use `{_id, shopId}`.
4. Lookups that cross shops are not exposed to shop users. Only `marketplace` (public, active, visible data) and the platform-admin modules read across shops.
5. Every shop-scoped endpoint has a test proving that Shop A's user cannot read or modify Shop B's data, even with a valid, guessed ID.

## Indexes

Shop-scoped indexes start with `shopId`, so they serve tenant-filtered queries and later make sharding by `shopId` possible.

| Collection | Index | Purpose |
|---|---|---|
| users | `{email: 1}` unique | login and uniqueness |
| users | `{phone: 1}` unique, partial (phone exists) | phone uniqueness |
| memberships | `{userId: 1, shopId: 1}` unique | one membership per user per shop; tenant lookup |
| memberships | `{shopId: 1, status: 1}` | staff lists |
| sessions | `{tokenHash: 1}` unique | refresh lookup |
| sessions | `{userId: 1, revokedAt: 1}` | logout-all, session list |
| sessions | `{expiresAt: 1}` TTL (0s) | automatic cleanup |
| otp_verifications | `{destination: 1, purpose: 1, createdAt: -1}` | latest OTP, resend cooldown |
| otp_verifications | `{expiresAt: 1}` TTL (1 day after) | cleanup, keeping a short abuse-investigation window |
| invitations | `{tokenHash: 1}` unique; `{shopId: 1, email: 1}` | accept, duplicate prevention |
| shops | `{slug: 1}` unique | public URLs |
| shops | `{"address.pinCode": 1, status: 1, "marketplace.visible": 1}` | PIN-code discovery |
| shops | `{location: "2dsphere"}` (later) | distance-based discovery |
| customers | `{userId: 1}` unique | profile lookup |
| shop_customers | `{shopId: 1, phone: 1}` unique, partial | POS lookup by phone, no duplicates |
| shop_customers | `{shopId: 1, userId: 1}` unique, partial | link marketplace customers |
| categories | `{shopId: 1, slug: 1}` unique | |
| products | `{shopId: 1, sku: 1}` unique | SKU uniqueness per shop |
| products | `{shopId: 1, barcode: 1}` unique, partial | barcode scan |
| products | `{shopId: 1, status: 1, categoryId: 1, name: 1}` | lists and filters |
| products | text or Atlas Search on `name`, `brand` (decided in the catalogue phase) | search |
| inventory | `{shopId: 1, productId: 1}` unique | one stock record per product |
| inventory | `{shopId: 1, available: 1}` | low-stock queries |
| stock_movements | `{shopId: 1, productId: 1, createdAt: -1}` | product ledger |
| stock_movements | `{shopId: 1, "source.type": 1, "source.id": 1}` | reversal and idempotency checks |
| bills | `{shopId: 1, invoiceNumber: 1}` unique | invoice uniqueness |
| bills | `{shopId: 1, idempotencyKey: 1}` unique | safe retries |
| bills | `{shopId: 1, createdAt: -1}` | bill lists, reports |
| orders | `{shopId: 1, status: 1, createdAt: -1}` | shop order queue |
| orders | `{customerUserId: 1, createdAt: -1}` | customer order history |
| orders | `{shopId: 1, idempotencyKey: 1}` unique | safe retries |
| orders | `{status: 1, reservationExpiresAt: 1}` | expiry sweeper |
| subscriptions | `{shopId: 1}` unique | |
| audit_logs | `{shopId: 1, createdAt: -1}`; `{"actor.userId": 1, createdAt: -1}` | audit views |

## Critical constraints

### Stock can never go negative

Every stock change is a conditional atomic update:

```js
// sale: decrement only if enough is available
updateOne({ shopId, productId, available: { $gte: qty } }, { $inc: { available: -qty } })
// matchedCount == 0  →  insufficient_stock (abort transaction)

// reserve for an order
updateOne({ shopId, productId, available: { $gte: qty } }, { $inc: { available: -qty, reserved: qty } })
// release (reject / cancel / expire)
updateOne({ shopId, productId, reserved: { $gte: qty } }, { $inc: { available: qty, reserved: -qty } })
```

Two cashiers selling the last unit at the same time cannot both succeed. One update matches and the other gets `insufficient_stock`.

### Bill creation is one transaction

1. Check the idempotency key. If it was already processed, return the stored bill.
2. Load products (filtered by `shopId`) and calculate the totals on the server.
3. Conditionally decrement inventory for each item.
4. Insert the stock movements.
5. `$inc` the invoice counter (`findOneAndUpdate`, upsert, return after).
6. Insert the bill with its snapshots.
7. Write the audit log, if the action is audited.

Any failure aborts the whole transaction. The unique indexes on `idempotencyKey` and `invoiceNumber` are the final safety net.

### Order reservation is released exactly once

A state transition and its stock effect commit together. The order update is conditional on the current status (`{_id, shopId, status: "placed"}` → `"rejected"`), so a reject racing an expiry can't release stock twice.

### Snapshots are immutable

Bills and orders copy the product name, SKU, unit price, tax rate and totals at the time of sale. Later product edits never change historical documents. Cancellation is a status change plus reversal movements; the bill itself is never edited.

## Decision: embedded line items

The brief lists `bill_items` and `order_items` as collections. **Recommended: embed the items** in `bills` and `orders`.

- Items are always read and written with their parent. Embedding makes them one document and one atomic write.
- A bill's size is bounded. Even 500 lines is far below MongoDB's 16 MB document limit.
- Item-level reports (product-wise sales) use `$unwind` aggregations, served by `{shopId, createdAt}` indexes. A read-optimised `sales_lines` projection can be added if reports become slow.

## Transactions

Multi-document transactions need a replica set:

- Atlas (including M0) is a replica set, so transactions are supported.
- Local Docker Compose runs `mongo:8` as a single-node replica set (`rs0`).
- Keep transactions short, retry on `TransientTransactionError` using the driver's `WithTransaction`, and never call external services (email, push) inside one. Send those after commit.

## Open decisions (confirm before the relevant phase)

1. **Invoice numbering format and reset:** restart per financial year (common for GST) or never. The prefix is configurable per shop.
2. **Tax-inclusive or tax-exclusive prices** per shop, and the invoice types needed (tax invoice or bill of supply). This needs review by a tax professional.
3. **Fractional quantities** for weighed goods.
4. **Order reservation expiry** duration (for example, 2 hours after placement if not accepted).
5. **Audit log retention period.**
