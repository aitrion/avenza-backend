# AVENZA — Authentication & Session Design

> **Status: implemented in M1** (`internal/auth`, `internal/user`, `internal/membership`, `internal/invitation`, `internal/audit`). The API contract below is the one in `avenza/V1_BUILD_SPEC.md`; `api/openapi.yaml` is the authoritative copy.

## Goals

- One identity per person across customer, staff and platform-admin use.
- One login page: email **or** phone plus password (D3).
- Short-lived access tokens; revocable, rotating refresh sessions.
- Email verification by OTP before a customer can sign in (D4).
- Behaviour that resists abuse (enumeration, brute force, OTP spam) and leaks nothing in logs.
- The same API for web and Flutter, with secure token storage on each.

## Tokens

| | Access token | Refresh token |
|---|---|---|
| Format | JWT, HS256 (`JWT_ACCESS_SECRET`), `kid` header | 256-bit random, opaque (base64url) |
| Lifetime | 15 minutes | 30 days sliding, 90 days absolute per family |
| Stored server-side | no | yes, `sessions.tokenHash` = SHA-256(token) |
| Web storage | memory only | httpOnly cookie `avenza_rt` |
| Mobile storage | memory | Keychain / Keystore (`flutter_secure_storage`) |

**Access token claims:** `sub` (userId), `sid` (session family ID), `pr` (platform role, if any), `iss` (`avenza-api`), `aud` (`avenza`), `iat`, `exp`. **Shop roles are not in the token.** Memberships are checked on each shop-scoped request, so permission changes apply immediately.

**Signing key rotation:** the `kid` is derived from the key (first 8 bytes of its SHA-256, hex). Set `JWT_ACCESS_SECRET_PREVIOUS` to the old key during a rotation: the server verifies with both, and signs only with the current one. Remove it after 15 minutes.

### Refresh cookie

`avenza_rt`, `HttpOnly`, `Secure` outside `development`, `SameSite=Lax`, `Path=/api/v1/auth`, `Max-Age` = the session's remaining sliding lifetime. Cleared on logout.

Clients send `X-Client: web` or `X-Client: mobile`. For `mobile`, the refresh token is returned in the response body (`refreshToken`) and no cookie is set; the mobile app sends it back as `{"refreshToken": "..."}`. Any other client gets the cookie.

### Refresh rotation and reuse detection

1. Every refresh inserts a **new** session document in the same family and marks the old one `replacedBy`.
2. If an already-rotated token is presented again more than 10 seconds after its rotation (a sign of theft), **the whole family is revoked**, the user must log in again, and `auth.refresh_reuse_detected` is audited. Within those 10 seconds the request just fails with 401, so two browser tabs refreshing at the same moment don't log the user out.
3. Logout revokes the current family. "Log out everywhere" revokes all of the user's sessions. Password reset revokes all sessions; password change revokes all except the current family.
4. Refresh fails for a user who is not `active`.

### Web cookie and deployment

The web app proxies `/api/v1/*` to the Go API (Netlify rewrite), so the cookie is first-party. Calling the Render URL directly from a browser would make it third-party and break refresh in Safari.

**CSRF:** cookie-based refresh requires the header `X-Requested-With: avenza-web`, which a cross-site form cannot send; `SameSite=Lax` blocks cross-site POSTs anyway. Every other endpoint uses Bearer tokens, which browsers never attach automatically.

## Passwords

- argon2id (`golang.org/x/crypto/argon2`), OWASP baseline parameters (m=19 MiB, t=2, p=1), 16-byte salt, encoded in PHC format so parameters can be upgraded; an outdated hash is re-hashed on the next successful login.
- At most 4 hashes per CPU run at once, so a login flood cannot exhaust memory.
- Length 8–128 characters. No composition rules. Common passwords are rejected (`validation_failed`, rule `common`).
- Login always runs a hash comparison, using a dummy hash for unknown identifiers, so response timing doesn't reveal whether an account exists. Registration hashes the password even when the email already exists, for the same reason.

## Login identifier

`identifier` is an email (contains `@`, lowercased) or a phone number. Phones are accepted as a 10-digit Indian number (`9876543210`, optionally with spaces, dashes, a leading `0` or `91`) or E.164 (`+919876543210`), and normalised to E.164 (D5). Anything else fails as `invalid_credentials`.

After the password is verified: `pending_verification` → `403 email_not_verified`; `disabled` → `403 account_disabled`. These are only revealed to someone who knows the password.

## Email OTP

| Rule | Value |
|---|---|
| Code | 6 digits from `crypto/rand` |
| Storage | HMAC-SHA256(purpose, email, code; `OTP_HMAC_SECRET`). The plain code is never stored or logged. |
| Expiry | 10 minutes |
| Attempts | 5 per code, then `otp_attempts_exceeded` and a new code must be requested |
| Resend cooldown | 60 seconds (`429 otp_resend_cooldown` with `Retry-After` on `/auth/resend-otp`) |
| Send cap | 5 per email per hour (counted in the database), 20 per IP per hour |
| Comparison | constant time |
| Single use | `consumedAt` set atomically: `updateOne({_id, consumedAt: null}, ...)` |
| Newest only | only the most recent code for an email and purpose is accepted |

Purposes are `verify_email` and `reset_password`. A code for one purpose never works for the other.

**Email delivery:** SMTP. Locally, Docker Compose runs **Mailpit** (SMTP `localhost:1025`, inbox at <http://localhost:8025>). Gmail SMTP is acceptable for development only. Production needs a transactional provider with SPF and DKIM on an AVENZA-owned sender domain. Emails are sent after the database write; a delivery failure is logged (without the code) and the user can resend.

## Registration

`POST /auth/register {name, email, phone, password}`:

- New email: create the user as `pending_verification` and send a `verify_email` code.
- Email belongs to an unverified account: replace its name, phone and password with the new ones (the latest registrant wins, so nobody can squat an address) and send a new code.
- Email belongs to a verified account: send a "you already have an account" email. The response is the same `202` in every case.
- A phone already used by another account fails with `409 phone_taken`. (Phones are not secret here: `PATCH /me` already reveals the same.)

`POST /auth/verify-email` marks the email verified, activates the account and signs the user in.

## Password reset

`POST /auth/forgot-password` always returns 202. For an existing account that is not disabled, it sends a `reset_password` code. `POST /auth/reset-password` sets the new password, verifies the email if it was not yet verified (the code proves ownership), revokes every session and audits `auth.password_reset`.

## Invitations (owner and employee accounts)

Invitations are created by the shop onboarding and employee features (M2) through `invitation.Service.Create`; there is no public create endpoint.

- The token is 256-bit random, sent only in the email link `${APP_WEB_ORIGIN}/invite/{token}`, and stored as SHA-256. 7-day expiry, single use. A newer invitation for the same shop and email revokes older pending ones.
- `GET /auth/invitations/{token}` previews it: `{email, shopName, role, userExists, name?}`. `userExists` is true only for a **verified** account. Request logs record the route pattern, never the token.
- `POST /auth/invitations/accept {token, name?, phone?, password?}`:
  - No verified account for the email: `name` and `password` are required. The account is created (or an unverified one is taken over, replacing its password) as `active` with the email verified, since the link proves ownership.
  - Verified account: the caller must prove ownership. Either send the existing account's `password` (checked with the same per-IP limit and 10-failure lockout as login; a wrong one gives `401 invalid_credentials`), or call with a valid `Authorization: Bearer` token of that same account. **The token alone never signs anyone in.** Then the membership is added.
  - The optional phone (from the body, or from the invitation) is set when the account has none.
  - The membership is created or reactivated with the invited role, and `invitation.accepted` is audited.
  - The token is consumed atomically before the account changes; if a later step fails, the consumption is undone so the link still works.

## Enumeration resistance

- `POST /auth/register` with an existing email returns the same response as a new registration.
- `POST /auth/forgot-password` and `POST /auth/resend-otp` return 202 whether or not the account exists. The resend cooldown applies to every address, existing or not.
- `POST /auth/login` returns `invalid_credentials` for an unknown identifier and a wrong password alike.
- `POST /auth/verify-email` and `/auth/reset-password` return `otp_invalid` when no code exists.

## Rate limits

In memory, single instance. `429 rate_limited` with `Retry-After` (seconds).

| Endpoint | Per IP | Per account or email |
|---|---|---|
| login | 20 / 15 min | 10 failures / 15 min, then a 15-minute lock (audited `auth.login_locked`) |
| register | 10 / hour | — |
| OTP send (register, resend, forgot) | 20 / hour | 5 / hour (database), 60 s cooldown |
| OTP verify (verify-email, reset-password) | 30 / 15 min | 5 attempts per code |
| invitation preview and accept | 30 / 15 min | existing-account password: login's limits and lockout |
| refresh | 60 / min | — |
| change-password | — | 10 / 15 min per user |

Behind a proxy, set `HTTP_TRUST_PROXY=true` so the client IP comes from `X-Forwarded-For` (private and loopback hops are skipped). Move limits to a shared store before running more than one instance.

## API contract

Base `/api/v1`. Envelopes and errors per [API_CONVENTIONS.md](API_CONVENTIONS.md).

```
User        = { id, name, email, phone|null, emailVerified, platformRole: null|"super_admin",
                status: "pending_verification"|"active"|"disabled", createdAt }
AuthSession = { accessToken, expiresIn, user, refreshToken? (mobile only) }
Membership  = { shopId, shopName, role: "owner"|"employee", permissions: string[],
                shopStatus: "active"|"suspended"|"pending_setup", shopValid }
```

| Method & path | Auth | Body | Success | Notable errors |
|---|---|---|---|---|
| `POST /auth/register` | — | `{name, email, phone, password}` | 202 `{data:{otpSent:true}}` | `validation_failed`, `phone_taken` (409), `rate_limited` |
| `POST /auth/verify-email` | — | `{email, code}` | 200 `AuthSession` + cookie | `otp_invalid`, `otp_expired`, `otp_attempts_exceeded`, `account_disabled` |
| `POST /auth/resend-otp` | — | `{email, purpose}` | 202 `{data:{otpSent:true}}` | `otp_resend_cooldown` (429), `rate_limited` |
| `POST /auth/login` | — | `{identifier, password}` | 200 `AuthSession` + cookie | `invalid_credentials` (401), `email_not_verified` (403), `account_disabled` (403), `rate_limited` |
| `POST /auth/refresh` | cookie + `X-Requested-With: avenza-web` (no body or Content-Type needed), or body `{refreshToken}` | — | 200 `AuthSession` (rotated) | `unauthorized` |
| `POST /auth/logout` | cookie or body | — | 204, clears cookie | — |
| `POST /auth/logout-all` | Bearer | — | 204, clears cookie | — |
| `POST /auth/forgot-password` | — | `{email}` | 202 | `rate_limited` |
| `POST /auth/reset-password` | — | `{email, code, newPassword}` | 204 | `otp_invalid`, `otp_expired`, `otp_attempts_exceeded` |
| `POST /auth/change-password` | Bearer | `{currentPassword, newPassword}` | 204 | `invalid_credentials` (400) |
| `GET /auth/invitations/{token}` | — | — | 200 `{email, shopName, role, userExists, name?}` | `not_found`, `invitation_expired` (400) |
| `POST /auth/invitations/accept` | — (optional Bearer) | `{token, name?, phone?, password?}`: new account needs `name` + `password`; existing account needs its `password` or a Bearer token of that account | 200 `AuthSession` + cookie | `not_found`, `invitation_expired`, `validation_failed`, `invalid_credentials` (401), `phone_taken`, `account_disabled`, `rate_limited` |
| `GET /me` | Bearer | — | 200 `User` | — |
| `PATCH /me` | Bearer | `{name?, phone?}` (`phone: ""` removes it) | 200 `User` | `phone_taken` (409) |
| `GET /me/memberships` | Bearer | — | 200 `Membership[]` | — |

`invalid_credentials` from `change-password` is a 400, not a 401, so a client's "refresh on 401" logic doesn't fire.

**Where the web app sends a user after login:** `platformRole == "super_admin"` → `/platform-admin`; else one or more memberships → `/business` (one shop → `/business/{shopId}`, several → shop picker); else → `/account`.

## Authorisation middleware

```go
protected := api.Group("", authMW.Authenticate)                         // JWT → principal in context (401)
admin := api.Group("/admin", authMW.Authenticate, authMW.RequirePlatformRole("super_admin"))
shop := api.Group("/shops/:shopId", authMW.Authenticate, tenant.TenantContext)
shop.Post("/bills", membership.RequirePermission(membership.PermBillCreate), billing.Create)
```

`TenantContext` loads the caller's **active** membership for `:shopId` (none → 404), then the shop (missing → 404), then checks status and validity dates (`403 shop_inactive` / `403 shop_expired`), and stores the tenant (shop ID, role, effective permissions) in the request context. `Authenticate` is stateless: a disabled user's access token keeps working for at most 15 minutes, but refresh fails at once.

## Logging and audit

- Never logged: passwords, OTPs, access or refresh tokens, invitation tokens, password hashes, request bodies.
- Audited (`audit_logs`, with the request ID): password change and reset, refresh-token reuse, login lockout, invitation acceptance, Super Admin creation.

## Super Admin

The first Super Admin is created with `go run ./cmd/admin create-super-admin --email ... --name ...` (or `make create-super-admin`). The password is prompted without echo, or read from `ADMIN_PASSWORD`. Running it again for the same Super Admin does nothing; it refuses if the email belongs to a non-admin account.

## Secrets (environment)

`JWT_ACCESS_SECRET` and `OTP_HMAC_SECRET` (each at least 32 bytes, required outside `test`), optional `JWT_ACCESS_SECRET_PREVIOUS`, and the SMTP settings. All are validated at startup.
