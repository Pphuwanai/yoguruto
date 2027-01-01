# Yoguruto Check-in — API contract (v1)

Owner of this file: **lead**. Backend implements it, frontend consumes it. If you need a change, do not
silently diverge — note it in your final report so the lead can update this file.

## Architecture

```
Next.js (static export, Cloudflare Pages)  ──HTTPS JSON──▶  Go API (Render free, Singapore)  ──SQL──▶  Supabase Postgres
                                                                   ▲
                       Supabase pg_cron every minute ── POST /internal/tick (wakes Render + sends Web Push)
```

* The database holds **tables only** (`api/migrations/`, applied by the server at startup). All business rules
  (late, break, OT, pay, check-in, reminders) live in Go (`api/internal/payroll|attendance|schedule|auth|notify`);
  the HTTP layer wires store + domain packages and renders the JSON below.
* Go connects as the DB owner (`postgres`) via `DATABASE_URL`. Supabase's own REST API (anon/authenticated
  roles) must have **no access at all** to our tables/functions.
* Time zone for all business dates/times: `Asia/Bangkok`.

## Conventions

* Base path: `/api`. JSON in, JSON out, UTF-8. CORS: allow origins from `ALLOWED_ORIGINS` (comma list, default `*`),
  methods `GET, POST, PUT, DELETE, OPTIONS`, headers `Authorization, Content-Type`. No cookies.
* JSON shapes are produced by Postgres (`to_json` / `json_agg` / the json the function returns), so:
  `date` → `"2026-12-21"`, `time` → `"10:00:00"`, `timestamptz` → ISO string with offset,
  `numeric` → JSON number, SQL NULL → `null`. Frontend must accept these exact shapes.
* Request field names below are the JSON body keys. Dates `YYYY-MM-DD`, times `HH:MM` (seconds optional).

### Employee auth
`Authorization: Bearer <device_token>` (64 hex chars, from activate). Stored by the frontend in
`localStorage["yg_device_token"]`.

Employee endpoints **always return HTTP 200** with the JSON object produced by the matching `emp_*` SQL
function: `{ "ok": true, ... }` or `{ "ok": false, "error": "<Thai message or code>" }`.
Missing/unknown/revoked token → `{ "ok": false, "error": "device_revoked" }` (frontend then clears the token
and shows the PIN screen). Malformed body → HTTP 400 `{ "ok": false, "error": "ข้อมูลไม่ถูกต้อง" }`.

### Owner auth
`Authorization: Bearer <session_token>` from `POST /api/admin/login`. Stored by the frontend in
`localStorage["yg_owner_token"]`. Sessions live in DB table `owner_sessions` (sha256 of token, 30-day expiry,
sliding). Errors for owner endpoints:

| case | status | body |
|---|---|---|
| no / bad / expired session | 401 | `{ "error": "unauthorized" }` |
| business rule (SQL `raise exception` with Thai text, `P0001`) | 400 | `{ "error": "<that Thai text>" }` |
| check/unique/not-null violation | 400 | `{ "error": "ข้อมูลไม่ถูกต้อง" }` |
| anything else | 500 | `{ "error": "เกิดข้อผิดพลาดในระบบ ลองใหม่อีกครั้ง" }` (log the real error server-side) |

## Endpoints

### Public
| method & path | SQL / behaviour | response |
|---|---|---|
| `GET /healthz` | `select 1` | `{"ok":true}` |
| `GET /api/vapid-public-key` | `get_vapid_public_key()` | `{"key": "<base64url>" }` (`null` if not generated yet) |

### Employee (device token)
| method & path | body / query | SQL |
|---|---|---|
| `POST /api/employee/activate` (no token needed) | `{pin, user_agent}` | `emp_activate(pin, user_agent)` → `{ok, token, employee:{id,name,nickname}}` |
| `GET  /api/employee/me` | – | `emp_me(token)`; also `unseen_replies` (owner replies not yet seen) and `days`: today and the next 2 days `[{date, team, leave}]`. `team` = that day's shifts of active staff `[{name (nickname else name), start_time, end_time, branch_name, me}]` (no money, no check-in status), `null` unless the caller has a shift that day; `leave` = the caller's own day off `{kind, note}` or `null` |
| `POST /api/employee/check-in` | `{lat, lng, accuracy}` | `emp_check_in(token, lat, lng, accuracy)` |
| `POST /api/employee/forgot` | `{date, time, reason}` | `emp_request_forgot(token, date, time, reason)` |
| `GET  /api/employee/month?month=YYYY-MM-DD` | month optional | `emp_month(token, month)` |
| `POST /api/employee/push` | `{endpoint, p256dh, auth}` | `emp_save_push(token, endpoint, p256dh, auth)` |
| `POST /api/employee/push/test` | – | `emp_test_push(token)` |
| `GET  /api/employee/messages` | – | own named messages, newest first: `{ok, messages:[{id, body, created_at, reply, replied_at, new_reply}]}`; marks replies seen |
| `POST /api/employee/messages` | `{body, anonymous}` | `{ok, anonymous}`. Anonymous: no employee/device stored, `created_at` = the day only, cannot be replied to. Max 10 per device per 24 h (in memory) |

### Owner (session token)
| method & path | body / query | SQL | 200 response |
|---|---|---|---|
| `POST /api/admin/login` (no token) | `{email, password}` | `owner_login(email, password)` | `{token, email}`; wrong creds → 401 `{error:"อีเมลหรือรหัสผ่านไม่ถูกต้อง"}`; rate-limited → 429 `{error:"ลองผิดหลายครั้งเกินไป กรุณารอ 15 นาที"}` |
| `POST /api/admin/logout` | – | delete session | `{ok:true}` |
| `GET  /api/admin/me` | – | session lookup | `{email}` |
| `POST /api/admin/password` | `{current, new}` | `owner_set_password(owner_id, current, new)` | `{ok:true}`; wrong current → 400 |
| `GET  /api/admin/status` | – | `admin_status()` | object: `api_url, last_cron_at, last_push_at, last_push_result, has_vapid, now, today, pending_attendance, pending_requests, unread_messages` |
| `GET  /api/admin/day?date=` | | `admin_day(date)` | array of rows (columns of `admin_day`) |
| `GET  /api/admin/shifts?from=&to=` | | `admin_shifts(from,to)` | array; each has `attendance`, `check_in_at`, `holiday` |
| `PUT  /api/admin/shifts` | `{employee_id, date, start, end, branch_id, reset_checkin?, holiday?}` | `admin_save_shift` | `{ok:true}`; with `reset_checkin:true` also deletes that day's check-in and returns `checkin_removed`; if one was removed the employee gets a push (kind `decision`) to check in again |
| `DELETE /api/admin/shifts?employee_id=&date=` | | `admin_delete_shift` | `{ok:true}` |
| `POST /api/admin/shifts/copy-week` | `{src_monday, dst_monday}` | `admin_copy_week` | `{count}` |
| `GET  /api/admin/leaves?from=&to=` | | | `[{employee_id, work_date, kind, note}]` days off / leave the owner recorded (counted only, never paid or deducted) |
| `PUT  /api/admin/leaves` | `{employee_id, date, kind?, note?}` | | `{ok:true}`; records a day off and deletes that day's shift (a day is a shift or a leave; saving a shift deletes the leave). kind: `weekly` (default, หยุดประจำสัปดาห์) · `sick` (ลาป่วย) · `vacation` (ลาพักร้อน) · `other` (ลาอื่นๆ, note required as the reason). note ≤ 200 chars |
| `DELETE /api/admin/leaves?employee_id=&date=` | | | `{ok:true}` |
| `GET  /api/admin/pending` | | `admin_pending()` | `{attendance:[...], requests:[...]}` |
| `POST /api/admin/attendance/{id}/approve` | `{start, end, branch_id}` | `admin_approve_attendance` | `{ok:true}`; queues a push (kind `decision`) to the employee |
| `POST /api/admin/attendance/{id}/reject` | | `admin_reject_attendance` | `{ok:true}`; queues a push (kind `decision`) unless it was already rejected |
| `DELETE /api/admin/attendance/{id}` | | `admin_delete_attendance` | `{ok:true}` |
| `PUT  /api/admin/attendance` | `{employee_id, date, time}` | `admin_set_checkin` | `{ok:true}` |
| `POST /api/admin/requests/{id}/decide` | `{approve, time, start, end, branch_id}` | `admin_decide_request` | `{ok:true}`; queues a push (kind `decision`) to the employee, approved or rejected |
| `GET  /api/admin/month/summary?month=` | | `admin_month_summary(month)` | array; includes `pay_holiday`, `holiday_days` (net_pay includes holiday pay), `leave_days` |
| `GET  /api/admin/month/detail?month=` | | `admin_month_detail(month)` | array; includes `holiday`, `pay_holiday` |
| `GET  /api/admin/employees` | | `admin_list_employees()` | array |
| `POST /api/admin/employees` | employee object (with `id` to update) | `admin_save_employee(p jsonb)` | `{id}` |
| `POST /api/admin/employees/{id}/pin` | | `admin_issue_pin(id)` | `{pin}` |
| `POST /api/admin/employees/{id}/revoke` | | `admin_revoke_device(id)` | `{ok:true}` |
| `GET  /api/admin/branches` | | `admin_list_branches()` | array |
| `POST /api/admin/branches` | branch object (with `id` to update) | `admin_save_branch(p jsonb)` | `{id}` |
| `GET  /api/admin/messages` | | | array `{id, employee_id, name, nickname, anonymous, body, created_at, date_only, read_at, reply, replied_at, can_reply}`, newest first |
| `POST /api/admin/messages/{id}/read` | | | `{ok:true}` |
| `POST /api/admin/messages/{id}/reply` | `{reply}` | | `{ok:true}`; replaces an earlier reply and queues a push (kind `message`) to the sender; anonymous → 400 |
| `GET  /api/admin/settings` | | `admin_get_settings()` | object |
| `PUT  /api/admin/settings` | settings object (partial ok) | `admin_save_settings(p jsonb)` | `{ok:true}` |

Body keys for `admin_save_employee`: `id?, name, nickname, emp_type ("part_time"|"full_time"), hourly_rate,
monthly_salary, late_rate_per_min, home_branch_id, active`. For `admin_save_branch`: `id?, name, lat, lng,
radius_m, active`. For settings: `shop_name, grace_minutes, notify_before_minutes, standard_minutes,
ot_multiplier, ft_days_per_month, ft_hours_per_day, break_minutes, break_min_shift_minutes`.

### Internal
| method & path | auth | behaviour |
|---|---|---|
| `POST /internal/tick` | header `X-Cron-Secret` must equal `app_state.cron_secret` (constant-time compare), else 401 | queue due reminders (`notifications`) → claim unsent → send each Web Push (RFC 8291 aes128gcm + RFC 8292 VAPID ES256, TTL 1800, Urgency high, JWT `sub` = public API URL, `aud` = endpoint origin, exp ≤ 1h) → record results; 404/410 from push service ⇒ endpoint goes into `gone_endpoints`. Responds `{ok, sent, failed, messages}`. Must be fast when there is nothing to send (it is called every minute). |

Push payload JSON (what the service worker receives): `{ "title": "...", "body": "...", "tag": "start|end|test|message|decision", "url": "./" }`.

## Server configuration (env)
| var | required | meaning |
|---|---|---|
| `DATABASE_URL` | yes | Supabase **Session pooler** connection string (IPv4, port 5432). `sslmode=require`. |
| `PORT` | Render sets it | listen port (default 8080) |
| `PUBLIC_URL` | no | public base URL of the API; default `RENDER_EXTERNAL_URL` (Render sets it). Stored into `app_state.api_url` at startup so pg_cron knows where to POST. |
| `OWNER_EMAIL`, `OWNER_PASSWORD` | first deploy | if table `owners` is empty at startup, create this owner. Ignored afterwards (a legacy bcrypt hash of that owner is converted). |
| `OWNER_RESET_PASSWORD` | no | `1` = overwrite the password of owner `OWNER_EMAIL` with `OWNER_PASSWORD` at start (signs out all sessions); remove after use. |
| `ALLOWED_ORIGINS` | no | comma-separated CORS origins, default `*` |

At startup the server also: ensures VAPID keys exist in `app_state` (generate P-256 if null, store public raw
key as base64url and private as JWK `{kty,crv,x,y,d}`), and caches `app_state.cron_secret`.
