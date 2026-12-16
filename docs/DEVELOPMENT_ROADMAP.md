# AVENZA — Development Roadmap

We build step by step, one phase at a time. Each phase follows the same gate: **investigate → plan → approval → implement → report**. Nothing outside the approved scope is built.

**Hosting target:** ₹0/month for development and a 2–3 shop pilot on free tiers. See [HOSTING_AND_DEPLOYMENT.md](HOSTING_AND_DEPLOYMENT.md).

## Phases and status

| # | Phase | Backend | Web | Mobile | Milestone |
|---|---|---|---|---|---|
| 1 | Project foundation | ✅ live on Render | ✅ live on Netlify | ✅ code (device run needs Xcode/Android SDK) | **Working application online** |
| 2 | Authentication & user management | ⬜ | ⬜ | — | Role and tenant tests pass |
| 3 | Shop onboarding | ⬜ | ⬜ | — | New shop onboarded end to end |
| 4 | Products & inventory | ⬜ | ⬜ | — | Shop maintains accurate stock |
| 5 | Billing & POS | ⬜ | ⬜ | — | Reliable bill creation, invoice and reversal |
| 6 | Customer marketplace | ⬜ | ⬜ | ⬜ (Flutter customer app starts) | Customer places a pickup order on web |
| 7 | Online order management | ⬜ | ⬜ | ⬜ | Order and stock lifecycle verified |
| 8 | Reports & subscriptions | ⬜ | ⬜ | — | Reports reconcile; plans enforced |
| 9 | Testing & launch | ⬜ | ⬜ | ⬜ | 2–3 shops complete the pilot, then 10–20 |

Two tracks run alongside:

- **Design (Figma):** wireframes and components for each phase are approved before that phase's UI is built.
- **Mobile:** the Flutter customer app is built once the marketplace API (phases 6–7) is stable. The Flutter business companion app comes after the pilot.

## Phase details

### Phase 1: Project foundation

- [x] GitHub repositories in the `aitrion` org: `avenza-backend`, `avenza-web`, `avenza-mobile`
- [x] Branch flow: `main` and `dev` protected; `feature/*` branches go into `dev` through a PR with passing CI; releases go `dev` → `main`
- [x] Go Fiber API foundation: config, MongoDB, logging, errors, validation, `/api/v1/health`, OpenAPI, Docker, CI, tests
- [x] Environment configuration (`.env.example`; secrets only in environment variables)
- [x] Initial API structure and conventions ([API_CONVENTIONS.md](API_CONVENTIONS.md))
- [x] Next.js web foundation: three area layouts, API client and proxy, shared UI states, `/status` page
- [x] Flutter foundation: customer app, shared core package, API client *(not yet run on a device)*
- [ ] Dedicated MongoDB Atlas project and M0 cluster for AVENZA *(development currently uses `avenza_dev` on a shared cluster)*
- [x] **Deploy:** API to Render (`avenza-backend-8k98.onrender.com`), web to Netlify (`avenza-app.netlify.app`) ([checklist](HOSTING_AND_DEPLOYMENT.md#phase-1-deploy-checklist-working-application-online))

**Milestone reached (2026-12-16):** `https://avenza-app.netlify.app/status` shows the live API and database as healthy through the Netlify proxy.

### Phase 2: Authentication & user management

- Customer registration and email OTP verification
- Login, JWT access tokens, rotating refresh tokens, logout, password reset
- Super Admin login (the first Super Admin is created by a CLI command, never by public sign-up)
- Shop Admin accounts (by invitation) and employee accounts
- Role-based access and per-shop permissions, enforced in the Go backend
- Rate limiting on auth endpoints; audit log for sensitive actions

Design: [AUTH_DESIGN.md](AUTH_DESIGN.md) and [ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md). **Needs decision #4 below.**

### Phase 3: Shop onboarding

- Create and manage shops (Super Admin)
- Shop profile, address, PIN code and location
- GST details and business type
- Shop activation, suspension and reactivation, with audit
- Setup checklist; a shop appears on the marketplace only when setup is complete

### Phase 4: Products & inventory

- Product categories
- Add, edit and archive products; SKU and barcode
- Product images (Cloudinary, signed direct upload)
- Stock quantity, purchases and stock-in, adjustments (damage, expiry, count)
- Stock movement ledger; low-stock alerts
- Concurrency tests: parallel stock changes never go negative

Products are **archived**, not deleted, so bills and orders keep valid references.

### Phase 5: Billing & POS

- Product search by name, SKU and barcode
- Cart and billing; discounts by permission; taxes calculated on the server
- GST invoice generation with per-shop unique invoice numbering
- PDF invoice and printing
- Payment methods and bill history
- Automatic, atomic stock deduction; controlled cancellation and reversal

**Needs decision #5 (tax) below.** GST logic must be reviewed by a qualified tax professional before live billing.

### Phase 6: Customer marketplace

- Customer-facing website
- Search shops by PIN code
- Browse products and prices
- Single-shop cart
- Place pickup orders (pay at shop)
- Track order status

The Flutter customer app starts here, on the same API.

### Phase 7: Online order management

- The shop receives orders (queue and notifications)
- Accept or reject orders
- Stock reservation at placement, with expiry
- Cancellation and rejection release reserved stock exactly once
- Ready-for-pickup and collected statuses
- Customer order history

### Phase 8: Reports & subscriptions

- Daily and monthly sales, and product-wise sales
- Inventory reports
- Shop performance (platform view, privacy-restricted)
- Free and premium subscription plans and entitlements (no automated recurring billing until pricing is validated)

### Phase 9: Testing & launch

- API and integration testing
- Security and tenant-isolation testing (Shop A can never reach Shop B's data)
- Billing and stock consistency tests under concurrency
- Backup and recovery drill
- Move the API to always-on hosting before shops depend on it
- Pilot with 2–3 shops, fix feedback, expand to 10–20 shops

## Business rules every phase must respect

1. A customer can buy from multiple shops with one account.
2. One shop must never access another shop's private data.
3. Employee permissions are enforced by the backend.
4. Online orders and offline bills update the same inventory.
5. Stock must never go negative due to concurrent orders or bills.
6. Cancelled orders release reserved stock.
7. Every bill has a unique invoice number within its shop's numbering system.
8. GST calculations are validated against applicable Indian tax requirements.
9. Important changes are recorded in audit logs.

How each rule is enforced: [DATABASE_DESIGN.md](DATABASE_DESIGN.md) and [ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md).

## What we avoid initially

Paid servers (for example AWS EC2), paid MongoDB clusters, paid SMS OTP, paid email infrastructure where a free tier works, microservices, Kubernetes, and unnecessary third-party services.

## Open decisions

| # | Decision | Recommendation | Needed by |
|---|---|---|---|
| 1 | First pilot: billing and inventory only, or with the marketplace? | Billing and inventory first, marketplace next | Phase 3 |
| 2 | MVP payment | Pay at shop on pickup | Phase 6 |
| 3 | Order stock policy | Reserve at placement, with expiry and release | Phase 7 |
| 4 | Employee permissions (discount, cancel, adjust, add customers) | See the proposed matrix | Phase 2 |
| 5 | Tax-inclusive or exclusive prices; invoice types; numbering reset | Configurable per shop, reviewed by a tax professional | Phase 5 |
| 6 | Customer location | Manual PIN code first, device location optional later | Phase 6 |
| 7 | Mobile scope | Customer app at phases 6–7; business app after the pilot | Phase 6 |
| 8 | Figma sitemap and visual direction | Approve before high-fidelity design | Phase 2 UI |
| 9 | Transactional email provider and sender domain | Pick before the pilot (development uses SMTP) | Phase 2 |
| 10 | Mobile bundle ID `in.avenza.customer` (only if `avenza.in` is owned) | Confirm before the first store release | Phase 6 |
| 11 | When to leave free hosting | Before any shop depends on daily POS | Phase 9 |
