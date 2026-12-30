# Yoguruto API (Go)

HTTP layer + all business logic in Go; the database holds tables only (no functions, views or triggers).
Contract: `../docs/API.md`. Rules: `../docs/RULES.md`. Go 1.24, standard library plus `github.com/lib/pq`
(vendored, build with `-mod=vendor`).

## Layout
- `cmd/server` – startup (DB retry, **migrations**, owner bootstrap, VAPID keys, `app_state.api_url`), HTTP server, graceful shutdown
- `migrations/` – embedded `NNN_name.sql` (applied once, one transaction each, recorded in `schema_migrations`) and
  `R_name.sql` (repeatable; `R_cron.sql` keeps the single pg_cron job). Never edit an applied file: add a new one.
- `internal/migrate` – migration runner (advisory lock, transactional)
- `internal/store` – typed queries over database/sql + lib/pq (plain SQL, no logic)
- `internal/payroll`, `attendance`, `schedule`, `auth`, `notify` – pure domain logic with unit tests
- `internal/httpapi` – router, middleware (CORS, body limit, logging), handlers wiring store + domain, `/internal/tick`
- `internal/sheets` – best-effort Google Sheet export (POST to an Apps Script web app, background, 3 tries)
- `internal/webpush` – RFC 8291 encryption, RFC 8292 VAPID JWT, push sender (with SSRF guard)
- `internal/db` – pool (sets `TIME ZONE 'Asia/Bangkok'`); `internal/db/dbtest` – scratch databases for tests

## Run locally
```sh
# 1. empty database (+ optional Supabase stubs: roles anon/authenticated, fake pg_cron/pg_net)
psql -h /tmp -U postgres -c 'create database yt'
psql -h /tmp -U postgres -d yt -f ../test/stub.sql

# 2. server: creates/upgrades the tables itself
go build -mod=vendor -o /tmp/yg-server ./cmd/server
DATABASE_URL="host=/tmp dbname=yt user=postgres sslmode=disable" PORT=8080 PUBLIC_URL=http://localhost:8080 \
  OWNER_EMAIL=owner@example.com OWNER_PASSWORD=change-me-please /tmp/yg-server
curl localhost:8080/healthz
```

## Environment
| var | required | meaning |
|---|---|---|
| `DATABASE_URL` | yes | Postgres URL or key/value DSN (Supabase session pooler in production) |
| `PORT` | no | listen port, default 8080 (Render sets it) |
| `PUBLIC_URL` | no | public base URL; default `RENDER_EXTERNAL_URL`. Written to `app_state.api_url` at start (pg_cron posts to `<api_url>/internal/tick` every minute) and used as the VAPID JWT `sub` |
| `OWNER_EMAIL`, `OWNER_PASSWORD` | first deploy | creates the owner if table `owners` is empty; also converts a legacy (bcrypt) hash of that owner |
| `OWNER_RESET_PASSWORD` | no | `1` = overwrite the password of the owner `OWNER_EMAIL` with `OWNER_PASSWORD` at start and sign out all sessions. Remove it afterwards |
| `ALLOWED_ORIGINS` | no | CORS origins (comma list), default any |
| `SHEETS_WEBHOOK_URL`, `SHEETS_WEBHOOK_SECRET` | no | Google Apps Script web app that appends a row per check-in / approval (`../docs/sheets/README.md`). Empty = off |
| `ALLOW_PRIVATE_PUSH` | tests | `1` lets push endpoints point at loopback/private IPs |

## Tests
```sh
go vet ./... && gofmt -l . && go build -mod=vendor ./...
# unit tests; DB tests (migrate, store) need an admin DSN and skip without it
TEST_DATABASE_URL='postgres://postgres@/postgres?host=/tmp&sslmode=disable' go test -mod=vendor ./...
python3 ../test/test_api.py               # end to end: re-creates DB `yt`, builds and starts the server on :8080
python3 ../test/e2e_integration.py        # browser flow; needs API_CMD or api/READY, DB yt_e2e
```
`test/test_api.py` needs `pip install requests psycopg2-binary cryptography` and `cd test && npm install` (http_ece).
Override with `TEST_DSN="host=/tmp dbname=other user=postgres"` and `API_PORT=8091`.

## Vendoring
`go.sum`/`vendor/` are committed so Render builds offline-safe with `-mod=vendor`. To bump lib/pq:
`go get github.com/lib/pq@<ver> && go mod vendor`.
