# Yoguruto API (Go)

Thin HTTP layer in front of the SQL functions in `../supabase/setup.sql`: owner/device auth, input parsing,
calling `emp_*` / `admin_*` / `owner_*` functions, streaming the JSON they return, and sending Web Push.
All money/time rules live in SQL. Contract: `../docs/API.md`. Go 1.24, standard library plus `github.com/lib/pq`
(vendored, build with `-mod=vendor`).

## Layout
- `cmd/server` – startup (DB retry, owner bootstrap, VAPID keys, `settings.api_url`), HTTP server, graceful shutdown
- `internal/httpapi` – router, middleware (CORS, body limit, logging), owner/employee handlers, `/internal/tick`
- `internal/webpush` – RFC 8291 encryption, RFC 8292 VAPID JWT, push sender (with SSRF guard)
- `internal/db` – pool; sets `TIME ZONE 'Asia/Bangkok'` on every connection

## Run locally
```sh
# 1. database (local Postgres 16 with the Supabase stubs, see ../test/stub.sql)
psql -h /tmp -U postgres -c 'create database yt'
grep -v '@supabase-only' ../supabase/setup.sql > /tmp/setup_local.sql
psql -h /tmp -U postgres -d yt -f ../test/stub.sql -f /tmp/setup_local.sql
# (on Supabase, paste ../supabase/setup.sql into the SQL editor instead)

# 2. server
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
| `PUBLIC_URL` | no | public base URL; default `RENDER_EXTERNAL_URL`. Written to `settings.api_url` at start (pg_cron posts to `<api_url>/internal/tick` every minute) and used as the VAPID JWT `sub` |
| `OWNER_EMAIL`, `OWNER_PASSWORD` | first deploy | creates the owner if table `owners` is empty |
| `ALLOWED_ORIGINS` | no | CORS origins (comma list), default any |
| `ALLOW_PRIVATE_PUSH` | tests | `1` lets push endpoints point at loopback/private IPs |

## Tests
```sh
go vet ./... && gofmt -l . && go build -mod=vendor ./...
go test -mod=vendor ./...                 # unit: RFC 8291 vector, VAPID, Node http_ece interop (needs test/node_modules)
python3 ../test/test_db.py                # SQL (needs DB `yt` with stub.sql + setup.sql loaded)
python3 ../test/test_api.py               # end to end: builds and starts the server on :8080, wipes DB `yt`
```
`test/test_api.py` needs `pip install requests psycopg2-binary cryptography` and `cd test && npm install` (http_ece).
Override with `TEST_DSN="host=/tmp dbname=other user=postgres"` and `API_PORT=8091`.

## Vendoring
`go.sum`/`vendor/` are committed so Render builds offline-safe with `-mod=vendor`. To bump lib/pq:
`go get github.com/lib/pq@<ver> && go mod vendor`.
