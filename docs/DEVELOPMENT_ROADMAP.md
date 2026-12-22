# AVENZA — Development Roadmap (Version 1)

Source of requirements: [V1_PLAN.md](V1_PLAN.md), the founder's Version 1 plan. It supersedes the earlier 9-phase roadmap and the product PDF wherever they disagree. The binding engineering decisions (D1–D18) and the milestone split live in `avenza/V1_BUILD_SPEC.md`, shared by the backend and web teams.

Every milestone follows the same gate: **investigate → plan → approval → implement → report**. Nothing outside the approved scope is built.

**Hosting target:** ₹0/month for development and a 2–3 shop pilot on free tiers. See [HOSTING_AND_DEPLOYMENT.md](HOSTING_AND_DEPLOYMENT.md).

## The 14 V1 phases

| # | Phase | Status | Milestone |
|---|---|---|---|
| 1 | Finalise requirements and Figma UI/UX | ✅ requirements ([V1_PLAN.md](V1_PLAN.md)); UI follows the jai-mata-di reference app | — |
| 2 | Backend and frontend initial setup | ✅ live (see below) | — |
| 3 | Authentication, OTP and role permissions | 🟡 in progress | M1 |
| 4 | Super Admin dashboard and shop onboarding | 🟡 backend implemented | M2 |
| 5 | Shop Owner dashboard | 🟡 backend implemented | M5 |
| 6 | Employee management | 🟡 backend implemented | M2 |
| 7 | Product and inventory management | 🟡 backend implemented | M3 |
| 8 | Billing and A4 PDF invoices | 🟡 backend implemented (PDF is generated in the browser) | M4 |
| 9 | Customer management and Khata Book | 🟡 backend implemented | M4 |
| 10 | Customer registration and marketplace | 🟡 backend implemented | M6 |
| 11 | Online orders | 🟡 backend implemented | M6 |
| 12 | Reports, testing and security | 🟡 reports backend implemented | M5 (reports); security and tenant tests run in every milestone |
| 13 | Pilot launch with local shops | ⬜ | after M6 |
| 14 | Flutter customer and business applications | ⬜ | after the pilot |

## Milestones

Each milestone is one feature branch per repository, merged into `dev` through a PR with passing CI.

| M | Phases | Backend | Web |
|---|---|---|---|
| M1 | 3 | Docs to V1; auth (register, OTP, login, refresh, logout, reset and change password), users, memberships, permissions, invitations, audit log, rate limits, SMTP mailer, super-admin CLI | Design system; public header, footer and home; auth pages; auth client; role-based routing and guards |
| M2 | 4, 6 | Platform admin: dashboard stats, shops CRUD with validity, status and owner invite, customers list and detail, platform settings, super admin account. Shop profile with invoice and GST settings. Employees: invite, list, permissions, deactivate | Platform-admin console; business shell and shop picker; shop profile and settings; employees |
| M3 | 7 | Categories, products (SKU, barcode, purchase and selling price, GST rate, HSN), inventory, stock-in and adjustments, movements, low stock | Products, categories, inventory |
| M4 | 8, 9 | Shop customers, bills (payment status, partial payment, invoice numbering, cancellation and reversal), Khata ledger, bill-to-customer linking | POS bill page, bill list and filters, A4 invoice PDF and print, customers, Khata |
| M5 | 5, 12 | Shop dashboard aggregates; reports (daily and monthly, product, employee, payment, inventory, pending Khata) | Owner and employee dashboards, reports |
| M6 | 10, 11 | Marketplace (shops by PIN code, products, price comparison), customer bills and Khata across shops, online orders (cash at the shop or on delivery, UPI or bank transfer confirmed by the shop by hand; no payment gateway), stock reservation released exactly once, order completion creates a bill; shop order queue | Marketplace, cart, checkout, customer dashboard, shop order queue |

## Phase 2: initial setup (done, live)

- [x] GitHub repositories in the `aitrion` org: `avenza-backend`, `avenza-web`, `avenza-mobile`
- [x] Branch flow: `main` and `dev` protected; `feature/*` branches go into `dev` through a PR with passing CI; releases go `dev` → `main`
- [x] Go Fiber API foundation: config, MongoDB, logging, errors, validation, `/api/v1/health`, OpenAPI, Docker, CI, tests
- [x] Next.js web foundation: three area layouts, API client and proxy, shared UI states, `/status` page
- [x] Flutter foundation: customer app, shared core package, API client *(not yet run on a device)*
- [x] **Deploy:** API on Render (`avenza-backend-8k98.onrender.com`, reports the deployed commit on `/api/v1/health`), web on Netlify (`avenza-app.netlify.app`, auto-deploys from `main`, proxies `/api/v1/*` to the API)
- [ ] Dedicated MongoDB Atlas project and M0 cluster for AVENZA *(development uses `avenza_dev` on a shared cluster)*

**Milestone reached (2026-12-16):** `https://avenza-app.netlify.app/status` shows the live API and database as healthy through the Netlify proxy.

## Phase 3 (M1): authentication, OTP and role permissions

Backend implemented on `feature/v1-auth` (not merged yet). The web auth pages are built separately against the same contract.

- [x] Customer registration (name, email, phone, password) with a 6-digit email OTP over SMTP
- [x] One login page for everyone: email **or** phone plus password
- [x] JWT access tokens (15 min), rotating refresh tokens with reuse detection, logout, logout everywhere
- [x] Forgot, reset and change password
- [x] Super Admin created by `cmd/admin create-super-admin`, never by sign-up
- [x] Invitations for shop owners and employees (email link, 7-day expiry, single use): preview and accept endpoints; creation is a service function that the M2 platform-admin and staff endpoints call
- [x] Shop roles `owner` and `employee` with permission strings and per-membership overrides, enforced in middleware
- [x] Tenant middleware that also enforces shop status and validity dates (tested with a fake shop source until M2 adds the shop module)
- [x] In-memory rate limits; audit log for sensitive actions; Mailpit for local email
- [x] `api/openapi.yaml` covers every M1 endpoint; an integration test fails if routes and spec drift apart

Design: [AUTH_DESIGN.md](AUTH_DESIGN.md) and [ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md).

## Phases 4 and 6 (M2): platform admin, shops and employees

Backend implemented on `feature/v1-admin-shops-staff` (branched from `feature/v1-auth`, not merged yet).

- [x] Platform dashboard: shop counts (total, active, suspended, expired, expiring within 30 days), customer counts (total, new this month), recent shops and recent audit activity
- [x] Shops CRUD for the Super Admin: onboarding with validity dates (default from platform settings), search, status filter and sort, edit, suspend with a reason, activate; every write audited
- [x] Owner invitation sent on onboarding and resendable; shop detail shows whether it is pending, accepted or expired
- [x] Customers list and detail (accounts with no shop membership and no platform role)
- [x] Platform settings (name, support contact, default validity, marketplace switch) and the platform audit log
- [x] Shop profile, tax (GST), invoice and marketplace settings for the shop's owner; staff can view
- [x] Payment details (M2 addendum): accepted modes (cash, UPI, bank transfer), UPI ID, bank account and a payment QR image, with a public QR endpoint for marketplace shops. No payment gateway (D14); the checkout side ships in M6.
- [x] Employees: invite by email, list with pending invites, permission toggles (add customers, give discounts), disable, enable, resend invite
- [x] Tenant middleware reads real shop status and validity
- [x] OpenAPI 0.3.0 covers every M2 endpoint; cross-shop, permission and lifecycle integration tests
- [ ] Web: platform-admin console, business shell and shop picker, shop settings, employees

Design: [DATABASE_DESIGN.md](DATABASE_DESIGN.md) (shops, `shop_assets`, `platform_settings`, invited memberships) and [ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md) (payment permission, employee toggles).

## Phase 7 (M3): products and inventory

Backend implemented on `feature/v1-catalog-inventory` (branched from `feature/v1-admin-shops-staff`, not merged yet).

- [x] Categories: create, rename, reorder, archive and restore; slug unique per shop; one level of nesting; product counts
- [x] Products: name, brand, category, SKU (generated `SKU-000123` from a per-shop counter when blank), barcode, unit, pack size, selling price, MRP, purchase price, GST rate, HSN, batch and expiry; SKU and barcode unique per shop (`sku_taken`, `barcode_taken`); no product images (founder decision)
- [x] Product search (name, brand, SKU, barcode), category, status and stock filters, whitelisted sorts, pagination; exact barcode/SKU lookup for scanners
- [x] Optimistic concurrency on product edits (`version`, stale → `409 conflict`); price and tax edits need the new `catalog.price.update` permission; purchase prices and stock value are hidden without `catalog.cost.view`
- [x] Inventory module is the only writer of stock: conditional atomic updates (never below zero, `insufficient_stock`), one `stock_movements` entry per change, opening stock, stock-in (updates purchase price, batch, expiry), adjustments (damage, expiry, count, other)
- [x] `inventory.Service.Apply` for bills (M4) and orders (M6): sale, sale reversal, return, reserve, release, fulfil; all lines or none (compensation, or the caller's transaction)
- [x] Stock ledger with filters, inventory summary and low-stock list (out of stock first)
- [x] Audit: price changes, product deactivate/activate, stock-in and adjustments
- [x] OpenAPI 0.4.0 covers every M3 endpoint; integration tests for duplicates, versions, permissions, cost redaction, 50 concurrent decrements, all-or-nothing Apply, summary numbers and cross-shop isolation
- [ ] Web: products, categories, inventory pages

Design: [DATABASE_DESIGN.md](DATABASE_DESIGN.md) (categories, products, inventory, stock movements, counters) and [ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md) (`catalog.price.update`, M3 routes).

## Phases 8 and 9 (M4): billing, customers and Khata

Backend implemented on `feature/v1-billing-khata` (from `dev`).

- [x] Shop customers: create, edit, search by name or phone digits, `hasBalance` filter, sorts (name, last purchase, khata balance), lookup by phone; phone unique per shop (`phone_taken`), stored E.164; purchase stats and khata balance maintained inside the bill and khata transactions
- [x] D12 linking: a shop customer is linked to the verified AVENZA account with the same phone when it is created or its phone changes, and when a user verifies their email, accepts an invitation, adds or changes a phone (across every shop); unlinked when the phone is removed
- [x] Bill calculation on the server in integer paise: proportional discount (amount or percent in bps) with the remainder on the largest line, inclusive or exclusive GST per line, CGST/SGST split with the odd paisa to CGST, rounding to the nearest rupee, no tax when not GST-registered; free quantity not charged but taken from stock
- [x] Bill creation in one MongoDB transaction: per-shop, per-financial-year invoice counter (`INV/2026-27/00042`, no gaps on failure), walk-in customer creation (with `customer.create`), stock decrement through `inventory.Apply` with `sale` movements, bill, khata debit for the due, customer stats; `Idempotency-Key` replay and `idempotency_key_reused`; `customer_required_for_due`; `product_inactive`; discounts and price overrides only with `bill.discount`; other bill dates only with `bill.view_all`
- [x] Preview (same calculation, nothing saved), bill list with filters and a completed-bills summary, employees see only their own bills
- [x] Cancel once (`invalid_state_transition` after): `sale_reversal` movements, khata reversal of the remaining due, customer stats corrected, audited
- [x] Khata: accounts with totals, summary with this month's collections (IST), customer ledger newest first with balance after each entry, manual debits, payments allocated to a bill or FIFO to the oldest unpaid bills (`amount_exceeds_balance`), reversals of manual debits and payments that re-open bill dues; owner-only writes; audited
- [x] CI runs MongoDB as a single-node replica set (transactions); integration tests fail fast without one
- [x] OpenAPI 0.5.0 covers every M4 endpoint; unit tests for the calculation engine; integration tests for idempotency, 20 concurrent bills on 10 units, all-or-nothing failures, FIFO payments and reversals, cancel, employee rules, D12 linking and cross-shop isolation
- [ ] Web: POS bill page, bill list, A4 invoice, customers, khata

Design: [DATABASE_DESIGN.md](DATABASE_DESIGN.md) (shop_customers, bills, counters, khata_entries) and [ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md) (M4 routes).

## Phases 5 and 12 (M5): shop dashboards and reports

Backend implemented on `feature/v1-dashboards-reports` (from `dev`).

- [x] Owner dashboard (`report.view`): today (sales, bills, money collected), yesterday, this week (Monday–Sunday), this month, last month to date, all time, customers, pending khata, stock summary, low stock, recent bills, 30 days of daily sales, top products and customers this month; `orders`/`recentOrders` filled in by M6
- [x] Own dashboard (`bill.create`): the caller's bills today, this month, recent and 14 days
- [x] Reports (`report.view`, owner only): sales by day or month (zero periods included), products (cost and profit only with `catalog.cost.view`), employees, payments (collected at bill time, khata collections, dues created), GST by rate, inventory (stock plus units in/out from movements), pending khata; `?from&to` in Asia/Kolkata (default this month, max 366 days), `?format=csv`
- [x] "Collected" uses `bills.payment.paidAtBillPaise` (stored since M4) with an idempotent startup backfill; bill lines now snapshot the purchase price
- [x] Aggregations live in the owning modules' repositories, every pipeline starts with a `shopId` match; new bill indexes for status/date and member/date
- [x] OpenAPI 0.6.0; unit tests for date ranges, IST boundaries, zero-day filling, CSV escaping and money; integration tests for every dashboard field and report total, CSV, permissions, cost redaction, shop isolation and the backfill
- [ ] Web: owner and employee dashboards, reports

## Phases 10 and 11 (M6): marketplace, customer account and online orders

Backend implemented on `feature/v1-marketplace-orders` (from `dev`). No payment gateway: payment goes straight to the shop (cash, UPI, bank transfer) and the shop confirms UPI / bank payments by hand.

- [x] Public marketplace (rate-limited per IP): shops by PIN code, a shop's page (by ID or slug) with categories, its products (stock only as `inStock` / `lowStock` ≤5), price comparison across shops at a PIN code (barcode, else normalised name + unit + pack size; cheapest first), categories; visibility = platform switch + shop accessible + `marketplace.visible`, and `active` + `marketplaceVisible` products
- [x] Payment options for signed-in customers (only modes enabled and filled in; bank details only here); `User.savedPinCode`
- [x] Customer account (verified email): `/me/bills`, `/me/bills/{id}` with the shop, `/me/khata` (every linked shop), `/me/khata/{shopId}`, read-only, through D12-linked shop customers
- [x] Online orders: preview, idempotent placement with stock reserved in the same transaction (`ORD-000001` per shop), payment reference (`awaiting_confirmation`), customer cancel while placed; shop queue with counts, accept, preparing, ready, reject, cancel, confirm payment, payment not received, complete (fulfils the reservation and creates the bill with `orderId`; a due goes to the khata); conditional transitions with `statusHistory`, audit and emails; `cannot_order_own_shop`; delivery only when offered
- [x] Expiry sweeper: every minute in the API process, expires placed orders after 24 h, releases stock exactly once across instances
- [x] Employee toggles `order.view` and `order.manage` (off by default); the owner dashboard's `orders` and `recentOrders` are filled in
- [x] OpenAPI 0.7.0; unit tests for pricing, the state machine, comparison keys and emails; integration tests for visibility, comparison, payment options, rate limits, placement rules, idempotency, concurrent last-unit orders, release exactly once (reject, cancel, racing sweepers), completion and billing, payments, permissions, customer and shop isolation, the dashboard
- [ ] Web: marketplace, cart, checkout, customer account, shop order queue

## Business rules every phase must respect

From section 5 of [V1_PLAN.md](V1_PLAN.md):

1. Every shop has its own isolated data.
2. One customer account can be associated with many shops.
3. Shop name, owner name and PIN code are mandatory at onboarding; GST and precise location are optional.
4. Bills made with a registered customer's phone number appear in that customer's account.
5. Every bill records the shop and the employee who created it.
6. Inventory is deducted when a bill is finalised, whatever the payment method, and never twice for the same bill.
7. Each shop has its own Khata Book. Employees can view balances but cannot change or settle them.
8. Customers see their own bills and balances across shops, never another customer's.
9. Online customer orders are confirmed by the shop; payment is collected at pickup or delivery.
10. Stock reservation and order cancellation are handled exactly once.
11. Shop access respects validity dates and account status.

How these are enforced: [DATABASE_DESIGN.md](DATABASE_DESIGN.md) and [ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md).

## What we avoid initially

Paid servers, paid MongoDB clusters, paid SMS OTP, paid email infrastructure where a free tier works, microservices, Kubernetes and unnecessary third-party services.

## Decisions

### Resolved by the V1 spec

| # | Decision | Resolution |
|---|---|---|
| 1 | First pilot scope | Full V1: billing, inventory, Khata and the marketplace |
| 2 | Payment | POS bills record cash, UPI, card or other with paid, partial or pending status. No payment gateway in V1 (D14): online orders are paid at the shop on pickup or cash on delivery, and the shop records the payment method when it completes the order. |
| 3 | Order stock policy | Reserve at placement; release exactly once on reject, cancel or expiry (D14) |
| 4 | Employee permissions | Roles `owner` and `employee` with fixed defaults and per-employee overrides (D1, D2) |
| 8 | Visual direction | AVENZA branding on the jai-mata-di colour system and layouts (D18) |
| 9 | Email in development | SMTP; Mailpit locally (D17). A production provider is still needed (open #9 below). |
| — | Login identifier | Email or phone plus password (D3); phones stored as E.164 (D5) |
| — | Staff accounts | Created by email invitation (D6) |
| — | Shop validity | `validFrom` and `validTo` dates; outside them, staff get `403 shop_expired` or `shop_inactive` (D8) |
| — | Invoice PDF | Generated in the browser from server-computed bill data (D16) |

### Still open

| # | Decision | Recommendation | Needed by |
|---|---|---|---|
| 5 | Tax-inclusive or exclusive prices; invoice types; numbering reset | Implemented in M4: per-shop `pricesIncludeTax`, numbering restarts every financial year (April–March, by bill date). The invoice title (tax invoice or bill of supply) is a client choice from `gstRegistered` on the bill. Still to be reviewed by a tax professional before the pilot. | Before the pilot |
| 6 | Customer location | Manual PIN code implemented in M6 (`savedPinCode`); device location optional later | After the pilot |
| 7 | Mobile scope | Customer app after the web platform works; business app after the pilot | Phase 14 |
| 9 | Production transactional email provider and sender domain | Pick before the pilot | Before the pilot |
| 10 | Mobile bundle ID `in.avenza.customer` (only if `avenza.in` is owned) | Confirm before the first store release | Phase 14 |
| 11 | When to leave free hosting | Before any shop depends on daily POS | Before the pilot |

### Known risks

| Risk | Detail | Status |
|---|---|---|
| **D12: phone-linked bills trust an unverified phone** | A bill whose customer phone matches a registered user's phone appears in that user's account. The phone is not OTP-verified (SMS costs money), so whoever registers a number first sees bills made for that number. | Accepted for V1; flagged to the founder. Revisit with SMS OTP before scaling. |
| Per-IP rate limits behind the Netlify proxy | Web traffic reaches the API through Netlify, so per-IP limits apply per proxy egress address unless the real client IP is forwarded and trusted. Per-account limits are unaffected. | Verify the forwarded client IP on Render before the pilot (`HTTP_TRUST_PROXY`). |
| In-memory rate limits | Limits reset on restart and are not shared between instances. | Fine on one instance; move to a shared store before scaling out. |
| Online order payment references are not verified | A UPI / bank reference is what the customer typed; the shop must check its bank or UPI app before confirming. There is no gateway callback. | By design for V1 (founder decision). |
| Shop customers created for orders without a phone | Completing an order for an account without a verified phone creates a phone-less shop customer linked by `userId`. If that user later adds or changes a phone, the D12 relinking (which unlinks customers whose phone differs) unlinks it, so those bills leave `/me/bills` until the phone matches. | Edge case; revisit with the D12 SMS-OTP work. |
