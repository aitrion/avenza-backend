# AVENZA — Development Roadmap

Each phase follows the same gate: **investigate → plan → approval → implement → report**. Nothing outside the approved scope is built.

## Status

| # | Phase | Backend | Web | Mobile | Milestone |
|---|---|---|---|---|---|
| 0 | Product discovery | — | — | — | Scope signed off: **open decisions below** |
| 1 | Design foundation (Figma) | — | — | — | Critical journeys approved |
| 2 | Engineering foundation | ✅ done | ⬜ next | ⬜ (needs the Flutter SDK) | Web and Flutter test clients call `/api/v1/health` |
| 3 | Identity & permissions | ⬜ | ⬜ | — | Role and tenant tests pass |
| 4 | Shop onboarding | ⬜ | ⬜ | — | New shop onboarded end to end |
| 5 | Catalogue & inventory | ⬜ | ⬜ | — | Shop maintains accurate stock |
| 6 | POS & invoices | ⬜ | ⬜ | — | Reliable bill creation and reversal |
| 7 | Customer marketplace (web) | ⬜ | ⬜ | — | Customer completes a web pickup order |
| 8 | Flutter customer app | — | — | ⬜ | Android test build completes the core flow |
| 9 | Order operations | ⬜ | ⬜ | ⬜ | Order and stock lifecycle verified |
| 10 | Reports & subscriptions | ⬜ | ⬜ | — | Basic reporting reconciles |
| 11 | Flutter business companion | ⬜ | — | ⬜ | Pilot owners use the companion app |
| 12 | Pilot & hardening | ⬜ | ⬜ | ⬜ | 2–3 shops complete the pilot |

## Phase details and dependencies

### 2. Engineering foundation ✅ (backend)

Go module, Fiber v3, environment config, MongoDB lifecycle, Zap logging, request ID and request logging, panic recovery, security headers, CORS, central errors, validation, `/api/v1/health`, OpenAPI with Swagger UI, Docker and Compose (replica set), Makefile, golangci-lint, GitHub Actions CI, unit and integration tests, docs.

**Remaining in phase 2:** web foundation (`avenza-web`) and Flutter starter (`avenza-mobile`, blocked on installing the Flutter SDK).

### 3. Identity & permissions

Depends on phase 2.

- Modules: `auth`, `user`, `membership`, `audit` (minimal).
- Register, OTP verify, login, refresh rotation, logout, password reset ([AUTH_DESIGN.md](AUTH_DESIGN.md)).
- Platform-role and tenant middleware, `Require(permission)`, role templates ([ROLE_PERMISSION_MATRIX.md](ROLE_PERMISSION_MATRIX.md)).
- Rate limiting on auth endpoints. Email sender abstraction (SMTP for development).
- Index creation at startup for owned collections.
- Tests: OTP rules, token rotation and reuse, role × permission matrix, cross-shop denial.
- Bootstrap: a one-off CLI command (`cmd/admin create-super-admin`) to create the first Super Admin. There is no public sign-up path for platform roles.

### 4. Shop onboarding

Depends on phase 3.

- `shop`, invitations, `subscription` (default plan only).
- Super Admin creates the shop and invites the owner. The owner accepts and completes the setup checklist. Suspend and reactivate.

### 5. Catalogue & inventory

Depends on phase 4.

- `catalog` (categories, products, SKU and barcode uniqueness, image upload by signed direct upload) and `inventory` (opening stock, stock-in, adjustments, ledger, low stock).
- Concurrency tests: parallel decrements never oversell.

### 6. POS & invoices

Depends on phase 5 and **tax decisions**.

- `billing`: server totals, discounts by permission, idempotency, invoice counter, transactional stock deduction, cancellation and reversal, invoice PDF or print view.

### 7. Customer marketplace (web)

Depends on phases 5 and 6 (shared inventory).

- `marketplace` discovery by PIN code, public catalogue, `order` placement with reservation.

### 8–12

Follow the product plan's sequence. The Flutter customer app starts once phase 7's API is stable.

## Open decisions (from the product plan, §17)

| # | Decision | Recommendation | Needed by |
|---|---|---|---|
| 1 | First pilot: billing and inventory only, or with the marketplace? | Billing and inventory first, marketplace next | Phase 4 |
| 2 | MVP payment | Pay at shop on pickup | Phase 7 |
| 3 | Order stock policy | Reserve at placement, with expiry and release | Phase 7 |
| 4 | Employee permissions (discount, cancel, adjust, add customers) | See the proposed matrix | Phase 3 |
| 5 | Tax-inclusive or exclusive prices; invoice types; numbering reset | Configurable per shop, reviewed by a tax professional | Phase 6 |
| 6 | Customer location | Manual PIN code first, device location optional later | Phase 7 |
| 7 | Mobile scope | Customer app first; business app after POS and orders are stable | Phase 8 |
| 8 | Figma sitemap and visual direction | Approve before high-fidelity design | Phase 1 |
| 9 | Web ↔ API domain setup (refresh cookie must be same-site) | Next.js proxies `/api` | Web phase 2 |
| 10 | Transactional email provider and sender domain | Pick before the pilot | Phase 3 (dev uses SMTP) |
