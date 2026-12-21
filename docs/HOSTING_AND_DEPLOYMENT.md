# AVENZA — Hosting & Deployment Plan

## Goal: ₹0/month to start

Initial development and a small pilot (2–3 shops) run on free tiers and platform-provided subdomains. Once real shops depend on AVENZA, we move to reliable paid hosting **without rewriting the application**. The code is already container-based and configured entirely through environment variables.

> Free-tier limits change. Recheck each provider's current terms before relying on them. The figures below are from the founder's plan (December 2026).

## Starting setup

| Component | Platform | Starting cost | Notes |
|---|---|---|---|
| Web (customer, business, admin) | **Netlify Free** | ₹0 | About 300 monthly credits. One Next.js app serves all three areas. |
| Go API | **Render Free** (Docker web service) | ₹0 | **Sleeps after about 15 minutes idle; takes about a minute to wake.** |
| Database | **MongoDB Atlas M0** | ₹0 | 512 MB storage, shared tier, replica set (transactions supported) |
| Product and shop images | **Cloudinary Free** | ₹0 within limits | Monthly usage credits. Uploaded directly from clients with signed parameters. |
| Email OTP and notifications | Free-tier transactional email provider | ₹0 within quota | Sender domain verification needed. Gmail SMTP is for local development only. |
| Source and CI | **GitHub** (`aitrion` org) + GitHub Actions | ₹0 | Public repos |
| API testing | **Postman** | ₹0 | Import `api/openapi.yaml` to generate a collection |
| Domain | Platform subdomains | ₹0 | A custom `.in` domain costs money; add it later |

## Deployment URLs (live)

| Service | URL |
|---|---|
| Web app | `avenza-app.netlify.app` (customer at `/`, business at `/business`, admin at `/platform-admin`) |
| API | `avenza-backend-8k98.onrender.com` (Render service `avenza-backend`; `avenza-api` and `avenza-backend` subdomains were taken, so Render added a suffix) |
| Database | MongoDB Atlas (private connection string) |

`avenza.netlify.app` was not available (reserved on Netlify), so the web app lives at **`avenza-app.netlify.app`**. A custom domain will replace both later.

**One web app, not three.** Separate sites (`avenza-business.netlify.app`, `avenza-admin.netlify.app`) are possible, but one Next.js app with separate route areas is recommended initially:

- one build, one deploy, one set of credits;
- shared components and API client;
- the refresh-token cookie works across all areas.

The areas can be split into separate sites later if needed.

## How the pieces connect

```
Browser ──HTTPS──▶ avenza-app.netlify.app  (Next.js)
                     │  /api/v1/*  rewrite (proxy)
                     ▼
                  avenza-backend-8k98.onrender.com  (Go API, Docker)
                     │
                     ├──▶ MongoDB Atlas M0
                     ├──▶ Cloudinary (signed upload parameters only; images go browser → Cloudinary)
                     └──▶ Email provider
Flutter app ──HTTPS──▶ avenza-backend-8k98.onrender.com  (direct; no cookies, so no proxy needed)
```

**Why the web app proxies `/api`:** `netlify.app` and `onrender.com` are different sites, so browsers (Safari in particular) block the API's refresh-token cookie if the browser calls Render directly. Proxying through Netlify makes the API same-origin for the browser. See [AUTH_DESIGN.md](AUTH_DESIGN.md).

## Backend on Render

| Setting | Value |
|---|---|
| Service type | Web Service, Docker runtime, built from the repo `Dockerfile` |
| Branch | `main` (production). Optional preview service from `dev`. |
| Health check path | `/api/v1/health/live` (does not depend on the database) |
| Region | Singapore (closest available to India) |

Environment variables are set in the Render dashboard, never in the repo:

```
APP_ENV=production
MONGO_URI=<Atlas SRV URI for the production user>
MONGO_DB_NAME=avenza
CORS_ALLOWED_ORIGINS=https://avenza-app.netlify.app
API_DOCS_ENABLED=false
LOG_LEVEL=info
APP_WEB_ORIGIN=https://avenza-app.netlify.app
HTTP_TRUST_PROXY=true
JWT_ACCESS_SECRET=<openssl rand -base64 48>
OTP_HMAC_SECRET=<openssl rand -base64 48, different value>
SMTP_HOST=<email provider SMTP host>
SMTP_PORT=587
SMTP_TLS=starttls
SMTP_USERNAME=<provider username>
SMTP_PASSWORD=<provider password or API key>
EMAIL_FROM=<verified sender address>
EMAIL_FROM_NAME=AVENZA
# later phases: Cloudinary keys
```

**M1 deploy note.** The API refuses to start in production without the two auth secrets, an SMTP host, `EMAIL_FROM` and an https `APP_WEB_ORIGIN`. The browser reaches the API through the Netlify `/api/*` rewrite, so set `HTTP_TRUST_PROXY=true` and confirm after the first deploy that the client IP in request logs is the real client and not a proxy address; per-IP rate limits depend on it (see the known risks in [DEVELOPMENT_ROADMAP](DEVELOPMENT_ROADMAP.md)). Create the first super admin by running `go run ./cmd/admin create-super-admin` from a trusted machine with the production `MONGO_URI` in the environment (never committed).

The live service was created in the Render dashboard. [`render.yaml`](../render.yaml) (a Render Blueprint) records the same settings, so the service can be recreated from it. Render's default port is 10000, so the Blueprint sets `HTTP_PORT=10000`. `MONGO_URI` and the other secrets (auth keys and SMTP credentials) are marked `sync: false`: Render asks for them when the Blueprint is created, and they are never stored in the repo.

**Version reported by the API.** `GET /api/v1/health` and the startup log show the deployed commit (for example `"version":"22f1003"`). The API reads it from `RENDER_GIT_COMMIT`, which Render sets at runtime, and shortens it to 7 characters. A version injected at build time (`-ldflags "-X main.version=..."`) takes precedence, and local runs report `dev`. To see which commit is live, open `/api/v1/health`.

## Web on Netlify

| Setting | Value |
|---|---|
| Repository | `aitrion/avenza-web`, linked through the Netlify GitHub app on the `aitrion` org |
| Branch | `main` (production, auto-deploys on every merge); deploy previews for PRs |
| Build | `npm run build`, publish directory `.next`, Node version from the repo's `.nvmrc` (22) |
| Next.js runtime | Site plugin `@netlify/plugin-nextjs`, pinned to major version 5. **Required** (see below). |
| Env | `API_ORIGIN=https://avenza-backend-8k98.onrender.com` (server-only, read at build time by the rewrite; set for all deploy contexts) |
| Visitor access | Production is public; deploy previews and deploy permalinks require a Netlify team login |

**Keep the Next.js runtime plugin installed.** `netlify deploy --build` from the CLI adds the runtime automatically, but builds triggered from GitHub do not. Without the plugin, a GitHub build publishes the `.next` folder as static files and every page returns 404, even though Netlify reports the deploy as ready. This happened once while linking the repo on 2026-12-16 and was rolled back within about 2 minutes.

**Rolling back.** In the Netlify dashboard, open **Deploys**, choose the last good deploy and click **Publish deploy**. To try a build without risking production, first lock the current deploy (**Stop auto publishing**), let the new build finish, check it, then publish it and unlock.

## Database on Atlas

- Use a **dedicated AVENZA Atlas project and M0 cluster**, separate from other projects. Development currently uses an `avenza_dev` database on a shared cluster; move before the pilot.
- Create separate database users for `avenza_dev` and production, with `readWrite` on their own database only.
- **Network access:** Render's free tier has no static outbound IP, so Atlas must allow `0.0.0.0/0`. Compensate with strong, unique credentials and least-privilege users. Restrict IPs once on paid hosting with static egress.
- M0 has no automated backups. Schedule a manual `mongodump` before the pilot.

## Free-tier risks and mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| Render sleeps after about 15 minutes idle; about a minute to wake | The first request after idle is slow. **Not acceptable for all-day POS.** The Netlify proxy can time out during a cold start. | Use it for development and demos only; warm the API before demos; move the API to an always-on paid instance **before shops depend on it** |
| Atlas M0 limits (512 MB, shared, no backups) | Storage ceiling, variable performance | Monitor size; manual backups; upgrade before scaling |
| Netlify credit limits | Site paused when credits run out | Monitor usage; keep builds lean |
| Email free quotas and deliverability | OTPs may go to spam or hit caps | Verified sender domain (SPF, DKIM); monitor bounces |
| `0.0.0.0/0` on Atlas | Larger attack surface | Strong credentials, least privilege, rotate on any leak |

**Promise to shops:** free hosting is for development and pilot testing. We do not promise uninterrupted service on sleeping free instances.

## Things that will cost money later

A custom `.in` domain, an always-on API instance, an Atlas dedicated tier with backups, SMS OTP, payment gateway fees, production email volume, monitoring and alerting, and app-store developer accounts.

## Deferred until needed

| Item | When |
|---|---|
| **Redis** | When we need shared rate limiting across more than one API instance, caching or temporary data. Until then, rate limits are in-memory on a single instance. |
| Separate staging environment | Before the pilot |
| Error monitoring and uptime alerts | Before the pilot |
| CD (auto-deploy from GitHub Actions) | Not needed yet: Render and Netlify both auto-deploy when `main` changes. Revisit if deploys must wait for extra checks. |

## Phase 1 deploy checklist ("working application online")

- [ ] Dedicated Atlas project and M0 cluster, users for dev and production, network access
- [x] Render web service from `aitrion/avenza-backend` (`main`), env vars set, health check green
- [x] Netlify site from `aitrion/avenza-web` (`main`), `API_ORIGIN` set
- [x] Netlify linked to GitHub for auto-deploy, Next.js runtime plugin installed
- [x] API reports the deployed commit on `/api/v1/health`
- [x] `https://avenza-app.netlify.app/status` shows the API and database as healthy through the proxy
- [x] Release PRs `dev` → `main` for backend and web
