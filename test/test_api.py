#!/usr/bin/env python3
"""End-to-end test of the Go API against a real Postgres (DB `yt` by default) and a real server process.

  python3 test/test_api.py            # builds api/cmd/server, resets the test DB, starts the server on :8080

Env: TEST_DSN (psycopg2 dsn, default "host=/tmp dbname=yt user=postgres"), API_PORT (default 8080).
The test DB is dropped and re-created (with test/stub.sql: roles, fake pg_cron/pg_net); the server migrates it on start.
"""
import base64, datetime as dt, http.server, json, os, re, signal, socket, subprocess, sys, tempfile, threading, time
import psycopg2, requests
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives import serialization

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DSN = os.environ.get("TEST_DSN", "host=/tmp dbname=yt user=postgres")
PORT = int(os.environ.get("API_PORT", "8080"))
BASE = f"http://127.0.0.1:{PORT}"
PUBLIC_URL = f"http://localhost:{PORT}"
OWNER_EMAIL, OWNER_PW = "Owner@Example.com", "owner-pass-123"
FAILS, N = [], 0


def check(label, cond, detail=""):
    global N
    N += 1
    if cond:
        print("✓", label)
    else:
        FAILS.append(f"{label} {detail}")
        print("✗", label, str(detail)[:300])


def db(sql, args=(), one=True):
    c = psycopg2.connect(DSN)
    c.autocommit = True
    try:
        cur = c.cursor()
        cur.execute(sql, args)
        if cur.description is None:
            return None
        rows = cur.fetchall()
        return (rows[0][0] if len(rows[0]) == 1 else rows[0]) if one and rows else (None if one else rows)
    finally:
        c.close()


def call(method, path, token=None, body=None, headers=None, raw=None):
    h = dict(headers or {})
    if token:
        h["Authorization"] = f"Bearer {token}"
    r = requests.request(method, BASE + path, headers=h, json=body if raw is None else None, data=raw, timeout=30)
    try:
        j = r.json() if r.content else None
    except ValueError:
        j = None
    return r.status_code, j, r


# ------------------------------------------------------------------ server process
SRV = {"proc": None, "log": None}


def build():
    out = os.path.join(tempfile.gettempdir(), "yg-api-test-server")
    subprocess.run(["go", "build", "-mod=vendor", "-o", out, "./cmd/server"], cwd=os.path.join(ROOT, "api"), check=True)
    return out


def start(binary, **extra):
    env = {**os.environ, "DATABASE_URL": DSN + " sslmode=disable", "PORT": str(PORT), "PUBLIC_URL": PUBLIC_URL + "/",
           "OWNER_EMAIL": OWNER_EMAIL, "OWNER_PASSWORD": OWNER_PW, "ALLOW_PRIVATE_PUSH": "1",
           "NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost"}
    env.update(extra)
    logf = tempfile.NamedTemporaryFile("w+", suffix=".log", delete=False)
    SRV["proc"] = subprocess.Popen([binary], env=env, stdout=logf, stderr=subprocess.STDOUT)
    SRV["log"] = logf.name
    for _ in range(100):
        try:
            if requests.get(BASE + "/healthz", timeout=1).status_code == 200:
                return
        except requests.RequestException:
            time.sleep(0.1)
    raise SystemExit("server did not start:\n" + open(SRV["log"]).read())


def stop():
    p = SRV["proc"]
    if p and p.poll() is None:
        p.send_signal(signal.SIGTERM)
        try:
            return p.wait(10)
        except subprocess.TimeoutExpired:
            p.kill()
            return -9
    return p.returncode if p else None


# ------------------------------------------------------------------ reset + start
def fresh_db():
    """Drop + create the test database and load the Supabase stub; the Go server runs the migrations."""
    name = re.search(r"dbname=(\S+)", DSN).group(1)
    admin = re.sub(r"dbname=\S+", "dbname=postgres", DSN)
    c = psycopg2.connect(admin)
    c.autocommit = True
    cur = c.cursor()
    cur.execute(f'drop database if exists "{name}" with (force)')
    cur.execute(f'create database "{name}"')
    c.close()
    c = psycopg2.connect(DSN)
    c.autocommit = True
    c.cursor().execute(open(os.path.join(ROOT, "test", "stub.sql"), encoding="utf-8").read())
    c.close()


fresh_db()
binary = build()
start(binary)
print("server started on", BASE)

# ------------------------------------------------------------------ startup effects
check("startup: owner bootstrapped (email lower-cased)", db("select email from public.owners") == OWNER_EMAIL.lower())
vp = db("select vapid_public from public.app_state")
check("startup: VAPID key generated (65-byte key)", vp and len(base64.urlsafe_b64decode(vp + "==")) == 65, vp)
check("startup: settings.api_url = PUBLIC_URL without trailing slash", db("select api_url from public.app_state") == PUBLIC_URL)
st, j, r = call("GET", "/healthz")
check("GET /healthz", st == 200 and j == {"ok": True})
st, j, r = call("GET", "/api/vapid-public-key")
check("GET /api/vapid-public-key", st == 200 and j == {"key": vp}, j)
check("JSON content type + no-store", r.headers["Content-Type"].startswith("application/json") and r.headers["Cache-Control"] == "no-store")

# ------------------------------------------------------------------ owner auth
ADMIN_ROUTES = [
    ("POST", "/api/admin/logout"), ("GET", "/api/admin/me"), ("POST", "/api/admin/password"), ("GET", "/api/admin/status"),
    ("GET", "/api/admin/day"), ("GET", "/api/admin/shifts?from=2026-01-01&to=2026-01-07"), ("PUT", "/api/admin/shifts"),
    ("DELETE", "/api/admin/shifts?employee_id=1&date=2026-01-01"), ("POST", "/api/admin/shifts/copy-week"),
    ("GET", "/api/admin/pending"), ("POST", "/api/admin/attendance/1/approve"), ("POST", "/api/admin/attendance/1/reject"),
    ("DELETE", "/api/admin/attendance/1"), ("PUT", "/api/admin/attendance"), ("POST", "/api/admin/requests/1/decide"),
    ("GET", "/api/admin/month/summary"), ("GET", "/api/admin/month/detail"), ("GET", "/api/admin/employees"),
    ("POST", "/api/admin/employees"), ("POST", "/api/admin/employees/1/pin"), ("POST", "/api/admin/employees/1/revoke"),
    ("GET", "/api/admin/branches"), ("POST", "/api/admin/branches"), ("GET", "/api/admin/settings"), ("PUT", "/api/admin/settings"),
]
bad = []
for tok in (None, "garbage", "0" * 64):
    for m, p in ADMIN_ROUTES:
        st, j, _ = call(m, p, token=tok, body={})
        if st != 401 or j != {"error": "unauthorized"}:
            bad.append((m, p, tok, st, j))
check(f"all {len(ADMIN_ROUTES)} owner endpoints -> 401 unauthorized without/with bad token", not bad, bad[:3])
st, j, _ = call("POST", "/api/admin/login", body={"email": OWNER_EMAIL, "password": "wrong"})
check("login wrong password -> 401 + Thai message", st == 401 and j == {"error": "อีเมลหรือรหัสผ่านไม่ถูกต้อง"}, (st, j))
st, j, _ = call("POST", "/api/admin/login", body={"email": "nobody@example.com", "password": "x"})
check("login unknown email -> 401", st == 401 and "error" in j)
st, j, _ = call("POST", "/api/admin/login", raw="not json")
check("login malformed body -> 400", st == 400 and j == {"error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
st, j, _ = call("POST", "/api/admin/login", body={"email": OWNER_EMAIL.upper(), "password": OWNER_PW})
check("login ok (email case-insensitive) -> {token,email}", st == 200 and len(j["token"]) == 64 and j["email"] == OWNER_EMAIL.lower(), (st, j))
T = j["token"]
check("session stored hashed", db("select count(*) from public.owner_sessions where token_hash = %s", (T,)) == 0
      and db("select count(*) from public.owner_sessions") == 1)
st, j, _ = call("GET", "/api/admin/me", T)
check("GET /api/admin/me", st == 200 and j == {"email": OWNER_EMAIL.lower()}, j)
st, j, _ = call("POST", "/api/admin/login", body={"email": OWNER_EMAIL, "password": OWNER_PW})
T2 = j["token"]
st, j, _ = call("POST", "/api/admin/logout", T2)
check("logout -> {ok:true}", st == 200 and j == {"ok": True})
check("token invalid after logout", call("GET", "/api/admin/me", T2)[0] == 401)
check("other session unaffected by logout", call("GET", "/api/admin/me", T)[0] == 200)
# password change
st, j, _ = call("POST", "/api/admin/password", T, {"current": "nope", "new": "brand-new-pass"})
check("password: wrong current -> 400 message", st == 400 and "ไม่ถูกต้อง" in j["error"], (st, j))
st, j, _ = call("POST", "/api/admin/password", T, {"current": OWNER_PW, "new": "short"})
check("password: too short -> 400", st == 400 and "8" in j["error"], (st, j))
T3 = call("POST", "/api/admin/login", body={"email": OWNER_EMAIL, "password": OWNER_PW})[1]["token"]
st, j, _ = call("POST", "/api/admin/password", T, {"current": OWNER_PW, "new": "brand-new-pass"})
check("password: change ok -> {ok:true}", st == 200 and j == {"ok": True}, (st, j))
check("password: current session kept, other sessions signed out", call("GET", "/api/admin/me", T)[0] == 200 and call("GET", "/api/admin/me", T3)[0] == 401)
check("password: old fails, new works",
      call("POST", "/api/admin/login", body={"email": OWNER_EMAIL, "password": OWNER_PW})[0] == 401
      and call("POST", "/api/admin/login", body={"email": OWNER_EMAIL, "password": "brand-new-pass"})[0] == 200)
call("POST", "/api/admin/password", T, {"current": "brand-new-pass", "new": OWNER_PW})
# rate limit (per email)
codes = [call("POST", "/api/admin/login", body={"email": "rl@example.com", "password": "x"})[0] for _ in range(10)]
st, j, _ = call("POST", "/api/admin/login", body={"email": "rl@example.com", "password": "x"})
check("login: 10 failures then 429 + message", codes == [401] * 10 and st == 429 and j == {"error": "ลองผิดหลายครั้งเกินไป กรุณารอ 15 นาที"}, (codes, st, j))
check("login: rate limit is per email (owner still ok)", call("POST", "/api/admin/login", body={"email": OWNER_EMAIL, "password": OWNER_PW})[0] == 200)
st, j, _ = call("POST", "/api/admin/login", raw="x" * 100000)
check("body > 64 KB rejected", st == 400, st)
st, _, _ = call("GET", "/api/admin/login")
check("wrong method -> 405", st == 405, st)
st, _, _ = call("GET", "/api/nope")
check("unknown path -> 404", st == 404, st)

A = lambda m, p, b=None: call(m, p, T, b)  # noqa: E731

# ------------------------------------------------------------------ settings / branches / employees
st, j, _ = A("GET", "/api/admin/settings")
check("GET settings: all keys", st == 200 and {"shop_name", "grace_minutes", "notify_before_minutes", "standard_minutes", "ot_multiplier",
      "ft_days_per_month", "ft_hours_per_day", "break_minutes", "break_min_shift_minutes"} <= set(j) and j["standard_minutes"] == 540, j)
st, j, _ = A("PUT", "/api/admin/settings", {"grace_minutes": 3, "shop_name": "Yoguruto Test"})
check("PUT settings partial -> {ok:true}", st == 200 and j == {"ok": True})
j = A("GET", "/api/admin/settings")[1]
check("settings saved, others untouched", j["grace_minutes"] == 3 and j["shop_name"] == "Yoguruto Test" and j["break_minutes"] == 60, j)
st, j, _ = A("PUT", "/api/admin/settings", {"grace_minutes": 999})
check("settings check violation -> 400 generic", st == 400 and j == {"error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
st, j, _ = A("PUT", "/api/admin/settings", {"grace_minutes": "abc"})
check("settings bad number -> 400", st == 400, (st, j))
st, j, _ = A("PUT", "/api/admin/settings", [1, 2])
check("settings non-object body -> 400", st == 400 and j == {"error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
A("PUT", "/api/admin/settings", {"grace_minutes": 0, "shop_name": "Yoguruto"})

branches = A("GET", "/api/admin/branches")[1]
check("GET branches (default 2)", isinstance(branches, list) and len(branches) >= 2, branches)
for b in branches:  # deactivate everything, then use our own branch
    A("POST", "/api/admin/branches", {**b, "active": False})
st, j, _ = A("POST", "/api/admin/branches", {"name": "ทดสอบ", "lat": 13.7563, "lng": 100.5018, "radius_m": 150})
check("POST branch create -> {id}", st == 200 and isinstance(j["id"], int), (st, j))
BR = j["id"]
st, j, _ = A("POST", "/api/admin/branches", {"id": BR, "name": "ทดสอบ 2", "lat": 13.7563, "lng": 100.5018, "radius_m": 150, "active": True})
check("POST branch update -> {id}", st == 200 and j == {"id": BR})
check("branch renamed", [b["name"] for b in A("GET", "/api/admin/branches")[1] if b["id"] == BR] == ["ทดสอบ 2"])
st, j, _ = A("POST", "/api/admin/branches", {"name": "x", "lat": 999, "lng": 0})
check("branch lat out of range -> 400", st == 400, (st, j))
st, j, _ = A("POST", "/api/admin/branches", {"name": "", "lat": 1, "lng": 1})
check("branch empty name -> 400 + SQL message", st == 400 and j == {"error": "กรุณาใส่ชื่อสาขา"}, (st, j))
st, j, _ = A("POST", "/api/admin/branches", {"id": 99999, "name": "x", "lat": 1, "lng": 1})
check("branch unknown id -> 400 'ไม่พบสาขา'", st == 400 and j == {"error": "ไม่พบสาขา"}, (st, j))

def new_emp(**kw):
    st, j, _ = A("POST", "/api/admin/employees", kw)
    assert st == 200, (st, j)
    return j["id"]

E_A = new_emp(name="เอ", nickname="เอ", emp_type="part_time", hourly_rate=50, home_branch_id=BR)
E_B = new_emp(name="บี", emp_type="full_time", monthly_salary=15000, late_rate_per_min=2)
E_C = new_emp(name="ซี", emp_type="part_time", hourly_rate=60)
check("POST employees create -> {id}", all(isinstance(x, int) for x in (E_A, E_B, E_C)))
st, j, _ = A("POST", "/api/admin/employees", {"name": ""})
check("employee empty name -> 400 'กรุณาใส่ชื่อ'", st == 400 and j == {"error": "กรุณาใส่ชื่อ"}, (st, j))
st, j, _ = A("POST", "/api/admin/employees", {"name": "x", "emp_type": "boss"})
check("employee bad type -> 400 SQL message", st == 400 and "ประเภท" in j["error"], (st, j))
st, j, _ = A("POST", "/api/admin/employees", {"name": "x", "hourly_rate": -5})
check("employee negative rate -> 400 generic", st == 400 and j == {"error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
st, j, _ = A("POST", "/api/admin/employees", {"name": "x", "home_branch_id": 99999})
check("employee FK violation -> 400 generic", st == 400 and j == {"error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
st, j, _ = A("POST", "/api/admin/employees", {"id": E_C, "name": "ซี2", "emp_type": "part_time", "hourly_rate": 60})
check("employee update -> {id}", st == 200 and j == {"id": E_C})
emps = A("GET", "/api/admin/employees")[1]
check("GET employees: shape + no secrets", len(emps) == 3 and {e["id"]: e["name"] for e in emps}[E_C] == "ซี2"
      and "pin_hash" not in json.dumps(emps) and all("pin_pending" in e for e in emps), emps[:1])
check("numeric -> JSON number", [e for e in emps if e["id"] == E_B][0]["monthly_salary"] == 15000)

# ------------------------------------------------------------------ PIN + employee device
st, j, _ = A("POST", f"/api/admin/employees/{E_A}/pin")
check("issue PIN -> {pin} 6 digits", st == 200 and re.fullmatch(r"\d{6}", j["pin"]), j)
PIN_A = j["pin"]
check("PIN pending flag", [e for e in A("GET", "/api/admin/employees")[1] if e["id"] == E_A][0]["pin_pending"] is True)
st, j, _ = A("POST", "/api/admin/employees/99999/pin")
check("PIN unknown employee -> 400 'ไม่พบพนักงาน'", st == 400 and j == {"error": "ไม่พบพนักงาน"}, (st, j))
st, j, _ = call("POST", "/api/employee/activate", body={"pin": "000000" if PIN_A != "000000" else "111111", "user_agent": "ua"})
check("activate wrong PIN -> 200 ok:false", st == 200 and j["ok"] is False and "PIN" in j["error"], (st, j))
st, j, _ = call("POST", "/api/employee/activate", raw="{bad")
check("activate malformed -> 400 {ok:false}", st == 400 and j == {"ok": False, "error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
st, j, _ = call("POST", "/api/employee/activate", body={"pin": PIN_A, "user_agent": "Mozilla/5.0 test"})
check("activate -> {ok,token,employee}", st == 200 and j["ok"] and len(j["token"]) == 64 and j["employee"] == {"id": E_A, "name": "เอ", "nickname": "เอ"}, (st, j))
TK_A = j["token"]
check("device user_agent stored", db("select user_agent from public.devices where employee_id=%s", (E_A,)) == "Mozilla/5.0 test")
st, j, _ = call("POST", "/api/employee/activate", body={"pin": PIN_A})
check("PIN works only once", j["ok"] is False)
tokens = {E_A: TK_A}
for e in (E_B, E_C):
    p = A("POST", f"/api/admin/employees/{e}/pin")[1]["pin"]
    tokens[e] = call("POST", "/api/employee/activate", body={"pin": p})[1]["token"]
st, j, _ = call("GET", "/api/employee/me", TK_A)
check("emp me ok", st == 200 and j["ok"] and j["employee"]["name"] == "เอ" and len(j["branches"]) == 1 and j["branches"][0]["id"] == BR, j)
check("emp me: timestamps carry +07:00", re.search(r"\+07:00$", j["now"]) is not None, j["now"])
check("emp me: no money fields", "hourly" not in json.dumps(j) and "salary" not in json.dumps(j))
for label, (st, j, _) in {"no token": call("GET", "/api/employee/me"), "bad token": call("GET", "/api/employee/me", "x" * 64),
                          "short token": call("GET", "/api/employee/me", "abc")}.items():
    check(f"emp me {label} -> 200 device_revoked", st == 200 and j == {"ok": False, "error": "device_revoked"}, (st, j))
for m, p in [("POST", "/api/employee/check-in"), ("POST", "/api/employee/forgot"), ("GET", "/api/employee/month"),
             ("POST", "/api/employee/push"), ("POST", "/api/employee/push/test")]:
    st, j, _ = call(m, p, "z" * 64, {"lat": 1, "lng": 1, "date": "2026-01-01", "time": "10:00", "endpoint": "https://x", "p256dh": "a", "auth": "b"})
    check(f"{m} {p} bad token -> device_revoked", st == 200 and j == {"ok": False, "error": "device_revoked"}, (st, j))

# ------------------------------------------------------------------ check-in
TODAY = db("select (now() at time zone 'Asia/Bangkok')::date")
st, j, _ = A("PUT", "/api/admin/shifts", {"employee_id": E_A, "date": str(TODAY), "start": "00:00", "end": "23:59", "branch_id": BR})
check("PUT shift -> {ok:true}", st == 200 and j == {"ok": True}, (st, j))
st, j, _ = call("POST", "/api/employee/check-in", TK_A, {"lat": 13.7800, "lng": 100.5018, "accuracy": 12})
check("check-in outside radius -> out_of_range + distance", st == 200 and j["ok"] is False and j["error"] == "out_of_range"
      and 2500 < j["distance_m"] < 2800 and j["radius_m"] == 150 and j["branch_name"] == "ทดสอบ 2", j)
st, j, _ = call("POST", "/api/employee/check-in", TK_A, {"lat": 13.7563, "lng": 100.5019, "accuracy": 8})
check("check-in inside radius (has shift) -> approved", st == 200 and j["ok"] and j["status"] == "approved" and j["branch_name"] == "ทดสอบ 2", j)
st, j, _ = call("POST", "/api/employee/check-in", TK_A, {"lat": 13.7563, "lng": 100.5019})
check("check-in twice -> error", j["ok"] is False and "แล้ว" in j["error"], j)
st, j, _ = call("POST", "/api/employee/check-in", tokens[E_B], {"lng": 100.5})
check("check-in without lat -> ok:false", st == 200 and j["ok"] is False and "GPS" in j["error"], j)
st, j, _ = call("POST", "/api/employee/check-in", tokens[E_B], {"lat": "x"})
check("check-in bad types -> 400", st == 400 and j["ok"] is False, (st, j))
st, j, _ = call("POST", "/api/employee/check-in", tokens[E_B], {"lat": 13.7563, "lng": 100.5018})
check("check-in without shift -> pending (accuracy optional)", j["ok"] and j["status"] == "pending", j)
me = call("GET", "/api/employee/me", TK_A)[1]
check("emp me shows today's attendance + expected_end 23:59", me["attendance_today"]["has_shift"] and "T23:59:00+07:00" in me["attendance_today"]["expected_end"], me["attendance_today"])

# admin day / pending / approve
st, j, _ = A("GET", f"/api/admin/day?date={TODAY}")
rows = {r["name"]: r for r in j}
check("admin day: array of rows with state", st == 200 and isinstance(j, list) and rows["บี"]["state"] == "pending" and rows["เอ"]["state"] in ("late", "present")
      and rows["เอ"]["start_time"] == "00:00:00" and rows["เอ"]["check_in_at"].endswith("+07:00"), j)
check("admin day default = today", len(A("GET", "/api/admin/day")[1]) == len(j))
check("admin day with no shifts -> everyone 'off'", all(r["state"] == "off" for r in A("GET", "/api/admin/day?date=2020-01-01")[1]))
check("admin day bad date -> 400", A("GET", "/api/admin/day?date=nope")[0] == 400)
st, j, _ = A("GET", "/api/admin/pending")
check("pending: attendance[] / requests[]", st == 200 and set(j) == {"attendance", "requests"} and len(j["attendance"]) == 1 and j["attendance"][0]["name"] == "บี", j)
AID = j["attendance"][0]["id"]
st, j, _ = A("POST", f"/api/admin/attendance/{AID}/approve", {"start": "00:00", "end": "23:59", "branch_id": BR})
check("approve attendance -> {ok:true}", st == 200 and j == {"ok": True}, (st, j))
check("approved -> shift created", db("select count(*) from public.shifts where employee_id=%s and work_date=%s", (E_B, TODAY)) == 1)
st, j, _ = A("POST", f"/api/admin/attendance/{AID}/approve", {"start": "19:00", "end": "10:00"})
check("approve with end<start -> 400 SQL message", st == 400 and "เวลา" in j["error"], (st, j))
st, j, _ = A("POST", f"/api/admin/attendance/{AID}/approve", {"start": "25:00", "end": "26:00"})
check("approve bad time -> 400 generic", st == 400 and j == {"error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
st, j, _ = A("POST", "/api/admin/attendance/99999/approve", {"start": "10:00", "end": "19:00"})
check("approve unknown id -> 400 'ไม่พบรายการ'", st == 400 and j == {"error": "ไม่พบรายการ"}, (st, j))
st, j, _ = A("POST", "/api/admin/attendance/abc/approve", {"start": "10:00", "end": "19:00"})
check("approve non-numeric id -> 400", st == 400)
st, j, _ = A("POST", f"/api/admin/attendance/{AID}/reject")
check("reject -> {ok:true}", st == 200 and j == {"ok": True} and db("select status from public.attendance where id=%s", (AID,)) == "rejected")
st, j, _ = A("DELETE", f"/api/admin/attendance/{AID}")
check("delete attendance -> {ok:true}", st == 200 and j == {"ok": True} and db("select count(*) from public.attendance where id=%s", (AID,)) == 0)
st, j, _ = A("PUT", "/api/admin/attendance", {"employee_id": E_B, "date": str(TODAY), "time": "09:30"})
check("PUT attendance (set check-in) -> {ok:true}", st == 200 and j == {"ok": True}, (st, j))
check("set-checkin stored at 09:30 +07", db("select to_char(check_in_at at time zone 'Asia/Bangkok','HH24:MI') from public.attendance where employee_id=%s and work_date=%s", (E_B, TODAY)) == "09:30")

# forgot / decide
YDAY = TODAY - dt.timedelta(days=1)
st, j, _ = call("POST", "/api/employee/forgot", tokens[E_C], {"date": str(YDAY), "time": "10:05", "reason": "ลืมกด"})
check("forgot -> {ok:true}", st == 200 and j == {"ok": True}, (st, j))
check("forgot duplicate -> ok:false", call("POST", "/api/employee/forgot", tokens[E_C], {"date": str(YDAY), "time": "10:05"})[1]["ok"] is False)
check("forgot bad date -> 400", call("POST", "/api/employee/forgot", tokens[E_C], {"date": "26-01-01", "time": "10:05"})[0] == 400)
check("forgot bad time -> 400", call("POST", "/api/employee/forgot", tokens[E_C], {"date": str(YDAY), "time": "xx"})[0] == 400)
check("forgot too old -> ok:false", call("POST", "/api/employee/forgot", tokens[E_C], {"date": str(TODAY - dt.timedelta(days=30)), "time": "10:00"})[1]["ok"] is False)
req = A("GET", "/api/admin/pending")[1]["requests"]
check("pending requests include it", len(req) == 1 and req[0]["name"] == "ซี2" and req[0]["requested_time"] == "10:05" and req[0]["reason"] == "ลืมกด", req)
RID = req[0]["id"]
st, j, _ = A("POST", f"/api/admin/requests/{RID}/decide", {"approve": True, "time": "10:20"})
check("decide approve w/o shift -> 400 'ไม่มีกะ'", st == 400 and "ไม่มีกะ" in j["error"], (st, j))
st, j, _ = A("POST", f"/api/admin/requests/{RID}/decide", {"approve": True, "time": "10:20", "start": "10:00", "end": "19:00", "branch_id": BR})
check("decide approve (owner edits time) -> {ok:true}", st == 200 and j == {"ok": True}, (st, j))
check("request became attendance 10:20", db("select to_char(check_in_at at time zone 'Asia/Bangkok','HH24:MI')||status from public.attendance where employee_id=%s and work_date=%s", (E_C, YDAY)) == "10:20approved")
st, j, _ = A("POST", f"/api/admin/requests/{RID}/decide", {"approve": False})
check("decide twice -> 400 'ตัดสินไปแล้ว'", st == 400 and "แล้ว" in j["error"], (st, j))
call("POST", "/api/employee/forgot", tokens[E_C], {"date": str(TODAY - dt.timedelta(days=2)), "time": "11:00", "reason": "x"})
rid2 = A("GET", "/api/admin/pending")[1]["requests"][0]["id"]
st, j, _ = A("POST", f"/api/admin/requests/{rid2}/decide", {"approve": False})
check("decide reject -> {ok:true}", st == 200 and j == {"ok": True} and db("select status from public.checkin_requests where id=%s", (rid2,)) == "rejected")
me = call("GET", "/api/employee/me", tokens[E_C])[1]
check("emp me requests reflect decisions", sorted(r["status"] for r in me["requests"]) == ["approved", "rejected"], me["requests"])

# ------------------------------------------------------------------ shifts CRUD + copy week
W1, W2 = dt.date(2027, 3, 1), dt.date(2027, 3, 8)  # Mondays
for d, s, e in [(W1, "10:00", "19:00"), (W1 + dt.timedelta(days=1), "11:00", "20:00")]:
    A("PUT", "/api/admin/shifts", {"employee_id": E_C, "date": str(d), "start": s, "end": e, "branch_id": BR})
A("PUT", "/api/admin/shifts", {"employee_id": E_C, "date": str(W1), "start": "09:00", "end": "18:00"})
st, j, _ = A("GET", f"/api/admin/shifts?from={W1}&to={W1 + dt.timedelta(days=6)}")
check("GET shifts range (HH:MM, upsert, branch null)", st == 200 and len(j) == 2 and j[0]["start_time"] == "09:00" and j[0]["end_time"] == "18:00"
      and j[0]["branch_id"] is None and j[1]["branch_id"] == BR and j[0]["work_date"] == str(W1), j)
check("GET shifts missing params -> 400", A("GET", "/api/admin/shifts")[0] == 400)
st, j, _ = A("PUT", "/api/admin/shifts", {"employee_id": E_C, "date": str(W1), "start": "19:00", "end": "10:00"})
check("shift end<start -> 400 SQL message", st == 400 and "เวลาเลิก" in j["error"], (st, j))
st, j, _ = A("PUT", "/api/admin/shifts", {"employee_id": 99999, "date": str(W1), "start": "10:00", "end": "19:00"})
check("shift unknown employee -> 400 generic (FK)", st == 400 and j == {"error": "ข้อมูลไม่ถูกต้อง"}, (st, j))
st, j, _ = A("POST", "/api/admin/shifts/copy-week", {"src_monday": str(W1), "dst_monday": str(W2)})
check("copy-week -> {count:2}", st == 200 and j == {"count": 2}, (st, j))
check("copy-week again -> {count:0}", A("POST", "/api/admin/shifts/copy-week", {"src_monday": str(W1), "dst_monday": str(W2)})[1] == {"count": 0})
check("copy-week bad body -> 400", A("POST", "/api/admin/shifts/copy-week", {"src_monday": "x"})[0] == 400)
st, j, _ = A("DELETE", f"/api/admin/shifts?employee_id={E_C}&date={W2}")
check("DELETE shift -> {ok:true}", st == 200 and j == {"ok": True} and db("select count(*) from public.shifts where work_date=%s", (W2,)) == 0
      and db("select count(*) from public.shifts where work_date=%s", (W2 + dt.timedelta(days=1),)) == 1)
check("DELETE shift missing params -> 400", A("DELETE", "/api/admin/shifts?date=2027-03-08")[0] == 400)

# ------------------------------------------------------------------ money examples through HTTP (docs/RULES.md)
M0 = (TODAY.replace(day=1) - dt.timedelta(days=1)).replace(day=1)  # first day of previous month
D = lambda n: M0.replace(day=n)  # noqa: E731
def day(emp, d, s, e, cin):
    A("PUT", "/api/admin/shifts", {"employee_id": emp, "date": str(d), "start": s, "end": e})
    if cin:
        assert A("PUT", "/api/admin/attendance", {"employee_id": emp, "date": str(d), "time": cin})[0] == 200
day(E_A, D(2), "10:00", "19:00", "10:00")   # 8 h = 400
day(E_A, D(3), "10:00", "21:00", "10:00")   # 8 h + 2 h OT = 550
day(E_A, D(4), "10:00", "21:00", "10:30")   # 7.5 h + 2 h OT = 525
day(E_A, D(5), "10:00", "15:00", "10:00")   # 5 h, no break = 250
day(E_A, D(6), "10:00", "19:00", None)      # absent
day(E_B, D(2), "10:00", "23:00", "10:00")   # OT 4 h on 15000/30/8*1.5 = 375
day(E_B, D(3), "10:00", "19:00", "10:45")   # late 45 min * 2 = 90
mon = M0.strftime("%Y-%m")
detail = A("GET", f"/api/admin/month/detail?month={mon}")[1]
dd = {(r["name"], r["work_date"][-2:]): r for r in detail}
pay = lambda r: float(r["pay_regular"]) + float(r["pay_ot"])  # noqa: E731
check("RULES example: 10:00-19:00 on time = 8 h = 400", pay(dd[("เอ", "02")]) == 400 and dd[("เอ", "02")]["worked_min"] == 480, dd[("เอ", "02")])
check("RULES example: 10:00-21:00 on time = 8 h + 2 h OT = 550", pay(dd[("เอ", "03")]) == 550 and dd[("เอ", "03")]["ot_min"] == 120, dd[("เอ", "03")])
check("RULES example: 10:00-21:00 arrive 10:30 = 7.5 h + 2 h OT = 525", pay(dd[("เอ", "04")]) == 525 and dd[("เอ", "04")]["late_min"] == 30
      and dd[("เอ", "04")]["reg_min"] == 450, dd[("เอ", "04")])
check("RULES example: 10:00-15:00 (5 h, no break) = 250", pay(dd[("เอ", "05")]) == 250 and dd[("เอ", "05")]["break_min"] == 0, dd[("เอ", "05")])
check("absent shift row (no money, state absent)", dd[("เอ", "06")]["state"] == "absent" and pay(dd[("เอ", "06")]) == 0 and dd[("เอ", "06")]["check_in_at"] is None, dd[("เอ", "06")])
check("detail: full-time OT = 4 h * 62.5 * 1.5 = 375", float(dd[("บี", "02")]["pay_ot"]) == 375, dd[("บี", "02")])
check("detail: full-time late deduction 45 * 2 = 90", float(dd[("บี", "03")]["late_deduct"]) == 90 and dd[("บี", "03")]["state"] == "late", dd[("บี", "03")])
st, summ, _ = A("GET", f"/api/admin/month/summary?month={mon}-17")
S = {r["name"]: r for r in summ}
check("summary: part-time total 400+550+525+250 = 1725, 1 absence", st == 200 and float(S["เอ"]["net_pay"]) == 1725 and S["เอ"]["days_absent"] == 1
      and S["เอ"]["days_worked"] == 4 and S["เอ"]["late_min"] == 30 and S["เอ"]["ot_min"] == 240, S["เอ"])
check("summary: full-time 15000 + 375 - 90 = 15285", float(S["บี"]["net_pay"]) == 15285 and float(S["บี"]["late_deduct"]) == 90, S["บี"])
check("summary default month works", A("GET", "/api/admin/month/summary")[0] == 200 and A("GET", "/api/admin/month/detail")[0] == 200)
check("summary bad month -> 400", A("GET", "/api/admin/month/summary?month=abc")[0] == 400)
em = call("GET", f"/api/employee/month?month={mon}", TK_A)[1]
check("employee month: hours/late/OT/absence, no money", em["ok"] and em["summary"]["ot_min"] == 240 and em["summary"]["late_min"] == 30
      and em["summary"]["days_absent"] == 1 and em["summary"]["worked_min"] == 480 + 600 + 570 + 300
      and "pay" not in json.dumps(em) and "deduct" not in json.dumps(em), em["summary"])
check("employee month default (no query)", call("GET", "/api/employee/month", TK_A)[1]["ok"] is True)
check("employee month > 12 months back -> ok:false", call("GET", "/api/employee/month?month=2000-01-01", TK_A)[1]["ok"] is False)
check("employee month bad param -> 400", call("GET", "/api/employee/month?month=zz", TK_A)[0] == 400)

# ------------------------------------------------------------------ push endpoints
st, j, _ = call("POST", "/api/employee/push/test", TK_A)
check("push/test before subscribe -> ok:false", j["ok"] is False)
st, j, _ = call("POST", "/api/employee/push", TK_A, {"endpoint": "http://evil", "p256dh": "a", "auth": "b"})
check("push save non-https -> ok:false", j["ok"] is False)
st, j, _ = call("POST", "/api/employee/push", TK_A, {"endpoint": "https://push.example/abc", "p256dh": "BPK", "auth": "au"})
check("push save -> {ok:true}", st == 200 and j == {"ok": True}, j)
check("emp me push_enabled", call("GET", "/api/employee/me", TK_A)[1]["push_enabled"] is True)
st, j, _ = call("POST", "/api/employee/push/test", TK_A)
check("push/test -> outbox", j == {"ok": True} and db("select count(*) from public.notifications where kind='test'") == 1)
db("delete from public.notifications")
db("delete from public.push_subscriptions")

# ------------------------------------------------------------------ status + revoke
st, j, _ = A("GET", "/api/admin/status")
check("GET status: shape", st == 200 and {"api_url", "last_cron_at", "last_push_at", "last_push_result", "has_vapid", "now", "today",
      "pending_attendance", "pending_requests"} <= set(j) and j["api_url"] == PUBLIC_URL and j["has_vapid"] is True, j)
st, j, _ = A("POST", f"/api/admin/employees/{E_C}/revoke")
check("revoke device -> {ok:true}; device stops working", st == 200 and j == {"ok": True}
      and call("GET", "/api/employee/me", tokens[E_C])[1] == {"ok": False, "error": "device_revoked"})
st, j, _ = A("POST", f"/api/admin/employees/{E_A}/pin")
check("new PIN revokes old device", call("GET", "/api/employee/me", TK_A)[1]["error"] == "device_revoked")

# ------------------------------------------------------------------ CORS (default: any origin)
st, _, r = call("OPTIONS", "/api/admin/shifts", headers={"Origin": "https://app.example", "Access-Control-Request-Method": "PUT",
                                                          "Access-Control-Request-Headers": "authorization,content-type"})
check("CORS preflight 204 + headers", st == 204 and r.headers["Access-Control-Allow-Origin"] == "*"
      and r.headers["Access-Control-Allow-Methods"] == "GET, POST, PUT, DELETE, OPTIONS"
      and r.headers["Access-Control-Allow-Headers"] == "Authorization, Content-Type" and not r.content, dict(r.headers))
_, _, r = call("GET", "/healthz", headers={"Origin": "https://app.example"})
check("CORS header on normal response", r.headers.get("Access-Control-Allow-Origin") == "*")
_, _, r = call("POST", "/api/admin/me", headers={"Origin": "https://app.example"})
check("CORS header on 401/405 errors too", r.headers.get("Access-Control-Allow-Origin") == "*")

# ------------------------------------------------------------------ /internal/tick
secret = db("select cron_secret from public.app_state")
st, j, _ = call("POST", "/internal/tick")
check("tick without secret -> 401", st == 401)
st, j, _ = call("POST", "/internal/tick", headers={"X-Cron-Secret": "wrong"})
check("tick wrong secret -> 401", st == 401 and j == {"error": "unauthorized"})
check("tick owner bearer token is not enough", call("POST", "/internal/tick", T)[0] == 401)
st, j, _ = call("POST", "/internal/tick", headers={"X-Cron-Secret": secret})
check("tick empty queue -> {ok,sent:0,failed:0,messages:0}", st == 200 and j == {"ok": True, "sent": 0, "failed": 0, "messages": 0}, j)
t0 = time.time()
for _ in range(5):
    call("POST", "/internal/tick", headers={"X-Cron-Secret": secret})
check("tick is fast when idle (5 calls < 1 s)", time.time() - t0 < 1.0, time.time() - t0)

# pg_cron -> Go: cron_tick() must queue an HTTP call that our server accepts
db("delete from net.calls")
db(db("select command from cron.jobs where name = 'yoguruto-tick'"))  # the single pg_cron job (plain SELECT net.http_post)
call_row = db("select url, headers from net.calls", one=False)
check("cron job posts to <api_url>/internal/tick with secret", len(call_row) == 1 and call_row[0][0] == PUBLIC_URL + "/internal/tick"
      and call_row[0][1]["X-Cron-Secret"] == secret, call_row)
st, j, _ = call("POST", "/internal/tick", headers=call_row[0][1])
check("tick accepts the exact headers pg_net sends", st == 200 and j["ok"] is True)

# mock push service that records what it receives
received = []
class Push(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        received.append((self.path, dict(self.headers), body))
        self.send_response({"/ok": 201, "/gone": 410}.get(self.path, 500))
        self.end_headers()
        if self.path == "/gone":
            self.wfile.write(b"gone")
srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Push)
threading.Thread(target=srv.serve_forever, daemon=True).start()
PP = srv.server_address[1]

def b64u(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()
ua = ec.generate_private_key(ec.SECP256R1())
ua_pub = ua.public_key().public_bytes(serialization.Encoding.X962, serialization.PublicFormat.UncompressedPoint)
ua_priv = ua.private_numbers().private_value.to_bytes(32, "big")
auth = os.urandom(16)
dev = db("insert into public.devices (employee_id, token_hash) values (%s, 'h1') returning id", (E_A,))
for path in ("/ok", "/gone"):
    db("insert into public.push_subscriptions (device_id, employee_id, endpoint, p256dh, auth) values (%s,%s,%s,%s,%s)",
       (dev, E_A, f"http://127.0.0.1:{PP}{path}", b64u(ua_pub), b64u(auth)))
# message 1: employee A has two subscriptions (one ok, one gone); message 2: employee B has none
db("insert into public.notifications (employee_id, work_date, kind, title, body) values (%s,%s,'start','อีก 30 นาทีเข้างาน','กะวันนี้ 10:00–19:00 น. อย่าลืมเช็คอินนะ')", (E_A, TODAY))
db("insert into public.notifications (employee_id, work_date, kind, title, body) values (%s,%s,'end','x','y')", (E_B, TODAY))
st, j, _ = call("POST", "/internal/tick", headers={"X-Cron-Secret": secret})
check("tick sends: {ok, sent:1, failed:1, messages:2}", st == 200 and j == {"ok": True, "sent": 1, "failed": 1, "messages": 2}, j)
ok = [x for x in received if x[0] == "/ok"]
check("mock push service got the message", len(ok) == 1 and len([x for x in received if x[0] == "/gone"]) == 1, received)
_, hdr, body = ok[0]
hdr = {k.lower(): v for k, v in hdr.items()}
check("push headers: aes128gcm, TTL 1800, Urgency high", hdr["content-encoding"] == "aes128gcm" and hdr["ttl"] == "1800" and hdr["urgency"] == "high", hdr)
cases = {"ece": [{"ua_private": b64u(ua_priv), "auth": b64u(auth), "body": base64.b64encode(body).decode(),
                  "plaintext": json.dumps({"title": "อีก 30 นาทีเข้างาน", "body": "กะวันนี้ 10:00–19:00 น. อย่าลืมเช็คอินนะ", "tag": "start", "url": "./"},
                                          ensure_ascii=False, separators=(",", ":"))}],
         "vapid": [{"header": hdr["authorization"], "public": vp, "aud": f"http://127.0.0.1:{PP}", "sub": PUBLIC_URL}]}
cf = tempfile.NamedTemporaryFile("w", suffix=".json", delete=False)
json.dump(cases, cf)
cf.close()
out = subprocess.run(["node", os.path.join(ROOT, "test", "ece_check.mjs"), cf.name], capture_output=True, text=True)
check("http_ece (Node reference) decrypts the payload; VAPID JWT verifies", out.returncode == 0 and out.stdout.startswith("OK 2"), out.stdout + out.stderr)
res = db("select kind, sent_at is not null, result from public.notifications order by id", one=False)
check("outbox results recorded", res[0][1] and res[0][2].count("201") == 1 and "410 gone" in res[0][2] and res[1][2] == "no_subscription", res)
check("gone endpoint (410) removed, good one kept", db("select count(*) from public.push_subscriptions") == 1
      and db("select endpoint from public.push_subscriptions").endswith("/ok"))
check("push_report: last_push_result", db("select last_push_result from public.app_state") == "ส่งสำเร็จ 1 ไม่สำเร็จ 1")
n0 = len(received)
st, j, _ = call("POST", "/internal/tick", headers={"X-Cron-Secret": secret})
check("claimed messages are not sent twice", j["messages"] == 0 and len(received) == n0)
# employee test button end-to-end: emp_test_push -> outbox -> tick -> decrypts
db("update public.devices set revoked_at = null, token_hash = encode(extensions.digest('t' || repeat('x', 63), 'sha256'), 'hex') where id = %s", (dev,))
st, j, _ = call("POST", "/api/employee/push/test", "t" + "x" * 63)
check("push/test via device token", j == {"ok": True}, j)
received.clear()
st, j, _ = call("POST", "/internal/tick", headers={"X-Cron-Secret": secret})
check("tick delivers the test notification", j["sent"] == 1 and j["failed"] == 0 and len(received) == 1, (j, received))
# no VAPID keys -> reported, nothing crashes
db("insert into public.notifications (employee_id, kind, title, body) values (%s,'test','t','b')", (E_A,))
saved = db("select vapid_private_jwk::text from public.app_state")
db("update public.app_state set vapid_private_jwk = null")
st, j, _ = call("POST", "/internal/tick", headers={"X-Cron-Secret": secret})
check("tick without VAPID private key -> failed, result no_vapid_keys", st == 200 and j["failed"] == 1 and
      db("select result from public.notifications order by id desc limit 1") == "no_vapid_keys", j)
db("update public.app_state set vapid_private_jwk = %s::jsonb", (saved,))
# secret rotation picked up after the refresh interval is not required here; unknown secrets stay rejected
check("old/unknown secret still rejected", call("POST", "/internal/tick", headers={"X-Cron-Secret": secret + "x"})[0] == 401)
srv.shutdown()

# ------------------------------------------------------------------ logs + shutdown
rc = stop()
log = open(SRV["log"], encoding="utf-8").read()
leaks = [s for s in [T, TK_A, PIN_A, OWNER_PW, "brand-new-pass", secret, vp] if s and s in log]
check("logs contain no tokens / PINs / passwords / secrets", not leaks, leaks)
check("logs are structured JSON lines", all(l.startswith("{") for l in log.strip().splitlines()))
check("graceful shutdown on SIGTERM (exit 0, logged)", rc == 0 and "shutting down" in log, (rc, log[-300:]))

# ------------------------------------------------------------------ CORS with a fixed origin list + restart reuses state
start(binary, ALLOWED_ORIGINS="https://app.example, https://other.example", PUBLIC_URL="https://api.example.com")
check("restart: owner not re-created, VAPID kept", db("select count(*) from public.owners") == 1 and db("select vapid_public from public.app_state") == vp)
check("restart: api_url updated from PUBLIC_URL", db("select api_url from public.app_state") == "https://api.example.com")
_, _, r = call("OPTIONS", "/api/employee/me", headers={"Origin": "https://app.example", "Access-Control-Request-Method": "GET"})
check("allowed origin echoed with Vary", r.status_code == 204 and r.headers["Access-Control-Allow-Origin"] == "https://app.example" and "Origin" in r.headers["Vary"], dict(r.headers))
_, _, r = call("GET", "/api/vapid-public-key", headers={"Origin": "https://evil.example"})
check("disallowed origin gets no CORS header", "Access-Control-Allow-Origin" not in r.headers)
stop()
db("update public.app_state set api_url = null")

print()
print(f"{N} checks, " + ("all passed ✅" if not FAILS else f"{len(FAILS)} FAILED:\n" + "\n".join(FAILS)))
sys.exit(1 if FAILS else 0)
