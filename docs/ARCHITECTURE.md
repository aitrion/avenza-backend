# AVENZA — Architecture

## System overview

```mermaid
flowchart LR
  subgraph Clients
    WEB["Next.js web<br/>/ · /business · /platform-admin"]
    MC["Flutter customer app"]
    MB["Flutter business app (later)"]
  end
  subgraph API["Go Fiber API — modular monolith"]
    MW["request ID → logging → recover → security headers → CORS<br/>→ auth → tenant context → permission"]
    MODS["modules: auth · user · invitation · membership · shop · customer · khata · catalog · inventory · billing · order · marketplace · notification · reports · audit"]
  end
  DB[("MongoDB<br/>(Atlas / local replica set)")]
  EXT["Email provider · Image storage · FCM push"]

  WEB -->|HTTPS /api/v1| MW
  MC -->|HTTPS /api/v1| MW
  MB -->|HTTPS /api/v1| MW
  MW --> MODS
  MODS --> DB
  MODS --> EXT
```

**One API, many clients.** The web app and the Flutter apps call the same versioned REST API. Business rules (prices, tax, stock, permissions) live only in the backend, so clients cannot drift apart.

## Why a modular monolith

A single deployable Go service with strict internal module boundaries:

- **It fits the team and stage.** One deploy, one database, one log stream, no network calls between parts of the domain.
- **Correctness is easier.** A bill touches billing, inventory, the invoice counter and audit. In one process with MongoDB transactions, that is one atomic operation. Across services it would need distributed sagas.
- **It can be split later.** Modules talk through interfaces, not shared tables, so a module can be extracted if scale or team ownership ever justifies it.

There are no microservices, no message broker and no Kubernetes until there is a concrete need.

## Repository layout (`avenza-backend`)

```
cmd/api/                 entrypoint: config → logger → Mongo → indexes → wiring → HTTP server → graceful shutdown
cmd/admin/               operator CLI (create-super-admin)
api/                     openapi.yaml (the API contract), embedded into the binary
internal/
  platform/              infrastructure only, no business logic
    config/              environment config, validated at startup
    database/            Mongo client lifecycle
    logger/              zap logger
    httpx/               response envelope, AppError, central error handler, validation
    middleware/          request context, request logging, panic recovery
    authctx/             principal and tenant carried in the request context
    mailer/              SMTP sender and an in-memory fake
    password/            argon2id hashing and password policy
    ratelimit/           in-memory rate limiter
  server/                Fiber app assembly, global middleware, route mounting
  health/                GET /api/v1/health, /health/live
  <module>/              business modules (added phase by phase, see below)
tests/integration/       tests against real MongoDB (build tag: integration)
docs/                    product and engineering docs
```

Each business module follows the same shape:

```
internal/<module>/
  model.go        domain types and the document shape
  repository.go   all MongoDB access for this module's collections
  service.go      business rules, orchestration, authorisation decisions that need data
  handler.go      HTTP: bind → validate → call service → respond. No business logic.
  routes.go       route registration with the permission each route requires
  *_test.go
```

Empty module folders are not created ahead of time. A module is added when its phase starts.

## Layering rules

| Layer | May depend on | Must not |
|---|---|---|
| handler | its own service, `httpx` | touch the database, compute business values |
| service | its own repository, other modules' **service interfaces** | import Fiber, read other modules' collections |
| repository | MongoDB driver, its own collections | contain business rules |
| platform | standard library, third-party infrastructure | import any business module |

- **Cross-module calls** go through small interfaces declared by the consumer. For example, `billing` declares `type StockDeducter interface { Deduct(ctx, tx, shopID, items) error }`, which `inventory.Service` satisfies.
- **Dependency injection** is plain constructors, wired in `cmd/api`. There are no globals and no DI framework.
- **Collection ownership:** each collection is owned by exactly one module. Other modules ask that module rather than querying its collection.

## Module boundaries

| Module | Owns | Responsibility |
|---|---|---|
| `auth` | sessions, otp_verifications | registration, OTP, login, token issue/refresh/revoke, password reset and change, auth middleware |
| `user` | users | identity profile, phone normalisation, status, Super Admin creation |
| `invitation` | invitations | owner and employee invitations: create, preview, accept |
| `membership` | memberships | user ↔ shop role and permissions, tenant-context and permission middleware, staff management (the PDF's "employee" module) |
| `shop` | shops | shop profile, settings (tax, invoice), status and validity, marketplace visibility |
| `notification` | — | email templates (OTP, invitation, account notices); push later |
| `audit` | audit_logs | append-only record of sensitive actions |
| `customer` | shop_customers | a shop's customer records (walk-ins and linked AVENZA users) |
| `khata` | khata_entries | per-shop customer credit ledger, balances, payments |
| `catalog` | categories, products | categories, products, SKU/barcode, prices, GST rate, HSN (the PDF's "product" and "category" modules) |
| `inventory` | inventory, stock_movements | the **only** writer of stock: deduct, reserve, release, adjust, ledger |
| `billing` | bills, counters | bills, server-side totals, invoice numbering, payment status, cancellation and reversal |
| `order` | orders, payments | online order lifecycle (state machine), Razorpay payments, reservation expiry, refunds |
| `marketplace` | — (read-only) | public discovery: shops by PIN code, catalogue views, price comparison |
| `reports` | — (read-only) | aggregations over bills, orders, inventory and Khata |

This deliberately merges a few modules from the PDF (`employee` into `membership`, `product` and `category` into `catalog`, `invoice` into `billing`). Each pair shares the same data and invariants, and splitting them would only add interfaces between modules that always change together.

The founder's plan proposes `migrations/` and `config/` at the top level. In this layout, config lives in `internal/platform/config`. Each module creates its MongoDB indexes at startup (idempotent). A top-level `migrations/` folder for versioned data migrations is added with the first change that has to transform existing documents.

## Request pipeline

```
requestid → request logger → recover → helmet → CORS
  → [auth: verify JWT, load user]                       (protected routes)
  → [tenant: load active membership for :shopId]       (shop-scoped routes)
  → [permission: RequirePermission("bill.create")]     (per route)
  → handler → service → repository
errors → central error handler → { "error": { code, message, details, requestId } }
```

- **Tenant context** comes from the authenticated user and the `:shopId` path parameter. The middleware loads the user's active membership for that shop, then checks that the shop is not suspended and is within its validity dates. A user with no membership gets `404` for that shop; an inactive or expired shop gives `403 shop_inactive` or `shop_expired`.
- Services receive the resolved `shopId` and actor from context and **always** filter by `shopId`.

## Consistency model

- **Money** is integer paise (`int64`). Tax rates are basis points. The server calculates every total.
- **Stock** is changed only by `inventory`, using conditional atomic updates (`available >= qty`) inside MongoDB transactions together with the bill or order write, the invoice counter and the stock movement.
- **Idempotency keys** on bill and order creation make retries from flaky shop networks and mobile apps safe.
- **Transactions** require a replica set. Atlas (including M0) provides one, and local Docker runs a single-node replica set.

Details are in [DATABASE_DESIGN.md](DATABASE_DESIGN.md).

## Observability

- Zap structured logging: JSON in staging and production, console locally.
- Every request gets an `X-Request-ID`. Incoming IDs are accepted, otherwise one is generated. It appears on every log line, in error bodies and in audit logs.
- Request logs never include bodies, headers or query strings, because they can carry passwords, OTPs, tokens and personal data.
- `GET /api/v1/health` is the readiness check: it checks the database and returns 503 when the database is down. `GET /api/v1/health/live` is the liveness check and has no dependencies.
- Later: error monitoring (for example Sentry), metrics and uptime alerts.

## Frontend structure (`avenza-web`)

There is one Next.js App Router application with three clearly separated areas, each with its own layout, navigation and auth guard:

```
src/app/
  (customer)/            /            marketplace, cart, orders, profile
  business/              /business    dashboard, POS, catalog, inventory, orders, staff, reports, settings
  platform-admin/        /platform-admin
src/features/<feature>/  components, hooks, api, schemas per feature
src/lib/api-client.ts    single API client (auth header, refresh, error envelope → typed errors)
```

The web app trusts the backend for every permission decision. Hiding UI is only a usability feature. Session handling (refresh-token cookie, same-site deployment) is described in [AUTH_DESIGN.md](AUTH_DESIGN.md).

## Mobile integration

- The Flutter apps use the same `/api/v1` endpoints and the same error codes. Nothing is mobile-specific unless it truly must be (for example, registering a push token).
- The refresh token is sent in the request body and stored in Keychain or Keystore.
- **Mobile apps cannot be force-updated instantly**, so the API is additive within v1: new fields are fine, and removing or renaming fields requires `/api/v2`. Clients must ignore unknown fields.
- Push notifications use FCM. Device tokens are stored per user and device in the `notification` module once the app exists.

## Deployment

| Stage | Web | API | Database |
|---|---|---|---|
| Local | `next dev` | `make run` or Docker Compose | Docker MongoDB (replica set) or Atlas dev database |
| Dev/pilot | Netlify free | Render free (sleeps when idle, not for all-day POS) | Atlas M0 |
| Production | Paid tier | Always-on host | Atlas dedicated tier with backups |

The image is a multi-stage distroless build (about 25 MB) that runs as non-root. Configuration comes only from environment variables.

The full hosting plan, URLs, free-tier limits, risks and the phase 1 deploy checklist are in [HOSTING_AND_DEPLOYMENT.md](HOSTING_AND_DEPLOYMENT.md).

### Supporting services

| Service | Use | When |
|---|---|---|
| Cloudinary | Product and shop images (signed direct upload from clients) | When images are in scope |
| SMTP email (Mailpit locally) | OTP, invitations, account notices | M1 |
| Razorpay (test keys first) | Online order payments | M6 |
| Firebase Cloud Messaging | Mobile push notifications | With the Flutter apps |
| **Redis** | Shared rate limiting, caching, temporary data | **Later**, only when running more than one API instance or when caching is needed |
| Postman | Manual API testing (import `api/openapi.yaml`) | Now |
