# AVENZA — Database Design

MongoDB with **shared collections and shop-level tenant isolation**. Every shop-owned document carries `shopId`.

> **Status:** the identity collections (`users`, `sessions`, `otp_verifications`, `memberships`, `invitations`, `audit_logs`) are implemented (M1). `shops`, `shop_assets` and `platform_settings` are implemented (M2). `categories`, `products`, `inventory`, `stock_movements` and `counters` are implemented (M3). The rest is the V1 design. Each module creates its own indexes at startup with idempotent `createIndexes` calls. Review this document before adding a collection.

## Conventions

| Topic | Rule |
|---|---|
| IDs | `ObjectId`, serialised to clients as 24-character hex strings |
| Field names | camelCase |
| Timestamps | `createdAt` and `updatedAt` as BSON dates in UTC |
| Money | `int64` **paise**, field suffix `Paise` (`pricePaise: 4999` means ₹49.99). Never use floats. |
| Tax rates | basis points (`taxRateBps: 1800` means 18%) |
| Quantities | `int64` whole numbers of the product's unit (`pcs`, `box`, `strip`, `pack`, `dozen`, `kg`, `g`, `l`, `ml`). V1 has no fractional quantities: sell loose goods in `g` or `ml` if needed. |
| Soft delete | categories are archived (`status: "archived"`) and products deactivated (`status: "inactive"`), never deleted. Bills, orders, stock movements and audit logs are never deleted. |
| Strings | emails are stored lowercased and trimmed. Phone numbers are stored in E.164 (`+919876543210`); the API accepts a 10-digit Indian number or E.164 and normalises it. |
| Dates (no time) | stored as `YYYY-MM-DD` strings in the shop's timezone (Asia/Kolkata), for example shop validity. They compare correctly as strings. |

## Collections

### Identity and access

**`users`**: one global identity per person. The same account can be a customer, a shop employee and (rarely) a Super Admin.

```
_id, email (unique, lowercased), phone? (E.164, unique when present), name,
emailVerifiedAt?, passwordHash (argon2id), platformRole?: "super_admin",
status: "pending_verification" | "active" | "disabled",
lastLoginAt?, createdAt, updatedAt
```

`phone` is a second login identifier and links POS bills to the account (D12). It is **not verified**: see the known risk in [DEVELOPMENT_ROADMAP.md](DEVELOPMENT_ROADMAP.md).

**`memberships`**: links a user to a shop. This is the foundation of RBAC and tenant access.

```
_id, shopId, userId?, role: "owner" | "employee",
permissionOverrides: { grant: [string], revoke: [string] },
status: "invited" | "active" | "disabled",
email?, name?, phone? (E.164),               // invitee details, set when invited
invitedBy?, invitedAt?, joinedAt?, createdAt, updatedAt
```

Since M2 a membership is created **when the invitation is sent**, with `status: "invited"` and no `userId`. This lets the staff list show pending people and stores their role and overrides. Accepting the invitation sets `userId`, `status: "active"` and `joinedAt` with one conditional update (`{_id, status: "invited"}`). A membership that is disabled before it is accepted keeps no `userId`; enabling it returns it to `invited` and sends a fresh invitation. `joinedAt` is absent until the person has joined.

Both uniqueness rules are **partial** indexes: one membership per user per shop (only where `userId` is an ObjectId) and one membership per invited email per shop (only where `email` is a string). The M1 non-partial `user_shop_unique` index is dropped and recreated as partial at startup; the migration is idempotent and covered by an integration test.

**`sessions`**: refresh-token sessions (see [AUTH_DESIGN.md](AUTH_DESIGN.md)). Every rotation inserts a new document in the same family; the old one keeps its hash for reuse detection until it expires.

```
_id, userId, familyId, tokenHash (SHA-256), expiresAt, familyExpiresAt,
revokedAt?, replacedBy?, replacedAt?,
client: "web" | "mobile", userAgent?, ip?, createdAt, lastUsedAt
```

**`otp_verifications`**: one document per code sent. Only the newest code for an email and purpose is accepted. Send caps and the resend cooldown are computed from these documents.

```
_id, purpose: "verify_email" | "reset_password", destination (email), userId?,
codeHash (HMAC-SHA256 of purpose, email and code), expiresAt, attempts, maxAttempts,
consumedAt?, createdAt
```

**`invitations`**: shop owner and employee invites.

```
_id, shopId, membershipId?, email, phone?, name?, role: "owner" | "employee",
permissionOverrides?: { grant, revoke },
tokenHash (SHA-256), invitedBy, expiresAt (7 days), acceptedAt?, acceptedBy?, revokedAt?, createdAt
```

`membershipId` (M2) points at the invited membership. Accepting such an invitation activates that membership with the role and overrides stored on it, not the ones copied onto the invitation. Resending revokes the earlier invitations for the same membership. An invitation's state is derived: `accepted` when `acceptedAt` is set, `expired` when revoked or past `expiresAt`, otherwise `pending`.

### Shops and customers

**`shops`**

```
_id, name, slug (unique, stable on rename), ownerName, gstin?, businessType?,
owner: { email, phone? },                    // where the owner invitation is sent
contact: { phone?, email? },                 // public shop contact
address: { line1?, line2?, city?, district?, state?, pinCode, country: "IN" },
location?: { type: "Point", coordinates: [lng, lat] },   // GeoJSON, optional map position
validFrom: "YYYY-MM-DD", validTo: "YYYY-MM-DD",          // inclusive, Asia/Kolkata
status: "pending_setup" | "active" | "suspended",
suspendedReason?, suspendedAt?,
marketplace: { visible: bool, acceptsOrders: bool, acceptsRequests: bool /* unused in V1, kept equal to acceptsOrders */, offersDelivery: bool },
settings: {
  tax: { gstRegistered: bool, pricesIncludeTax: bool, defaultTaxRateBps: 0 | 500 | 1200 | 1800 | 2800 },
  invoice: { prefix, footerNote?, termsText?, showGstBreakup: bool },
  payment: {
    acceptCash: bool, acceptUpi: bool, acceptBankTransfer: bool,
    upiId?, upiName?, hasQrImage: bool,
    bank?: { accountName, accountNumber, ifsc, bankName, branch? }
  }
},
createdBy?, version, createdAt, updatedAt
```

Mandatory at onboarding: `name`, `ownerName`, `owner.email`, `address.pinCode` (D9). A shop is usable by its staff and visible on the marketplace only while `status` is not `suspended` and today is within `validFrom`..`validTo` (D8). Shops are never deleted, except that the onboarding call removes a shop it has just created if the owner invitation cannot be stored (compensation; there are no transactions in M2).

- **`version`** is incremented on every write. Updates replace the document only if `version` still matches (optimistic concurrency, retried up to 4 times). Documents from before M2 have no `version` and match as 0.
- **Defaults on create:** invoice prefix `INV`, `showGstBreakup: true`, `pricesIncludeTax: true`, `gstRegistered` true only when a GSTIN is given, `acceptCash: true`, marketplace off.
- **Payment settings** are shown to customers at checkout (M6). Enabling UPI needs a UPI ID or an uploaded QR image; enabling bank transfer needs complete bank details; at least one mode must stay enabled. The QR image itself lives in `shop_assets`; `hasQrImage` mirrors whether it exists. Audit entries for payment changes record only the last 4 digits of the account number and never the full UPI ID.
- `invoice.resetSequence` from the V1 design is not stored yet; numbering is decided in M4.

**`shop_customers`**: a shop's own customer record. `userId` is set when the phone matches a registered user (D12); most walk-in customers have no account.

```
_id, shopId, userId?, name, phone?, email?, address?, notes?,
stats: { billCount, lifetimeValuePaise, lastPurchaseAt? },
createdBy, createdAt, updatedAt
```

A customer's saved PIN code lives on `users` when the marketplace needs it (M6). There is no separate global `customers` collection.

**`khata_entries`**: append-only, per shop, per shop customer (D11).

```
_id, shopId, shopCustomerId, type: "debit" | "payment",
amountPaise (> 0), billId?,                  // debit from a bill due, or payment allocated to a bill
method?: "cash" | "upi" | "card" | "other",  // payments only
note?, createdBy, requestId, createdAt
```

Balance = sum(debits) − sum(payments). A payment allocated to a bill updates that bill's `payment.paidPaise` and `payment.status` in the same transaction. Entries are never edited; a mistake is corrected with an opposite entry.

### Catalogue and inventory

**`categories`**

```
_id, shopId, name, slug, parentId?, sortOrder, status: "active" | "archived", createdAt, updatedAt
```

The slug comes from the name and is made unique in the shop with a numeric suffix (`others`, `others-2`). A parent must be an active top-level category (one level of nesting). Sibling names are unique case-insensitively (checked by the service). `productCount` in the API is computed from `products`.

**`products`**

```
_id, shopId, categoryId?, name, description?, brand?, sku, barcode?,
unit: "pcs" | "box" | "strip" | "pack" | "dozen" | "kg" | "g" | "l" | "ml", packSize?,
sellingPricePaise, mrpPaise?, purchasePricePaise?, taxRateBps (0, 500, 1200, 1800, 2800), hsnCode?,
batchNo?, expiryDate? ("YYYY-MM"), status: "active" | "inactive", marketplaceVisible: bool,
createdBy?, version, createdAt, updatedAt
```

- `sku` is stored upper-case and unique per shop. A blank SKU is generated from the shop's `sku` counter as `SKU-000123`; numbers already taken by a hand-entered SKU are skipped.
- `barcode` is unique per shop when present (partial index).
- `version` starts at 1 and increases on every write (edit, deactivate/activate, stock-in price/batch update). Edits are `replaceOne({_id, shopId, version})`; no match means the client's copy is stale (`409 conflict`).
- The selling price may not exceed the MRP. `taxRateBps` defaults to the shop's `settings.tax.defaultTaxRateBps`.
- No image fields in V1 (founder decision).
- Stock is **not** stored here; see `inventory`.

**`inventory`**: one document per product per shop. It is written **only** by the inventory module (`internal/inventory`).

```
_id, shopId, productId, available, reserved, lowStockThreshold, createdAt, updatedAt
// on hand = available + reserved
```

- Created with the product (opening stock, threshold default 5). A missing record reads as zero stock.
- `isOut` = `available == 0`; `isLow` = `0 < available <= lowStockThreshold`. The two never hold together.
- Product read models (list with `stock` filter or `sort=stock`, low stock, summary) attach it with a `$lookup` built by `inventory.JoinStages`, so only the inventory package knows this layout. Nothing outside the inventory package writes it.

**`stock_movements`**: append-only ledger. The sum of a product's `availableDelta` equals its `available`, and the sum of `reservedDelta` equals `reserved`.

```
_id, shopId, productId, productName (snapshot),
type: "opening" | "stock_in" | "sale" | "sale_reversal" | "order_reserve" | "order_release"
      | "order_fulfil" | "adjust_damage" | "adjust_expiry" | "adjust_count" | "adjust_other" | "return",
availableDelta, reservedDelta, balanceAfter (available after), reservedAfter,
source: { type: "bill" | "order" | "adjustment" | "stock_in" | "product", id?, label? },
reason? (adjustment reason), note?, batchNo?, expiryDate?, purchasePricePaise? (stock-in),
actor?: { userId, name (snapshot) }, requestId, createdAt
```

**`counters`**: atomic per-shop sequences (`findOneAndUpdate` with `$inc`, upsert).

```
_id: "{shopId}:{name}", shopId, name ("sku"; later invoice and order sequences), seq, updatedAt
```

### Billing and orders

**`bills`**: line items are **embedded**, not stored in a separate `bill_items` collection (see the decision below). Bills are finalised on create (D10).

```
_id, shopId, invoiceNumber (e.g. "AVZ/2026-27/000123"), invoiceSeq, financialYear,
status: "completed" | "cancelled",
customer?: { shopCustomerId?, name?, phone? }          // snapshot
items: [{ productId, name, sku, barcode?, hsnCode?, unit, quantity, unitPricePaise, discountPaise,
          taxRateBps, taxablePaise, cgstPaise, sgstPaise, totalPaise }]   // immutable snapshot
totals: { subtotalPaise, discountPaise, taxPaise, roundOffPaise, grandTotalPaise },
taxBreakdown: [{ rateBps, taxablePaise, cgstPaise, sgstPaise }],
payment: { method: "cash" | "upi" | "card" | "other", paidPaise,
           status: "paid" | "partial" | "pending", reference? },
khataEntryId?,                                         // debit created for the unpaid remainder
idempotencyKey, createdBy, cancelledBy?, cancelReason?, cancelledAt?, createdAt, updatedAt
```

**`counters`**: atomic per-shop sequences.

```
_id: "<shopId>:invoice:<financialYear>", seq
```

**`orders`**: line items are embedded. Single shop per order (D14).

```
_id, shopId, customerUserId, orderNumber,
status: "placed" | "accepted" | "preparing" | "ready" | "completed" | "rejected" | "cancelled" | "expired",
fulfilment: "pickup" | "delivery", deliveryAddress?,
payment: { mode: "pay_at_shop" | "cash_on_delivery", status: "pending" | "paid",
           method: "cash" | "upi" | "card" | "other" | null, paidAt: Date | null },
items: [{ productId, name, sku, unit, quantity, unitPricePaise, taxRateBps, totalPaise }],
totals: { subtotalPaise, taxPaise, grandTotalPaise },
note?, reservationExpiresAt,
statusHistory: [{ status, at, byUserId?, reason? }],
billId?, idempotencyKey, createdAt, updatedAt
```

There is no payment gateway in V1 (D14). `payment.mode` is `pay_at_shop` for pickup and `cash_on_delivery` for delivery. The payment stays `pending` until the shop completes the order; completion records `method` and `paidAt` and creates a bill with `orderId`, which fulfils the reserved stock (no second deduction). Any unpaid amount becomes a Khata debit, as for any bill.

### Platform

**`audit_logs`**: append-only.

```
_id, shopId?, actor?: { userId, platformRole?, membershipRole? },
action (e.g. "auth.password_reset", "invitation.accepted", "shop.suspended"),
entity?: { type, id }, summary (safe facts only, never secrets),
requestId, ip?, createdAt
```

**`platform_settings`** (M2): one document, `_id: "platform"`. Defaults apply until the first save.

```
_id: "platform", platformName (default "AVENZA"), supportEmail?, supportPhone? (E.164),
defaultValidityDays (default 365, 1..3650), marketplaceEnabled (default true),
updatedBy?, updatedAt
```

`defaultValidityDays` sets `validTo` when a shop is onboarded without one. `marketplaceEnabled: false` hides every shop's public data (today: the payment QR endpoint).

**`shop_assets`** (M2): small binary files that belong to a shop, stored in MongoDB until object storage is in use. Today only the payment QR image.

```
_id, shopId, kind: "payment_qr", contentType: "image/png" | "image/jpeg" | "image/webp",
data (binary, ≤ 300 KB), sizeBytes, updatedBy, updatedAt
```

One document per shop and kind (unique index). Uploads are checked by magic bytes, not only by the declared type.

Plans and subscriptions are out of scope for V1.

## Relationships

```
users 1─* memberships *─1 shops
users 1─* sessions
shops 1─* invitations, categories, products, inventory, bills, orders, audit_logs
shops 1─* shop_assets
memberships 1─* invitations (membershipId)
categories 1─* products 1─1 inventory
products 1─* stock_movements *─1 (bills | orders | adjustments)
shops 1─* shop_customers *─0..1 users
shop_customers 1─* khata_entries *─0..1 bills
orders 0..1─1 bills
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
| users | `{phone: 1}` unique, partial (phone is a string) | phone login and uniqueness |
| users | `{createdAt: -1}` | platform customer list |
| memberships | `{userId: 1, shopId: 1}` unique, partial (userId is an ObjectId) | one membership per user per shop; tenant lookup |
| memberships | `{shopId: 1, email: 1}` unique, partial (email is a string) | one invite per email per shop |
| memberships | `{shopId: 1, status: 1}` | staff lists |
| memberships | `{shopId: 1, role: 1}` | owner lookup |
| sessions | `{tokenHash: 1}` unique | refresh lookup |
| sessions | `{userId: 1, revokedAt: 1}` | logout-all |
| sessions | `{familyId: 1}` | family revocation |
| sessions | `{expiresAt: 1}` TTL (0s) | automatic cleanup |
| otp_verifications | `{destination: 1, purpose: 1, createdAt: -1}` | latest code, resend cooldown |
| otp_verifications | `{destination: 1, createdAt: -1}` | per-email send cap |
| otp_verifications | `{expiresAt: 1}` TTL (1 day after) | cleanup, keeping a short abuse-investigation window |
| invitations | `{tokenHash: 1}` unique | preview and accept |
| invitations | `{shopId: 1, email: 1, createdAt: -1}` | pending invites per shop, duplicate revocation |
| invitations | `{membershipId: 1, createdAt: -1}` partial | latest invitation per membership, resend revocation |
| audit_logs | `{shopId: 1, createdAt: -1}`; `{"actor.userId": 1, createdAt: -1}`; `{createdAt: -1}` | audit views |
| shops | `{slug: 1}` unique, partial (slug is a string) | public URLs |
| shops | `{createdAt: -1}`; `{status: 1, createdAt: -1}` | admin shop list and status filter |
| shops | `{name: 1}` with collation `en`, strength 2 | case-insensitive name sort |
| shops | `{"address.pinCode": 1, status: 1, "marketplace.visible": 1}` | PIN-code discovery |
| shops | `{validTo: 1}` | expired and expiring-soon counts |
| shop_assets | `{shopId: 1, kind: 1}` unique | one asset per kind per shop |
| shops | `{location: "2dsphere"}` (when distance search is needed) | map discovery |
| shop_customers | `{shopId: 1, phone: 1}` unique, partial | POS lookup by phone, no duplicates |
| shop_customers | `{userId: 1, shopId: 1}` partial | a customer's shops, bills and Khata |
| khata_entries | `{shopId: 1, shopCustomerId: 1, createdAt: -1}` | customer ledger and balance |
| khata_entries | `{shopId: 1, billId: 1}` partial | bill allocations |
| categories | `{shopId: 1, slug: 1}` unique (`shop_slug_unique`) | slug per shop |
| categories | `{shopId: 1, status: 1, sortOrder: 1}` | category list |
| categories | `{shopId: 1, parentId: 1, name: 1}` collation `en`/2 | sibling name check |
| products | `{shopId: 1, sku: 1}` unique (`shop_sku_unique`) | SKU uniqueness per shop |
| products | `{shopId: 1, barcode: 1}` unique, partial (`shop_barcode_unique`) | barcode scan, price comparison |
| products | `{shopId: 1, status: 1, categoryId: 1, name: 1}` | lists and filters |
| products | `{shopId: 1, name: 1}` collation `en`/2; `{shopId: 1, updatedAt: -1}`; `{shopId: 1, sellingPricePaise: 1}`; `{shopId: 1, categoryId: 1}` | sorts, category counts |
| inventory | `{shopId: 1, productId: 1}` unique | one stock record per product |
| inventory | `{shopId: 1, available: 1}` | low-stock queries |
| stock_movements | `{shopId: 1, createdAt: -1, _id: -1}` | shop ledger, newest first |
| stock_movements | `{shopId: 1, productId: 1, createdAt: -1}` | product ledger |
| stock_movements | `{shopId: 1, type: 1, createdAt: -1}` | type filter, reports |
| stock_movements | `{shopId: 1, "source.type": 1, "source.id": 1}` | reversal and idempotency checks |
| counters | `{shopId: 1}` (documents addressed by `_id`) | per-shop maintenance |
| bills | `{shopId: 1, invoiceNumber: 1}` unique | invoice uniqueness |
| bills | `{shopId: 1, idempotencyKey: 1}` unique | safe retries |
| bills | `{shopId: 1, createdAt: -1}`; `{shopId: 1, createdBy: 1, createdAt: -1}` | bill lists, employee history, reports |
| bills | `{"customer.shopCustomerId": 1, createdAt: -1}` partial | customer bill history |
| orders | `{shopId: 1, status: 1, createdAt: -1}` | shop order queue |
| orders | `{customerUserId: 1, createdAt: -1}` | customer order history |
| orders | `{customerUserId: 1, idempotencyKey: 1}` unique | safe retries |
| orders | `{status: 1, reservationExpiresAt: 1}` | expiry sweeper |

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

Implemented in `internal/inventory` (M3):

- `Service.Apply(ctx, shopID, lines, kind, source, actor)` is the entry point for bills and orders. Each line is a `findOneAndUpdate` with the condition above (`available >= qty` for decrements, `reserved >= qty` for release and fulfil) and returns the balance for the movement. If a later line fails, the lines already applied are reverted with the opposite update and no movement is written, so a multi-line sale changes all lines or none. Movements are inserted after every line succeeded; if that insert fails, the lines are reverted too.
- When `ctx` carries a MongoDB session in a transaction (M4 bill creation), Apply skips the manual revert: aborting the transaction undoes everything.
- Without a transaction there is a crash window between the stock update and the movement insert (or the revert); a failed revert is logged at error level with the shop, product and request ID. A stock count fixes the difference.
- A stock count (`adjust_count`) is a compare-and-set on the current `available` (retried a few times), so a concurrent sale is never overwritten.

### Bill creation is one transaction

1. Check the idempotency key. If it was already processed, return the stored bill.
2. Load products (filtered by `shopId`) and calculate the totals on the server.
3. Conditionally decrement inventory for each item.
4. Insert the stock movements.
5. `$inc` the invoice counter (`findOneAndUpdate`, upsert, return after).
6. Insert the bill with its snapshots and payment status.
7. If part of the bill is unpaid, insert the Khata debit for the shop customer.
8. Write the audit log, if the action is audited.

Any failure aborts the whole transaction. The unique indexes on `idempotencyKey` and `invoiceNumber` are the final safety net.

### Order reservation is released exactly once

A state transition and its stock effect commit together. The order update is conditional on the current status (`{_id, shopId, status: "placed"}` → `"rejected"`), so a reject racing an expiry can't release stock twice. Completion is the same kind of conditional transition: it fulfils the reservation and creates the bill once.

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

## Open decisions (confirm before the relevant milestone)

1. **Invoice numbering reset:** per financial year (common for GST) or never. The prefix is configurable per shop. (M4)
2. **Tax-inclusive or tax-exclusive prices** per shop, and the invoice types needed (tax invoice or bill of supply). This needs review by a tax professional. (M4)
3. ~~**Fractional quantities** for weighed goods.~~ Decided for V1 (M3): whole numbers only; loose goods can use `g` or `ml`.
4. **Order reservation expiry** duration, for example 2 hours after placement if not accepted. (M6)
5. **Audit log retention period.**
