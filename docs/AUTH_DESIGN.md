# AVENZA — Authentication & Session Design

> **Status: design only. Nothing here is implemented yet.** Implementation is phase 3 (Identity & permissions) and starts after this design is approved.

## Goals

- One identity per person across customer, staff and platform-admin use.
- Short-lived access tokens; revocable, rotating refresh sessions.
- Email verification by OTP before ordering or accepting a shop role.
- Behaviour that resists abuse (enumeration, brute force, OTP spam) and leaks nothing in logs.
- The same API for web and Flutter, with secure token storage on each.

## Tokens

| | Access token | Refresh token |
|---|---|---|
| Format | JWT, HS256 (`JWT_ACCESS_SECRET`) | 256-bit random, opaque (base64url) |
| Lifetime | 15 minutes | 30 days sliding, 90 days absolute per family |
| Stored server-side | no | yes, `sessions.tokenHash` = SHA-256(token) |
| Web storage | memory only | httpOnly, Secure cookie, path `/api/v1/auth` |
| Mobile storage | memory | Keychain / Keystore (`flutter_secure_storage`) |

**Access token claims:** `sub` (userId), `sid` (session ID), `pr` (platform role, if any), `iss`, `aud`, `iat`, `exp`. **Shop roles are not in the token.** Memberships are checked for each request, so permission changes apply immediately.

**Signing key rotation:** tokens carry a `kid` header. During rotation the server verifies with both the current and the previous key, and only the current key signs.

### Refresh rotation and reuse detection

1. Every refresh issues a **new** refresh token and marks the old one `replacedBy`.
2. If an already-rotated token is presented again (a sign of theft), **the whole session family is revoked** and the user must log in again. The event is logged.
3. Logout revokes the current session. "Log out everywhere" revokes all of the user's sessions.
4. Disabling a user revokes all sessions.

### Web cookie and deployment

The refresh cookie only works reliably if the browser sees the API as **same-site**. Safari and other browsers block third-party cookies. Options:

- **Recommended:** the Next.js app proxies `/api/*` to the Go API (rewrites or route handlers), so the cookie is first-party.
- Alternatively, serve both from one registrable domain (`avenza.in` and `api.avenza.in`) with `SameSite=Lax`.

`avenza.netlify.app` with `avenza-api.onrender.com` would be cross-site and break the cookie. This must be decided in the web foundation phase.

CSRF: the refresh endpoint relies on `SameSite` plus requiring a custom header (`X-Requested-With: avenza-web`). Every other endpoint uses Bearer tokens, which browsers never attach automatically.

## Passwords

- argon2id (`golang.org/x/crypto/argon2`), OWASP baseline parameters (m=19 MiB, t=2, p=1), with a per-hash salt. Parameters are encoded in the hash so they can be upgraded on login.
- Length 8–128. No composition rules. Reject the top common passwords list.
- Login always runs a hash comparison, using a dummy hash for unknown emails, so response timing doesn't reveal whether an account exists.

## Email OTP

| Rule | Value |
|---|---|
| Code | 6 digits from `crypto/rand` |
| Storage | HMAC-SHA256(code, `OTP_HMAC_SECRET`). The plain code is never stored or logged. |
| Expiry | 10 minutes |
| Attempts | 5 per code, then the code is dead and a new one must be requested |
| Resend cooldown | 60 seconds |
| Send cap | 5 per email per hour, 20 per IP per hour |
| Comparison | constant time |
| Single use | `consumedAt` is set atomically: `updateOne({_id, consumedAt: null, ...})` |

Purposes are `verify_email` and `reset_password`. A code for one purpose never works for the other.

**Email delivery:** Gmail SMTP is acceptable for local development only. Production needs a transactional provider with SPF and DKIM on an AVENZA-owned sender domain. Gmail rewrites the `From` address and has low sending limits.

## Enumeration resistance

- `POST /auth/register` with an existing email returns the same response as a new registration ("check your email"). The email sent says "you already have an account".
- `POST /auth/forgot-password` always returns 202.
- `POST /auth/login` returns `invalid_credentials` for both an unknown email and a wrong password.

## Rate limits (initial)

| Endpoint | Per IP | Per account or email |
|---|---|---|
| login | 20 / 15 min | 10 / 15 min, then a 15-minute lock |
| register | 10 / hour | — |
| OTP send | 20 / hour | 5 / hour |
| OTP verify | 30 / 15 min | 5 per code |
| refresh | 60 / min | — |

The first implementation stores limits in memory (single instance). Move to a shared store before running more than one instance.

## API contract (planned)

| Method & path | Auth | Body | Success | Notable errors |
|---|---|---|---|---|
| `POST /auth/register` | — | `{name, email, password}` | 202 `{data: {otpSent: true}}` | `validation_failed`, `rate_limited` |
| `POST /auth/verify-email` | — | `{email, code}` | 200 `{data: {accessToken, expiresIn, user}}` + refresh | `otp_invalid`, `otp_expired`, `otp_attempts_exceeded` |
| `POST /auth/resend-otp` | — | `{email, purpose}` | 202 | `otp_resend_cooldown`, `rate_limited` |
| `POST /auth/login` | — | `{email, password}` | 200 `{data: {accessToken, expiresIn, user}}` + refresh | `invalid_credentials`, `email_not_verified`, `account_disabled` |
| `POST /auth/refresh` | refresh | mobile: `{refreshToken}`; web: cookie | 200 new access + rotated refresh | `unauthorized` (expired, revoked, reused) |
| `POST /auth/logout` | refresh | as above | 204 | — |
| `POST /auth/logout-all` | Bearer | — | 204 | — |
| `POST /auth/forgot-password` | — | `{email}` | 202 | `rate_limited` |
| `POST /auth/reset-password` | — | `{email, code, newPassword}` | 204 (revokes all sessions) | `otp_invalid`, `otp_expired` |
| `POST /auth/change-password` | Bearer | `{currentPassword, newPassword}` | 204 (revokes other sessions) | `invalid_credentials` |
| `POST /auth/invitations/accept` | — | `{token, name?, password?}` | 200 tokens | `not_found`, `invitation_expired` |
| `GET /me` | Bearer | — | 200 profile | — |
| `GET /me/memberships` | Bearer | — | 200 `[{shopId, shopName, role, permissions}]` | — |

For mobile clients, `refreshToken` is also returned in the response body. Clients identify themselves with the `X-Client: web | mobile` header.

## Authorisation middleware (planned)

```go
api.Use(auth.Authenticate)                                  // JWT → user in context (401 on failure)
shops := api.Group("/shops/:shopId", membership.TenantContext) // active membership + shop not suspended (404/403)
shops.Post("/bills", membership.Require("bill.create"), billing.Create)
admin := api.Group("/admin", auth.RequirePlatformRole("super_admin"))
```

## Logging and audit

- Never logged: passwords, OTPs, access or refresh tokens, password hashes, full request bodies.
- Audited: login failures above the threshold, refresh-token reuse, password changes and resets, session revocation, invitation acceptance, role changes.

## Secrets (environment)

`JWT_ACCESS_SECRET` (at least 32 bytes), `OTP_HMAC_SECRET` (at least 32 bytes), plus SMTP and provider credentials. All are validated at startup when the auth module is enabled.
