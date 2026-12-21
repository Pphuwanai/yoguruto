# Refactor plan: database = tables only, logic in Go

Owner: lead. Two Sonnet agents work in parallel with strict file ownership.

## Fixed decisions
1. One pg_cron job only (created by a migration when the `cron` schema exists): every minute a plain
   `net.http_post` to `<app_state.api_url>/internal/tick` with header `X-Cron-Secret: <app_state.cron_secret>`.
   The job command is a single SELECT statement reading `app_state`; no SQL functions anywhere.
2. Constraints (PK/FK/unique/check) stay in tables AND Go validates input.
3. Go runs embedded, versioned migrations at startup (`api/migrations/NNN_name.sql`, table
   `schema_migrations(version int primary key, applied_at timestamptz)`, each file in one transaction,
   advisory lock so two instances never migrate at once).
4. API contract `docs/API.md` does not change. Business rules: `docs/RULES.md`.
5. Go stdlib + vendored `github.com/lib/pq` only.

## Tables (from the reviewed ER design)
branches, employees, devices, push_subscriptions, shifts, attendance, checkin_requests,
notifications (unique(employee_id, work_date, kind); `test` rows have work_date NULL),
owners, owner_sessions, settings (id=1), app_state (id=1: api_url, vapid_public, vapid_private_jwk,
cron_secret, last_tick_at, last_push_at, last_push_result), auth_attempts (kind 'pin'|'owner', key, ok, at).
Seed: settings row, 2 branches (สาขา 1 13.848560,100.478406 / The Walk ราชพฤกษ์ 13.8202415,100.4499195, radius 150).
RLS enabled on every table, no policies; revoke all from anon/authenticated (skip if roles absent).
Existing installs: migration 001 must also work on a DB that has the old setup.sql (drop old functions/views/
triggers/tables-that-changed safely; keep data in branches/employees/shifts/attendance/checkin_requests/
owners/push_subscriptions/devices).

## Package ownership
| Agent | Owns (only these paths) |
|---|---|
| **A — data & wiring** | `api/migrations/`, `api/internal/store/`, `api/internal/migrate/`, `api/internal/db/`, `api/cmd/server/`, `api/internal/httpapi/`, `supabase/`, `test/stub.sql`, `test/test_db.py` (replace with migration checks), schema-loading lines of `test/test_api.py` and `test/e2e_integration.py`, `render.yaml`, `docs/DEPLOY.md`, `api/README.md` |
| **B — domain logic (pure Go, no DB, no HTTP)** | `api/internal/payroll/`, `api/internal/attendance/`, `api/internal/auth/`, `api/internal/schedule/`, `api/internal/notify/` (reminder selection + message text; sending stays in `internal/webpush`) |

B's packages take/return plain Go structs and `time.Time` (Asia/Bangkok via `time/tzdata`) — no imports of
store/httpapi/database. A maps store rows ⇄ B's types when wiring (phase 3).

## Phases
1. A: migrations + migration runner + store (typed queries) with tests against local Postgres. B in parallel: phase 2.
2. B: domain packages + unit tests. Must reproduce every example in RULES.md and every money/late/OT/absent
   case currently checked in `test/test_db.py`, plus PIN/token/PBKDF2/rate-limit, haversine/nearest-branch,
   forgot-request validation (≤14 days back, not future, not already checked in), copy-week, reminder windows.
3. A (after B reports): wire handlers to store + domain packages, delete `supabase/setup.sql` logic
   (keep a tiny `supabase/README` saying schema is managed by Go migrations), make
   `python3 test/test_api.py` (162) and `python3 test/e2e_integration.py` (48) pass with only their
   schema-loading step changed. Commit after each phase.
