#!/usr/bin/env python3
"""Real integration test: Next.js static export -> real Go API (port 8091) -> local Postgres (DB yt_e2e).

Requires api/READY (written by the backend agent with run instructions). Override with env:
  API_CMD        shell command that starts the API (cwd = repo root). Default: build api/cmd/server (vendored)
                 into /tmp/yg-server-fe-e2e and run it, per api/READY.
  E2E_OWNER_EMAIL / E2E_OWNER_PASSWORD   bootstrap owner credentials (defaults below)
  SKIP_BUILD=1   reuse frontend/out (must have been built with NEXT_PUBLIC_API_URL=http://localhost:8091)
Everything it starts is stopped by PID at the end. Never touches DB `yt`.
"""
import os
os.environ.setdefault("NO_PROXY", "localhost,127.0.0.1")
os.environ.setdefault("no_proxy", "localhost,127.0.0.1")
import re, signal, subprocess, sys, time, urllib.request
from datetime import datetime, timedelta
from zoneinfo import ZoneInfo
from playwright.sync_api import sync_playwright

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
FE = os.path.join(ROOT, "frontend")
SHOTS = os.path.join(ROOT, "test", "screens", "integration")
os.makedirs(SHOTS, exist_ok=True)
API_PORT, SITE_PORT = 8091, 3001
API = f"http://localhost:{API_PORT}"
SITE = f"http://localhost:{SITE_PORT}"
DB = "yt_e2e"
OWNER_EMAIL = os.environ.get("E2E_OWNER_EMAIL", "owner@e2e.test")
OWNER_PW = os.environ.get("E2E_OWNER_PASSWORD", "E2e-Pass-12345")
NEW_PW = "E2e-NewPass-67890"
BKK = ZoneInfo("Asia/Bangkok")

passed, failed = 0, []
procs = []


def check(name, cond, extra=""):
    global passed
    if cond:
        passed += 1
        print(f"  ok   {name}")
    else:
        failed.append(name)
        print(f"  FAIL {name} {extra}")


def sh(cmd, **kw):
    return subprocess.run(cmd, shell=True, capture_output=True, text=True, **kw)


PG = os.environ.get("E2E_PG_DSN", "host=/tmp user=postgres")  # e.g. "host=localhost port=5433 user=postgres password=postgres"


def setup_db():
    import psycopg2
    c = psycopg2.connect(PG + " dbname=postgres"); c.autocommit = True
    cur = c.cursor()
    cur.execute(f"drop database if exists {DB} with (force)")
    cur.execute(f"create database {DB}")
    c.close()
    c = psycopg2.connect(PG + f" dbname={DB}"); c.autocommit = True
    c.cursor().execute(open(os.path.join(ROOT, "test", "stub.sql"), encoding="utf-8").read())
    c.close()
    # the Go server migrates the schema on start


def start_api():
    """Build (api/READY step 1) and start the Go API on :8091 against DB yt_e2e."""
    env = dict(os.environ, DATABASE_URL=f"{PG} dbname={DB} sslmode=disable", PORT=str(API_PORT),
               OWNER_EMAIL=OWNER_EMAIL, OWNER_PASSWORD=OWNER_PW, PUBLIC_URL=API, ALLOWED_ORIGINS="*",
               NO_PROXY="localhost,127.0.0.1", no_proxy="localhost,127.0.0.1")
    if os.environ.get("API_CMD"):
        cmd = os.environ["API_CMD"]
    else:
        b = subprocess.run("go build -mod=vendor -o /tmp/yg-server-fe-e2e ./cmd/server", shell=True, cwd=os.path.join(ROOT, "api"),
                           capture_output=True, text=True)
        if b.returncode != 0:
            sys.exit("go build failed\n" + b.stderr[-1500:])
        cmd = "exec /tmp/yg-server-fe-e2e"
    print("  API command:", cmd)
    log = open("/tmp/e2e_api.log", "w")
    p = subprocess.Popen(cmd, shell=True, cwd=ROOT, env=env, stdout=log, stderr=subprocess.STDOUT, preexec_fn=os.setsid)
    procs.append(p)
    for _ in range(120):
        try:
            if urllib.request.urlopen(API + "/healthz", timeout=1).status == 200:
                return
        except Exception:
            time.sleep(0.5)
    sys.exit("API did not become healthy; see /tmp/e2e_api.log\n" + open("/tmp/e2e_api.log").read()[-1500:])


def stop_all():
    for p in procs:
        try:
            os.killpg(os.getpgid(p.pid), signal.SIGTERM)
        except Exception:
            pass
    for p in procs:
        try:
            p.wait(timeout=8)
        except Exception:
            try: os.killpg(os.getpgid(p.pid), signal.SIGKILL)
            except Exception: pass


def shot(page, name):
    page.wait_for_timeout(250)
    page.screenshot(path=os.path.join(SHOTS, name + ".png"))


def text(page):
    return page.inner_text("body")


def hhmm(d):
    return d.strftime("%H:%M")


def run(browser):
    now = datetime.now(BKK)
    today = now.date()
    yday = today - timedelta(days=1)
    today_s, yday_s = today.isoformat(), yday.isoformat()
    monday = today - timedelta(days=today.weekday())
    # today's shift starts ~5 minutes ago so the employee is a few minutes late (never crosses midnight)
    start_dt = max(now - timedelta(minutes=5), now.replace(hour=0, minute=0, second=0, microsecond=0))
    start_s = hhmm(start_dt)
    end_s = hhmm(min(start_dt + timedelta(hours=9), now.replace(hour=23, minute=59)))
    # branch right where the "phones" are
    LAT, LNG = 13.7456, 100.5342
    NAME = "ทดสอบ เอนด์ทูเอนด์"

    # ================================================================ owner: login + setup
    print("== owner: login, branch, employee, PIN, shifts")
    octx = browser.new_context(viewport=dict(width=1280, height=800), locale="th-TH", timezone_id="America/Los_Angeles",
                               geolocation=dict(latitude=LAT, longitude=LNG, accuracy=8), permissions=["geolocation"], accept_downloads=True)
    owner = octx.new_page()
    errors = []
    owner.on("pageerror", lambda e: errors.append(str(e)))
    owner.goto(SITE + "/admin/")
    owner.wait_for_selector("#loginForm")
    owner.fill("#email", OWNER_EMAIL); owner.fill("#pw", "definitely-wrong")
    owner.click("#loginBtn")
    owner.wait_for_selector("text=อีเมลหรือรหัสผ่านไม่ถูกต้อง")
    check("real API: wrong password -> Thai 401 message", True)
    owner.fill("#pw", OWNER_PW); owner.click("#loginBtn")
    owner.wait_for_selector("#bar", timeout=60000)
    check("owner login with bootstrap credentials", True)
    tok = owner.evaluate("localStorage.getItem('yg_owner_token')")
    check("owner token stored (opaque, long)", bool(tok) and len(tok) >= 32, str(tok))
    owner.wait_for_selector("h1")
    shot(owner, "01_owner_today_empty")

    # settings: branch with coordinates near the test phones
    owner.click("a[href='#settings']")
    owner.wait_for_selector("#setForm")
    st = text(owner)
    check("settings: system status shows api_url", API in st, st[-500:])
    check("settings: VAPID key generated by Go", "พร้อม" in st.split("คีย์แจ้งเตือน")[1][:40], st[-400:])
    check("settings: owner email shown", OWNER_EMAIL in st)
    if owner.locator("#branches .item").count() == 0:
        owner.click("#addBranch")
    b = owner.locator("#branches .item").first
    b.locator(".bName").fill("สาขาทดสอบ")
    b.locator(".bHere").click()  # uses mocked geolocation = LAT/LNG
    owner.wait_for_function("() => document.querySelector('#branches .bLat').value !== ''")
    b.locator(".bRad").fill("150")
    b.locator(".bSave").click()
    owner.wait_for_selector("text=บันทึกสาขาแล้ว")
    owner.reload(); owner.wait_for_selector("#setForm")
    b = owner.locator("#branches .item").first
    check("branch saved with coordinates (survives reload)", abs(float(b.locator(".bLat").input_value()) - LAT) < 1e-5 and abs(float(b.locator(".bLng").input_value()) - LNG) < 1e-5
          and b.locator(".bName").input_value() == "สาขาทดสอบ")
    # grace 0 is the default; make it explicit through the UI
    owner.fill("#sGrace", "0"); owner.click("#setSave")
    owner.wait_for_selector("text=บันทึกกติกาแล้ว")
    check("settings saved through real API", True)
    shot(owner, "02_owner_settings")

    # employee
    owner.click("a[href='#staff']")
    owner.wait_for_selector("#addEmp")
    owner.click("#addEmp"); owner.wait_for_selector("#empForm")
    owner.fill("#fName", NAME); owner.fill("#fNick", "อีทูอี"); owner.fill("#fHourly", "50")
    owner.click("#empSave")
    owner.wait_for_selector("#pinShow")
    pin1 = owner.inner_text("#pinShow").strip()
    check("PIN dialog shows 6 digits", re.fullmatch(r"\d{6}", pin1) is not None, pin1)
    shot(owner, "03_owner_pin")
    owner.click("button:has-text('เสร็จแล้ว')")
    owner.wait_for_selector(f"tr:has-text('{NAME}') [data-pin]")
    emp_id = owner.locator(f"tr:has-text('{NAME}') [data-pin]").get_attribute("data-pin")
    try:
        owner.wait_for_selector(f"tr:has-text('{NAME}'):has-text('รอใส่ PIN')", timeout=15000)
    except Exception:
        pass
    check("employee listed with 'รอใส่ PIN'", "รอใส่ PIN" in owner.locator(f"tr:has-text('{NAME}')").inner_text())

    # shifts: yesterday 10:00-19:00 (for the forgot request), today ~now
    owner.click("a[href='#schedule']")
    owner.wait_for_selector("table.grid")

    def set_shift(day_s, a, z):
        owner.locator(f"button.cell[data-e='{emp_id}'][data-d='{day_s}']").click()
        owner.wait_for_selector("#sForm")
        owner.fill("#sStart", a); owner.fill("#sEnd", z)
        owner.click("#sSave")
        owner.wait_for_selector("text=บันทึกกะแล้ว")
        owner.wait_for_selector("#sForm", state="detached")

    if yday < monday:
        owner.click("#wPrev"); owner.wait_for_selector(f"button.cell[data-e='{emp_id}'][data-d='{yday_s}']")
        set_shift(yday_s, "10:00", "19:00")
        owner.click("#wThis"); owner.wait_for_selector(f"button.cell[data-e='{emp_id}'][data-d='{today_s}']")
    else:
        set_shift(yday_s, "10:00", "19:00")
    set_shift(today_s, start_s, end_s)
    cell = owner.locator(f"button.cell.has[data-e='{emp_id}'][data-d='{today_s}']")
    check("today's shift cell shows saved range", f"{start_s}–{end_s}" in cell.inner_text(), cell.inner_text())
    shot(owner, "04_owner_schedule")

    # ================================================================ employee: activate + check in
    print("== employee: activate, out of range, check in, forgot")
    ectx = browser.new_context(viewport=dict(width=390, height=844), is_mobile=True, has_touch=True, device_scale_factor=2, locale="th-TH",
                               timezone_id="America/New_York", geolocation=dict(latitude=LAT + 0.05, longitude=LNG + 0.05, accuracy=10),
                               permissions=["geolocation"])
    emp = ectx.new_page()
    eerr = []
    emp.on("pageerror", lambda e: eerr.append(str(e)))
    emp.goto(SITE + "/")
    emp.wait_for_selector("#pinForm")
    emp.fill("#pin", "000000"); emp.click("#pinBtn")
    emp.wait_for_selector(".notice.bad")
    check("wrong PIN rejected by real API (Thai message)", re.search(r"[\u0E00-\u0E7F]", emp.inner_text(".notice.bad")) is not None, emp.inner_text(".notice.bad"))
    emp.fill("#pin", pin1); emp.click("#pinBtn")
    emp.wait_for_selector("#punch", timeout=60000)
    dev = emp.evaluate("localStorage.getItem('yg_device_token')")
    check("PIN activation stores 64-hex device token", bool(dev) and re.fullmatch(r"[0-9a-f]{64}", dev) is not None, str(dev))
    t = text(emp)
    check("today shows my shift from the owner's schedule", f"{start_s}–{end_s}" in t, t[:300])
    shot(emp, "05_emp_today_before")

    # same PIN a second time must fail (single use)
    emp2ctx = browser.new_context(viewport=dict(width=390, height=844), locale="th-TH")
    p2 = emp2ctx.new_page(); p2.goto(SITE + "/"); p2.wait_for_selector("#pinForm")
    p2.fill("#pin", pin1); p2.click("#pinBtn")
    p2.wait_for_selector(".notice.bad")
    check("PIN is single-use (second device rejected)", p2.locator("#punch").count() == 0)
    emp2ctx.close()

    emp.click("#punch")
    emp.wait_for_selector("text=อยู่นอกพื้นที่ร้าน")
    t = text(emp)
    check("far away -> out_of_range with distance and branch", "สาขาทดสอบ" in t and re.search(r"\d", t) is not None and "ม." in t)
    shot(emp, "06_emp_out_of_range")
    ectx.set_geolocation(dict(latitude=LAT + 0.0003, longitude=LNG, accuracy=8))  # ~33 m
    emp.click("#punch")
    emp.wait_for_selector(".stamp", timeout=30000)
    t = text(emp)
    ci = re.search(r"(\d{2}):(\d{2})", emp.inner_text(".stamp"))
    check("stamp shows check-in time", ci is not None)
    check("leave time = shift end", end_s in t, t)
    late_m = re.search(r"สาย (?:(\d+) ชม\. ?)?(\d+)? ?นาที", t)
    check("late chip present (shift started ~5 min ago)", late_m is not None or "ตรงเวลา" in t, t)
    late_today = 0
    if late_m:
        late_today = int(late_m.group(1) or 0) * 60 + int(late_m.group(2) or 0)
    emp.wait_for_timeout(500)
    shot(emp, "07_emp_today_after")
    emp.reload(); emp.wait_for_selector(".stamp")
    check("after reload still shows stamp (server state)", True)

    # forgot request for yesterday 10:00
    emp.click("[role=tab]:has-text('ลืมเช็คอิน')")
    emp.fill("#fDate", yday_s); emp.fill("#fTime", "10:00"); emp.fill("#fReason", "ลืมกด (ทดสอบ)")
    emp.click("#fBtn")
    emp.wait_for_selector(".rows .chip.pending")
    check("forgot request submitted and listed as pending", "ลืมกด (ทดสอบ)" in text(emp))
    # >14 days back must be rejected by server (client min attr removed to hit the API)
    emp.evaluate("document.getElementById('fDate').removeAttribute('min')")
    emp.fill("#fDate", (today - timedelta(days=30)).isoformat()); emp.fill("#fTime", "10:00")
    emp.click("#fBtn")
    emp.wait_for_selector(".notice.bad")
    check("server rejects forgot request older than 14 days (Thai error)", re.search(r"[\u0E00-\u0E7F]", emp.inner_text(".notice.bad")) is not None, emp.inner_text(".notice.bad"))
    shot(emp, "08_emp_forgot")

    # ================================================================ owner: approve forgot request
    print("== owner: today view, approve, month, CSV")
    owner.click("a[href='#approve']")
    owner.wait_for_selector("[data-req]")
    check("owner sees the request", NAME.split()[0] in text(owner) and "ลืมกด (ทดสอบ)" in text(owner))
    check("approve nav badge counts 1", owner.inner_text("#badge").strip() == "1")
    owner.fill("[data-req] .rTime", "10:15")
    shot(owner, "09_owner_approve")
    owner.click("[data-req] .rOk")
    owner.wait_for_selector("text=อนุมัติแล้ว")
    owner.wait_for_selector("[data-req]", state="detached")
    check("request approved and removed from queue", True)

    owner.click("a[href='#today']")
    owner.wait_for_selector("table.t")
    t = text(owner)
    check("owner today: employee checked in with branch + distance", NAME in t and "สาขาทดสอบ" in t and "ห่าง" in t, t)
    shot(owner, "10_owner_today")

    # month view
    owner.click("a[href='#month']")
    owner.wait_for_selector("tr[data-emp]")
    ym_today, ym_yday = today_s[:7], yday_s[:7]
    if ym_yday != ym_today:
        owner.click("#mPrev"); owner.wait_for_selector("tr[data-emp]")
    owner.click(f"tr[data-emp='{emp_id}'] .link-btn")
    owner.wait_for_selector("tr[data-emp] + tr table")
    detail = owner.locator("tr[data-emp] + tr").inner_text()
    check("month detail row for yesterday: 7.75 h and 387.50 baht (10:15 arrival, 8 h shift - 15 min, 50/h)",
          "7.75" in detail and "387.50" in detail, detail)
    check("month detail marks yesterday as late 15 min", "สาย 15 นาที" in detail, detail)
    shot(owner, "11_owner_month")
    with owner.expect_download() as d1:
        owner.click("#csvDet")
    raw = open(d1.value.path(), "rb").read()
    s = raw.decode("utf-8-sig")
    check("detail CSV has BOM and Thai header", raw[:3] == b"\xef\xbb\xbf" and s.startswith("วันที่,พนักงาน"))
    line = [l for l in s.splitlines() if l.startswith(yday_s)]
    check("detail CSV yesterday row: late 15, worked 7.75, pay 387.50",
          bool(line) and ",15," in line[0] and "7.75" in line[0] and "387.50" in line[0] and "คำขอลืมเช็คอิน" in line[0], str(line))
    with owner.expect_download() as d2:
        owner.click("#csvSum")
    raw = open(d2.value.path(), "rb").read()
    s = raw.decode("utf-8-sig")
    check("summary CSV has BOM, Thai header, employee row", raw[:3] == b"\xef\xbb\xbf" and s.startswith("เดือน,พนักงาน") and NAME in s, s)
    if ym_yday == ym_today:
        row = [l for l in s.splitlines() if NAME in l][0].split(",")
        # columns: เดือน,พนักงาน,ชื่อเล่น,ประเภท,ค่าแรง/ชม.,เงินเดือน,หักสาย/นาที,วันทำงาน,ขาด,รออนุมัติ,ชม.ทำงาน,ชม.ปกติ,ชม.OT,สาย(ครั้ง),สาย(นาที),...
        check("summary CSV: 2 days worked, 0 absent, late minutes = 15 + today's", row[7] == "2" and row[8] == "0" and int(row[14]) == 15 + late_today, str(row))
        check("summary CSV: hourly rate 50.00", row[4] == "50.00")

    # employee month: hours & late, no money
    emp.click("[role=tab]:has-text('สรุปเดือน')")
    emp.wait_for_selector(".stats")
    if ym_yday != ym_today:
        emp.click("#mPrev"); emp.wait_for_selector(".stats")
    t = text(emp)
    check("employee month shows hours/late/days, NO money", "ชั่วโมงทำงาน" in t and "มาสาย" in t and not re.search(r"บาท|฿|\d,\d{3}\.\d{2}|387", t), t)
    check("employee month lists yesterday as late 15 min", "สาย 15 นาที" in t, t)
    shot(emp, "12_emp_month")

    # ================================================================ owner re-issues PIN -> old device revoked
    print("== revoke by re-issuing PIN, password change, rate limit")
    owner.click("a[href='#staff']")
    owner.wait_for_selector(f"tr:has-text('{NAME}') [data-pin]")
    check("staff list shows device bound + push off", "ผูกเครื่องแล้ว" in owner.locator(f"tr:has-text('{NAME}')").inner_text())
    owner.click(f"tr:has-text('{NAME}') [data-pin]")
    owner.click("#cOk")
    owner.wait_for_selector("#pinShow")
    pin2 = owner.inner_text("#pinShow").strip()
    check("re-issued PIN differs", re.fullmatch(r"\d{6}", pin2) is not None and pin2 != pin1)
    owner.keyboard.press("Escape")
    emp.reload()
    emp.wait_for_selector("#pinForm", timeout=30000)
    check("old device -> device_revoked -> PIN screen (token cleared)", emp.evaluate("localStorage.getItem('yg_device_token')") is None)
    emp.fill("#pin", pin2); emp.click("#pinBtn")
    emp.wait_for_selector("#punch, .stamp", timeout=30000)
    check("re-activation with the new PIN works and keeps today's stamp", emp.locator(".stamp").count() == 1)
    check("no uncaught page errors (employee)", not eerr, str(eerr))

    # password change
    owner.click("a[href='#settings']")
    owner.wait_for_selector("#pwForm")
    owner.fill("#pwCur", OWNER_PW); owner.fill("#pwNew", NEW_PW); owner.fill("#pwCf", NEW_PW)
    owner.click("#pwSave")
    owner.wait_for_selector("text=เปลี่ยนรหัสผ่านแล้ว")
    check("password changed through real API", True)
    owner.fill("#pwCur", "not-the-current"); owner.fill("#pwNew", NEW_PW + "x"); owner.fill("#pwCf", NEW_PW + "x")
    owner.click("#pwSave")
    owner.wait_for_selector("text=ไม่ถูกต้อง")
    check("wrong current password rejected (Thai message)", True)
    owner.click("#logout")
    owner.wait_for_selector("#loginForm")
    check("logout clears token", owner.evaluate("localStorage.getItem('yg_owner_token')") is None)
    owner.fill("#email", OWNER_EMAIL); owner.fill("#pw", OWNER_PW); owner.click("#loginBtn")
    owner.wait_for_selector(".notice.bad")
    check("old password no longer works", owner.locator("#bar").count() == 0)
    owner.fill("#pw", NEW_PW); owner.click("#loginBtn")
    owner.wait_for_selector("#bar", timeout=30000)
    check("new password works", True)
    # old token must be dead: reuse the pre-logout token
    owner.evaluate("t => localStorage.setItem('yg_owner_token', t)", tok)
    owner.reload()
    owner.wait_for_selector("#loginForm", timeout=30000)
    check("revoked session token -> back to login (401 handled)", "กรุณาเข้าสู่ระบบอีกครั้ง" in text(owner))

    # rate limit (soft: threshold is backend-defined)
    got429 = False
    for i in range(15):
        owner.fill("#email", OWNER_EMAIL); owner.fill("#pw", f"bad-{i}")
        with owner.expect_response(lambda r: "/api/admin/login" in r.url):
            owner.click("#loginBtn")
        owner.wait_for_selector(".notice.bad")
        owner.wait_for_timeout(150)
        if "รอ 15 นาที" in text(owner):
            got429 = True
            break
    check("repeated bad logins eventually show the 429 rate-limit message", got429)
    shot(owner, "13_owner_rate_limited")
    check("no uncaught page errors (owner)", not errors, str(errors))
    octx.close(); ectx.close()


def main():
    if not os.path.exists(os.path.join(ROOT, "api", "READY")) and not os.environ.get("API_CMD"):
        print("api/READY not found: the backend is not ready yet. Nothing was run.")
        sys.exit(2)
    try:
        print("== setup")
        setup_db()
        start_api()
        if not os.environ.get("SKIP_BUILD"):
            env = dict(os.environ, NEXT_PUBLIC_API_URL=API)
            r = subprocess.run(["npm", "run", "build"], cwd=FE, env=env, capture_output=True, text=True)
            if r.returncode != 0:
                sys.exit("frontend build failed\n" + r.stdout[-1500:] + r.stderr[-1500:])
        srv = subprocess.Popen([sys.executable, "-m", "http.server", str(SITE_PORT), "--directory", os.path.join(FE, "out")],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, preexec_fn=os.setsid)
        procs.append(srv)
        time.sleep(1)
        with sync_playwright() as p:
            browser = p.chromium.launch()
            run(browser)
            browser.close()
    finally:
        stop_all()
    print(f"\n{passed} passed, {len(failed)} failed")
    for f in failed:
        print("  FAILED:", f)
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
