# avenza-backend

The Go API for **AVENZA**: a multi-shop retail platform combining POS billing, inventory and a local pickup marketplace. One modular-monolith API serves the Next.js web app (customer, business, platform admin) and the Flutter mobile apps.

> **Status:** engineering foundation only. Business modules (auth, shops, catalogue, inventory, billing, orders) are planned. See [docs/DEVELOPMENT_ROADMAP.md](docs/DEVELOPMENT_ROADMAP.md).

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
| [DEVELOPMENT_ROADMAP](docs/DEVELOPMENT_ROADMAP.md) | Phases, status, dependencies, open decisions |
| [HOSTING_AND_DEPLOYMENT](docs/HOSTING_AND_DEPLOYMENT.md) | ₹0 hosting plan (Netlify, Render, Atlas M0, Cloudinary), URLs, free-tier risks, deploy checklist |

## Project layout

```
cmd/api/                 entrypoint and graceful shutdown
api/openapi.yaml         API contract (embedded and served in non-production)
internal/platform/       config, database, logger, httpx (errors/responses/validation), middleware
internal/server/         Fiber app assembly and route mounting
internal/health/         health endpoints
tests/integration/       tests against real MongoDB (build tag: integration)
docs/                    product and engineering docs
```

## Getting started

### Prerequisites

- Go 1.27+
- Docker (for local MongoDB and image builds)
- golangci-lint v2 (`brew install golangci-lint`)

### 1. Configure

```bash
cp .env.example .env
```

The defaults point at local Docker MongoDB. To use Atlas, set `MONGO_URI` to your `mongodb+srv://` URI. Always use a dedicated database name such as `avenza_dev`.

### 2. Run

```bash
make docker-up      # start MongoDB (single-node replica set) on localhost:27017
make run            # start the API on http://localhost:8080
```

Or run everything in containers:

```bash
make docker-up-all  # MongoDB + API image (uses local MongoDB, not the .env URI)
make docker-down
```

### 3. Check it

```bash
curl -s localhost:8080/api/v1/health
# {"data":{"status":"ok","version":"dev","uptimeSeconds":3,"checks":{"database":{"status":"up","latencyMs":1}}}}
```

API docs: <http://localhost:8080/api/v1/docs>

## Endpoints

| Method | Path | Description |
|---|---|---|
| GET | `/api/v1/health` | Readiness: API and database status. 200 when healthy, 503 when the database is down. |
| GET | `/api/v1/health/live` | Liveness: process is up (no dependency checks) |
| GET | `/api/v1/docs` | Swagger UI (when `API_DOCS_ENABLED=true`) |
| GET | `/api/v1/docs/openapi.yaml` | Raw OpenAPI spec |

## Commands

| Command | What it does |
|---|---|
| `make run` | Run the API locally (loads `.env`) |
| `make build` | Build `bin/avenza-api` |
| `make test` | Unit tests with the race detector |
| `make test-integration` | Start Docker MongoDB and run integration tests |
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

Auth-phase variables (`JWT_ACCESS_SECRET`, `OTP_HMAC_SECRET`, SMTP settings) are listed in `.env.example` but are not read yet.

## Conventions

- Success responses look like `{"data": ...}`, errors like `{"error": {"code", "message", "details?", "requestId"}}`. See [API_CONVENTIONS](docs/API_CONVENTIONS.md).
- Handler → service → repository. Business logic never goes in handlers, and database access never goes in services.
- Money is integer paise; tax is basis points. Every shop-scoped query filters by `shopId`.
- **Never commit `.env`** or any credentials.
