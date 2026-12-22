# AVENZA — API Conventions

These rules apply to every endpoint. The web app and the Flutter apps rely on them, so they change only by deliberate decision.

## Contract first

`api/openapi.yaml` is the contract. For every new or changed endpoint:

1. Update the OpenAPI spec (paths, request and response schemas, error codes, required permission).
2. Get the spec reviewed. Web and mobile can build against it immediately.
3. Implement it and add tests.

In non-production environments the running API serves Swagger UI at `/api/v1/docs` and the raw spec at `/api/v1/docs/openapi.yaml`.

## Versioning

- All routes live under `/api/v1`.
- **Additive changes** (new endpoints, new optional fields, new error codes) are allowed within v1.
- **Breaking changes** (removing or renaming a field, changing a type or meaning, making an optional input required) need `/api/v2`. Mobile apps in the field cannot be force-updated instantly.
- Clients **must ignore unknown response fields** and must handle unknown error codes as a generic error.

## URL design

| Area | Prefix | Example |
|---|---|---|
| Auth and account | `/auth`, `/me` | `POST /auth/login`, `GET /me/memberships` |
| Public marketplace | `/marketplace` | `GET /marketplace/shops?pinCode=110001` |
| Customer's own orders | `/orders` | `POST /orders`, `GET /orders/{orderId}` |
| Shop business data | `/shops/{shopId}/...` | `GET /shops/{shopId}/products`, `POST /shops/{shopId}/bills` |
| Platform admin | `/admin` | `POST /admin/shops`, `POST /admin/shops/{shopId}/suspend` |

- **Shop-scoped resources always carry `{shopId}` in the path.** This makes the active shop explicit (users can belong to several shops), and the tenant middleware authorises it before any handler runs. The PDF's illustrative routes without a shop ID (`GET /products`, `POST /bills`) are replaced by this rule.
- Paths are lowercase, kebab-case and plural (`/stock-movements`, `/audit-logs`). Path IDs are 24-character hex ObjectIds.
- **State transitions are explicit action endpoints**, not generic status patches:
  `POST /shops/{shopId}/orders/{orderId}/accept` · `/reject` · `/ready` · `/collect`,
  `POST /shops/{shopId}/bills/{billId}/cancel`, `POST /admin/shops/{shopId}/suspend`.
  Each action has one permission, one state-machine check and one audit entry.

## Methods and status codes

| Method | Use | Success |
|---|---|---|
| GET | read | 200 |
| POST | create | 201 with the created resource |
| POST | action (`/accept`, `/cancel`) | 200 with the updated resource |
| PATCH | partial update; omitted fields are unchanged | 200 with the updated resource |
| DELETE | remove (rare; most entities are archived) | 204 |

| Status | Meaning |
|---|---|
| 400 | malformed request or `validation_failed` |
| 401 | missing, invalid or expired access token |
| 403 | authenticated but not permitted |
| 404 | not found **or not visible to the caller**. The API never reveals that another shop's resource exists. |
| 409 | conflict with current state (duplicate SKU, invalid state transition, idempotency key reused) |
| 413 | body too large |
| 415 | wrong Content-Type |
| 422 | not used. Validation errors are 400 with `validation_failed`. |
| 429 | rate limited (includes `Retry-After`) |
| 500 | unexpected error (generic message; details only in the server logs) |
| 503 | dependency unavailable |

## Request format

- JSON bodies with `Content-Type: application/json`. Other content types get 415.
- Field names are camelCase.
- Body size limit: 1 MiB by default. Product images will be uploaded straight to object storage using signed parameters, so they don't pass through the API. The one exception is the shop payment QR image (M2): `PUT /shops/{shopId}/settings/payment/qr` takes `{contentType, dataBase64}` as JSON, the decoded image is at most 300 KB (PNG, JPEG or WebP, checked by magic bytes), and it is stored in MongoDB. Its base64 form fits within the 1 MiB limit.
- All input is validated with `validate` struct tags at the edge, then business rules are checked in services.

## Response format

Every response is JSON in the envelopes below, with one exception: report downloads (`GET /shops/{shopId}/reports/*?format=csv`, M5) return `text/csv; charset=utf-8` with `Content-Disposition: attachment; filename="avenza-{report}-{from}-to-{to}.csv"` (exposed through CORS). Errors on those requests are still the JSON error envelope.

Success:

```json
{ "data": { "id": "6762a1f0c2a4b5e8d9f01234", "name": "Sharma Kirana" } }
```

List:

```json
{
  "data": [ { "...": "..." } ],
  "meta": { "page": 1, "pageSize": 20, "totalItems": 134, "totalPages": 7 }
}
```

Error (the single shape for every error):

```json
{
  "error": {
    "code": "validation_failed",
    "message": "One or more fields are invalid.",
    "details": [
      { "field": "address.pinCode", "rule": "len", "message": "Must be exactly 6 characters." }
    ],
    "requestId": "y8xusZxIBvaE6jRS561dWFqlRgSvGDrTEVuoNitDxUI"
  }
}
```

- `code` is stable and machine-readable. Clients branch on it, never on `message`.
- `message` is safe to show to end users. It never contains stack traces, query text, hosts or secrets.
- `details` is optional and code-specific (field errors, the conflicting field, available stock).

### Error codes

| Code | Status |
|---|---|
| `bad_request` | 400 |
| `validation_failed` | 400 |
| `unauthorized` | 401 |
| `forbidden` | 403 |
| `not_found` | 404 |
| `method_not_allowed` | 405 |
| `conflict` | 409 |
| `payload_too_large` | 413 |
| `unsupported_media_type` | 415 |
| `rate_limited` | 429 |
| `internal_error` | 500 |
| `service_unavailable` | 503 |

Domain codes are added by modules and documented in the spec. In use: `invalid_credentials`, `email_not_verified`, `account_disabled`, `otp_invalid`, `otp_expired`, `otp_attempts_exceeded`, `otp_resend_cooldown`, `phone_taken`, `invitation_expired`, `shop_inactive`, `shop_expired`, `email_taken` (409: the email already has a membership in the shop), `invalid_state_transition` (409: for example suspending a suspended shop or disabling a disabled employee), `sku_taken`, `barcode_taken`, `category_name_taken` (409, details `[{field, rule: "unique", message}]`), `insufficient_stock` (409, details `{productId, available, reserved, requested}`), `idempotency_key_reused` (409), `product_inactive` (409, details `{productId}`: an inactive product on a bill), `customer_required_for_due` (400: a bill with a due needs a shop customer or a walk-in phone; details `[{field: "customer", rule: "required", message}]`), `amount_exceeds_balance` (409: a khata payment above what the customer owes, or above the named bill's due). Online orders (M6): `shop_not_accepting_orders` (409), `cannot_order_own_shop` (403: the caller is a member of the shop), `payment_mode_unavailable` (409: the mode is not enabled and filled in; details `[{field: "payment.mode"}]`), `delivery_unavailable` (409; details `[{field: "fulfilment"}]`), `product_unavailable` (409, details `{productId}`: unknown, inactive or hidden from the marketplace), `insufficient_stock` on order endpoints (409, details `{productId, available}` only, no reserved or requested counts), `invalid_state_transition` on order endpoints (409, details `{currentStatus, paymentStatus?, paymentMode?}`), `email_not_verified` (403) on customer endpoints.

A concurrent edit that keeps losing the optimistic-concurrency race on a shop returns `409 conflict`; the client can retry.

## Data types

| Type | Format |
|---|---|
| IDs | 24-character hex string |
| Timestamps | RFC 3339 in UTC: `2026-12-16T08:46:18Z` |
| Dates (no time) | `YYYY-MM-DD`, interpreted in the shop's timezone (Asia/Kolkata by default) |
| Money | integer **paise**, field suffix `Paise`: `"pricePaise": 4999`. Clients format for display only and never calculate authoritative totals. |
| Tax rates | basis points: `"taxRateBps": 1800` |
| Phone | E.164: `+919876543210` |
| Enums | lowercase snake_case strings |

## Pagination, filtering, sorting

- Offset pagination for tables: `?page=1&pageSize=20` (`pageSize` defaults to 20, maximum 100). The response has `meta` (`PageMeta`).
- Cursor pagination for long append-only feeds (stock movements, audit logs) once they need it: `?cursor=...&limit=50`, with `meta.nextCursor`.
- Filters are plain query params: `?status=active&categoryId=...&q=rice`.
- Sorting uses `?sort=-createdAt,name` (a `-` prefix means descending). Only whitelisted fields can be sorted on. The admin shop list (M2) accepts a single sort field; an unknown value is a `400 validation_failed` on `sort`.
- Free-text search is `?q=`, at most 100 characters, matched case-insensitively as a literal (regex characters are escaped).

## Authentication

- `Authorization: Bearer <access token>` on every protected request.
- Access tokens are short-lived JWTs. Refresh tokens rotate on every refresh. Web clients keep the refresh token in an httpOnly cookie; mobile clients store it in secure storage. See [AUTH_DESIGN.md](AUTH_DESIGN.md).
- Shop permissions are **not** in the token. They are resolved for each request from `memberships`, so a role change or deactivation takes effect immediately.
- The OpenAPI spec marks each endpoint's security requirement, who may call it (`x-auth: public | optional | user | super_admin`) and the shop permission it needs (`x-permission: bill.create`, or `null` when the route is not shop-scoped). `api/api_test.go` rejects operations without them, and the integration test `TestOpenAPIMatchesRoutes` fails when a mounted route is missing from the spec or the spec lists a route that is not mounted.

## Idempotency

- `POST /shops/{shopId}/bills` and `POST /orders` **require** an `Idempotency-Key` header: 1–128 visible ASCII characters, a client-generated UUID v4 recommended, one per logical attempt, reused on retries. A missing or malformed key is `400 validation_failed` on `Idempotency-Key`.
- Same key and same payload: the original result is returned (`201` with the bill as it is now, which may include khata payments or a cancellation since). The payload is compared by a SHA-256 hash of the parsed body, stored on the bill.
- Same key with a different payload: `409 idempotency_key_reused`.
- Keys are scoped per shop for bills and per customer for orders.

## Concurrency

- Products use optimistic concurrency (M3): every product carries `version`, and `PATCH /shops/{shopId}/products/{productId}` must send the version the client last read. A stale version gets `409 conflict`; reload and retry. Shop settings are versioned on the server and retried internally.
- Stock is never set from a client value. Clients send deltas and reasons, and the server applies them atomically.

## Request IDs

- Every response has an `X-Request-ID` header. Clients may send their own (up to 128 characters); otherwise the server generates one.
- The request ID appears in error bodies, every log line and audit entries. Support staff can ask users for it.

## Rate limiting

- Auth endpoints (login, OTP send and verify, password reset) are limited per IP and per account or email.
- On limit, the response is `429 rate_limited` with `Retry-After`.
- The initial implementation uses in-memory limits (single instance). Move to a shared store before running more than one API instance.

## CORS

- Only origins listed in `CORS_ALLOWED_ORIGINS` are allowed. A wildcard is rejected at startup.
- Credentials are allowed (needed for the refresh cookie).
- Allowed headers: `Authorization`, `Content-Type`, `X-Request-ID`, `Idempotency-Key`, `X-Client`, `X-Requested-With`. Exposed: `X-Request-ID`, `Retry-After`.
