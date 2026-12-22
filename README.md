# avenza-backend

The Go API for **AVENZA**: a multi-shop retail platform combining POS billing, inventory and a local pickup marketplace. One modular-monolith API serves the Next.js web app (customer, business, platform admin) and the Flutter mobile apps.

> **Status:** V1 Milestone 1 (auth and identity) is implemented: registration with email OTP, login by email or phone, rotating refresh sessions, password reset and change, profile, memberships with effective permissions, and invitation preview and accept. Milestone 2 is implemented: the platform-admin API (dashboard, shop onboarding and lifecycle, customers, platform settings, audit log), shop profile, tax, invoice, marketplace and payment settings, and employee management. Catalogue, inventory, billing and orders follow in M3 to M6. See [docs/V1_PLAN.md](docs/V1_PLAN.md) and [docs/DEVELOPMENT_ROADMAP.md](docs/DEVELOPMENT_ROADMAP.md).

## Tech stack

| Concern | Choice |
|---|---|
| Language / HTTP | Go 1.27, [Fiber v3](https://gofiber.io) |
| Database | MongoDB 8 (Atlas, or a local single-node replica set), official Go driver v2 |
| Logging | Zap (JSON in staging and production, console locally) |
| Validation | go-playground/validator v10 |
| API contract | OpenAPI 3.1 (`api/openapi.yaml`), Swagger UI at `/api/v1/docs` outside production |
| Packaging | Docker (distroless, non-root), Docker Compose for local development |
| Quality | golangci-lint v2, `go test -race`, GitHub Actions |

## Documentation

| Doc | Contents |
|---|---|
| [PRODUCT_OVERVIEW](docs/PRODUCT_OVERVIEW.md) | What AVENZA is, users, applications, core workflows |
| [ARCHITECTURE](docs/ARCHITECTURE.md) | Modular monolith, module boundaries, layering, request pipeline, web and mobile integration |
| [DATABASE_DESIGN](docs/DATABASE_DESIGN.md) | Collections, relationships, tenant isolation, indexes, stock and billing consistency |
| [API_CONVENTIONS](docs/API_CONVENTIONS.md) | Versioning, URLs, envelopes, error codes, pagination, idempotency |
| [AUTH_DESIGN](docs/AUTH_DESIGN.md) | Tokens, refresh rotation, OTP, passwords, rate limits, auth API contract |
| [ROLE_PERMISSION_MATRIX](docs/ROLE_PERMISSION_MATRIX.md) | Roles, permissions, tenant rules |
| [V1_PLAN](docs/V1_PLAN.md) | V1 scope, decisions and milestone plan |
| [DEVELOPMENT_ROADMAP](docs/DEVELOPMENT_ROADMAP.md) | Phases, milestones M1 to M6, status, open decisions, known risks |
| [HOSTING_AND_DEPLOYMENT](docs/HOSTING_AND_DEPLOYMENT.md) | ₹0 hosting plan (Netlify, Render, Atlas M0, Cloudinary), URLs, free-tier risks, deploy checklist |

## Project layout

```
cmd/api/                 entrypoint and graceful shutdown
cmd/admin/               operator CLI (create-super-admin)
api/openapi.yaml         API contract (embedded and served in non-production)
internal/app/            composition root: builds repositories, services, middleware and handlers
internal/platform/       config, database, logger, httpx, middleware, reqctx, authctx,
                         validation, password (argon2id), ratelimit, mailer (SMTP), transactions
internal/server/         Fiber app assembly and route mounting
internal/health/         health endpoints
internal/auth/           register, OTP, login, sessions, password reset/change, invitation accept
internal/user/           user accounts and /me
internal/membership/     memberships (incl. invited), permissions, employee toggles, TenantContext and RequirePermission
internal/invitation/     invitations (create, resend, accept; linked to invited memberships)
internal/shop/           shops: model, validation, settings (tax, invoice, marketplace, payment), QR assets
internal/shop/shophttp/  shop-scoped and public shop HTTP handlers (subpackage to avoid an import cycle)
internal/staff/          employees: invite, list, permission toggles, disable/enable, owner invites
internal/catalog/        categories and products, plus the product-centric stock views (stock-in, adjust, summary, low stock)
internal/inventory/      the only writer of stock: inventory records, stock_movements ledger, Apply for bills and orders
internal/counter/        atomic per-shop sequences (generated SKUs, invoice numbers per financial year)
internal/customer/       shop customers (POS lookup, stats, khata balance) and account linking by phone (D12)
internal/billing/        POS bills: calculation engine, preview, create and cancel in one transaction
internal/khata/          khata ledger: bill and manual debits, payments allocated to bill dues, reversals
internal/report/         shop dashboards and reports (JSON and CSV), composed from the owning modules' read models
internal/admin/          platform admin: dashboard, shops, customers, audit-log reads
internal/platformsettings/ platform settings (single document)
internal/audit/          audit log writes and reads
internal/notification/   transactional email templates
tests/integration/       tests against real MongoDB (build tag: integration)
docs/                    product and engineering docs
```

## Getting started

### Prerequisites

- Go 1.27+
- Docker (for local MongoDB, Mailpit and image builds)
- golangci-lint v2 (`brew install golangci-lint`)

### 1. Configure

```bash
cp .env.example .env
```

Fill in `JWT_ACCESS_SECRET` and `OTP_HMAC_SECRET` (two different values, each from `openssl rand -base64 48`). The other defaults point at local Docker MongoDB and Mailpit. To use Atlas, set `MONGO_URI` to your `mongodb+srv://` URI. Always use a dedicated database name such as `avenza_dev`.

### 2. Run

```bash
make docker-up      # start MongoDB (single-node replica set) on localhost:27017 and Mailpit
make run            # start the API on http://localhost:8080
```

Or run everything in containers:

```bash
make docker-up-all  # MongoDB + Mailpit + API image (uses local MongoDB and Mailpit, not the .env URI)
make docker-down
```

### 3. Check it

```bash
curl -s localhost:8080/api/v1/health
# {"data":{"status":"ok","version":"dev","uptimeSeconds":3,"checks":{"database":{"status":"up","latencyMs":1}}}}
```

API docs: <http://localhost:8080/api/v1/docs>

### 4. Emails in development (Mailpit)

Every email the API sends locally (verification and reset codes, invitations) lands in Mailpit: <http://localhost:8025>. Nothing leaves your machine.

### 5. Create the platform super admin

Super admins are never created over HTTP. Use the operator CLI, which reads `MONGO_URI` and `MONGO_DB_NAME` from the environment or `.env`:

```bash
make create-super-admin EMAIL=admin@example.com NAME="Platform Admin"
# prompts twice for the password (no echo); or set ADMIN_PASSWORD for scripted use
```

Running it again for the same email is a no-op. It refuses to promote an existing non-admin account.

### 6. Try the auth flow

```bash
# register (202); the 6-digit code appears in Mailpit
curl -s -X POST localhost:8080/api/v1/auth/register -H 'Content-Type: application/json' -H 'X-Client: mobile' \
  -d '{"name":"Asha","email":"asha@example.com","password":"a-long-passphrase"}'
# verify and get a session (mobile clients receive refreshToken in the body)
curl -s -X POST localhost:8080/api/v1/auth/verify-email -H 'Content-Type: application/json' -H 'X-Client: mobile' \
  -d '{"email":"asha@example.com","code":"123456"}'
curl -s localhost:8080/api/v1/me -H "Authorization: Bearer <accessToken>"
```

Web clients send `X-Client: web` and receive the refresh token in the `avenza_rt` HttpOnly cookie instead. Refreshing with the cookie also requires `X-Requested-With: avenza-web`. See [AUTH_DESIGN](docs/AUTH_DESIGN.md).

## Endpoints

| Method | Path | Description |
|---|---|---|
| GET | `/api/v1/health` | Readiness: API and database status. 200 when healthy, 503 when the database is down. |
| GET | `/api/v1/health/live` | Liveness: process is up (no dependency checks) |
| GET | `/api/v1/docs` | Swagger UI (when `API_DOCS_ENABLED=true`) |
| GET | `/api/v1/docs/openapi.yaml` | Raw OpenAPI spec |
| POST | `/api/v1/auth/register` | Create a pending account and email a verification code (202) |
| POST | `/api/v1/auth/verify-email` | Verify the code; activates the account and starts a session |
| POST | `/api/v1/auth/resend-otp` | Resend a verification or reset code (202) |
| POST | `/api/v1/auth/login` | Sign in with email or phone and password |
| POST | `/api/v1/auth/refresh` | Rotate the refresh token (cookie or body) and issue a new access token |
| POST | `/api/v1/auth/logout` | Revoke the current session |
| POST | `/api/v1/auth/logout-all` | Revoke every session of the user (Bearer) |
| POST | `/api/v1/auth/forgot-password` | Email a reset code (202) |
| POST | `/api/v1/auth/reset-password` | Reset the password with the code; revokes all sessions |
| POST | `/api/v1/auth/change-password` | Change the password (Bearer); revokes other sessions |
| GET | `/api/v1/auth/invitations/{token}` | Preview an invitation |
| POST | `/api/v1/auth/invitations/accept` | Accept an invitation (an existing account needs its password or its own Bearer token) |
| GET | `/api/v1/me` | Current user (Bearer) |
| PATCH | `/api/v1/me` | Update name or phone (Bearer) |
| GET | `/api/v1/me/memberships` | Shops the user belongs to, with role, effective permissions and shop validity (Bearer) |
| GET | `/api/v1/admin/dashboard` | Platform stats: shop and customer counts, recent shops and activity (super admin) |
| GET | `/api/v1/admin/shops` | List shops: `q`, `status`, `sort`, `page`, `pageSize` (super admin) |
| POST | `/api/v1/admin/shops` | Onboard a shop and email the owner invitation (super admin) |
| GET | `/api/v1/admin/shops/{shopId}` | Shop detail with owner invitation state (super admin) |
| PATCH | `/api/v1/admin/shops/{shopId}` | Edit a shop, including validity dates (super admin) |
| POST | `/api/v1/admin/shops/{shopId}/suspend` | Suspend with a reason (super admin) |
| POST | `/api/v1/admin/shops/{shopId}/activate` | Reactivate a suspended shop (super admin) |
| POST | `/api/v1/admin/shops/{shopId}/resend-invite` | Resend the owner invitation (202, super admin) |
| GET | `/api/v1/admin/customers` | List customer accounts: `q`, `page`, `pageSize` (super admin) |
| GET | `/api/v1/admin/customers/{userId}` | Customer detail (super admin) |
| GET | `/api/v1/admin/settings` | Platform settings (super admin) |
| PATCH | `/api/v1/admin/settings` | Update platform settings (super admin) |
| GET | `/api/v1/admin/audit-logs` | Audit log, newest first, optional `shopId` (super admin) |
| GET | `/api/v1/shops/{shopId}` | Shop profile and settings (`shop.view`) |
| PATCH | `/api/v1/shops/{shopId}` | Edit profile, address, contact, location (`shop.update`) |
| PATCH | `/api/v1/shops/{shopId}/settings/tax` | GST and tax settings (`shop.settings.tax`) |
| PATCH | `/api/v1/shops/{shopId}/settings/invoice` | Invoice prefix, footer, terms (`shop.settings.invoice`) |
| PATCH | `/api/v1/shops/{shopId}/settings/marketplace` | Marketplace visibility and ordering options (`shop.update`) |
| PATCH | `/api/v1/shops/{shopId}/settings/payment` | Accepted payment modes, UPI ID, bank details (`shop.settings.payment`) |
| GET | `/api/v1/shops/{shopId}/settings/payment/qr` | Download the payment QR image (`shop.view`) |
| PUT | `/api/v1/shops/{shopId}/settings/payment/qr` | Upload the payment QR image, base64 JSON, at most 300 KB (`shop.settings.payment`) |
| DELETE | `/api/v1/shops/{shopId}/settings/payment/qr` | Remove the payment QR image (`shop.settings.payment`) |
| GET | `/api/v1/shops/{shopId}/employees` | List employees and pending invites (`staff.view`) |
| GET | `/api/v1/shops/{shopId}/employees/permission-options` | Permission toggles an owner can change (`staff.view`) |
| POST | `/api/v1/shops/{shopId}/employees` | Invite an employee by email (`staff.manage`) |
| PATCH | `/api/v1/shops/{shopId}/employees/{membershipId}` | Change an employee's permission toggles (`staff.manage`) |
| POST | `/api/v1/shops/{shopId}/employees/{membershipId}/disable` | Disable an employee (`staff.manage`) |
| POST | `/api/v1/shops/{shopId}/employees/{membershipId}/enable` | Re-enable an employee (`staff.manage`) |
| POST | `/api/v1/shops/{shopId}/employees/{membershipId}/resend-invite` | Resend an employee invitation (202, `staff.manage`) |
| GET | `/api/v1/shops/{shopId}/categories` | List categories with product counts: `status` (`catalog.view`) |
| POST | `/api/v1/shops/{shopId}/categories` | Create a category (`catalog.manage`) |
| PATCH | `/api/v1/shops/{shopId}/categories/{categoryId}` | Rename, reorder, archive or restore a category (`catalog.manage`) |
| GET | `/api/v1/shops/{shopId}/products` | Search products: `q`, `categoryId`, `status`, `stock=in\|low\|out`, `sort`, `page`, `pageSize` (`catalog.view`) |
| GET | `/api/v1/shops/{shopId}/products/lookup` | Exact barcode or SKU lookup: `code` (`catalog.view`) |
| POST | `/api/v1/shops/{shopId}/products` | Create a product with opening stock; blank SKU is generated (`catalog.manage`) |
| GET | `/api/v1/shops/{shopId}/products/{productId}` | Product with stock (`catalog.view`) |
| PATCH | `/api/v1/shops/{shopId}/products/{productId}` | Edit a product with its `version`; price/tax changes need `catalog.price.update` (`catalog.manage`) |
| POST | `/api/v1/shops/{shopId}/products/{productId}/deactivate` | Deactivate a product (`catalog.manage`) |
| POST | `/api/v1/shops/{shopId}/products/{productId}/activate` | Activate a product (`catalog.manage`) |
| POST | `/api/v1/shops/{shopId}/products/{productId}/stock-in` | Record received stock (`inventory.stock_in`) |
| POST | `/api/v1/shops/{shopId}/products/{productId}/adjust` | Adjust stock: damage, expiry, count or other (`inventory.adjust`) |
| GET | `/api/v1/shops/{shopId}/stock-movements` | Stock ledger: `productId`, `type`, `from`, `to`, `page`, `pageSize` (`inventory.view`) |
| GET | `/api/v1/shops/{shopId}/inventory/summary` | Product counts, units, low/out counts, stock value (`inventory.view`) |
| GET | `/api/v1/shops/{shopId}/inventory/low-stock` | Low and out-of-stock products, out first: `limit` (`inventory.view`) |
| GET | `/api/v1/shops/{shopId}/customers` | Search shop customers: `q` (name or phone), `hasBalance`, `sort`, `page`, `pageSize` (`customer.view`) |
| GET | `/api/v1/shops/{shopId}/customers/lookup` | Exact phone lookup for the POS: `phone` (`customer.view`) |
| POST | `/api/v1/shops/{shopId}/customers` | Create a shop customer; links an AVENZA account with the same verified phone (`customer.create`) |
| GET | `/api/v1/shops/{shopId}/customers/{customerId}` | Shop customer with stats and khata balance (`customer.view`) |
| PATCH | `/api/v1/shops/{shopId}/customers/{customerId}` | Edit a shop customer (`customer.manage`) |
| GET | `/api/v1/shops/{shopId}/customers/{customerId}/bills` | A customer's bills: `status`, `paymentStatus` (comma list), `page`, `pageSize` (`customer.view`) |
| POST | `/api/v1/shops/{shopId}/bills/preview` | Calculate a bill without saving it; lenient on payment, due and stock (`bill.create`) |
| POST | `/api/v1/shops/{shopId}/bills` | Create a bill: invoice number, stock, khata due, in one transaction; needs `Idempotency-Key` (`bill.create`) |
| GET | `/api/v1/shops/{shopId}/bills` | Search bills with a summary: `q`, `from`, `to`, `status`, `paymentStatus`, `paymentMethod`, `createdBy`, `sort` (`bill.view_own` or `bill.view_all`) |
| GET | `/api/v1/shops/{shopId}/bills/{billId}` | Full bill (invoice); own bills only without `bill.view_all` |
| POST | `/api/v1/shops/{shopId}/bills/{billId}/cancel` | Cancel a bill with a reason: restores stock, reverses the remaining due (`bill.cancel`) |
| GET | `/api/v1/shops/{shopId}/khata` | Khata accounts with a pending summary: `q`, `onlyPending`, `sort` (`khata.view`) |
| GET | `/api/v1/shops/{shopId}/khata/summary` | Total pending, customers with dues, collected this month (`khata.view`) |
| GET | `/api/v1/shops/{shopId}/customers/{customerId}/khata` | A customer's khata ledger, newest first (`khata.view`) |
| POST | `/api/v1/shops/{shopId}/customers/{customerId}/khata/debits` | Record a manual credit sale (`khata.manage`) |
| POST | `/api/v1/shops/{shopId}/customers/{customerId}/khata/payments` | Record a payment, against one bill or oldest dues first (`khata.manage`) |
| POST | `/api/v1/shops/{shopId}/khata/entries/{entryId}/reverse` | Reverse a manual debit or a payment once (`khata.manage`) |
| GET | `/api/v1/shops/{shopId}/dashboard` | Owner dashboard: sales, collections, customers, khata, stock, recent bills, daily sales, top products and customers (`report.view`) |
| GET | `/api/v1/shops/{shopId}/dashboard/me` | The caller's own bills today, this month, recent and 14 days (`bill.create`) |
| GET | `/api/v1/shops/{shopId}/reports/{sales,products,employees,payments,tax,inventory,khata}` | Reports for `?from&to` (default this month), JSON or `?format=csv` (`report.view`) |
| GET | `/api/v1/marketplace/shops/{shopId}/payment-qr` | Public payment QR image of a visible, active marketplace shop |

## Commands

| Command | What it does |
|---|---|
| `make run` | Run the API locally (loads `.env`) |
| `make build` | Build `bin/avenza-api` |
| `make test` | Unit tests with the race detector |
| `make test-integration` | Start Docker MongoDB and run integration tests |
| `make create-super-admin EMAIL=... NAME=...` | Create the platform super admin |
| `make docker-up` / `make docker-down` | Start / stop local MongoDB and Mailpit |
| `make cover` | Unit tests with coverage summary |
| `make lint` | golangci-lint |
| `make fmt` / `make vet` | Format / vet |
| `make check` | vet, lint and test (what CI runs) |
| `make docker-build` | Build the production image |

## Environment variables

Real environment variables override `.env`. Invalid configuration stops startup with a list of every problem.

| Variable | Default | Description |
|---|---|---|
| `APP_ENV` | `development` | `development`, `test`, `staging`, `production` |
| `APP_NAME` | `avenza-api` | Service name in logs and Mongo `appName` |
| `HTTP_HOST` | `0.0.0.0` | Bind address |
| `HTTP_PORT` | `8080` | Port |
| `HTTP_BODY_LIMIT_BYTES` | `1048576` | Max request body |
| `HTTP_READ_TIMEOUT` / `HTTP_WRITE_TIMEOUT` / `HTTP_IDLE_TIMEOUT` | `10s` / `15s` / `60s` | Server timeouts |
| `HTTP_SHUTDOWN_TIMEOUT` | `15s` | Graceful drain time on SIGTERM |
| `CORS_ALLOWED_ORIGINS` | `http://localhost:3000` | Comma-separated browser origins; `*` is rejected |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `console` (dev) / `json` (staging, prod) | Log encoding |
| `MONGO_URI` | **required** | MongoDB connection string. Treated as secret; never logged. |
| `MONGO_DB_NAME` | **required** | Database name |
| `MONGO_CONNECT_TIMEOUT` | `10s` | Startup connect and server-selection timeout |
| `MONGO_PING_TIMEOUT` | `2s` | Health-check ping timeout |
| `API_DOCS_ENABLED` | `true` (`false` in production) | Serve Swagger UI and the spec |
| `APP_WEB_ORIGIN` | `http://localhost:3000` | Public web app origin used in email links (`/invite/{token}`); must be https in production |
| `HTTP_TRUST_PROXY` | `false` | Take the client IP from `X-Forwarded-For` (set `true` on Render) |
| `HTTP_TRUSTED_PROXIES` | empty | Optional comma-separated proxy IPs/CIDRs to trust |
| `JWT_ACCESS_SECRET` | **required** (outside test) | HS256 signing key, at least 32 bytes. Secret. |
| `JWT_ACCESS_SECRET_PREVIOUS` | empty | Previous signing key during rotation; verification only. Secret. |
| `OTP_HMAC_SECRET` | **required** (outside test) | Key for hashing OTP codes, at least 32 bytes, different from the JWT key. Secret. |
| `SMTP_HOST` | `localhost` (dev); **required** elsewhere | SMTP server |
| `SMTP_PORT` | `1025` (dev) / `587` | SMTP port |
| `SMTP_TLS` | `none` (dev) / `starttls` | `none`, `starttls` or `tls`; `none` is rejected in production |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | empty | SMTP credentials; set both or neither. Secret. |
| `SMTP_TIMEOUT` | `15s` | Per-message send timeout |
| `EMAIL_FROM` | `no-reply@avenza.local` (dev); **required** elsewhere | Sender address |
| `EMAIL_FROM_NAME` | `AVENZA` | Sender display name |

## Conventions

- Success responses look like `{"data": ...}`, errors like `{"error": {"code", "message", "details?", "requestId"}}`. See [API_CONVENTIONS](docs/API_CONVENTIONS.md).
- Handler → service → repository. Business logic never goes in handlers, and database access never goes in services.
- Money is integer paise; tax is basis points. Every shop-scoped query filters by `shopId`.
- **Never commit `.env`** or any credentials.
