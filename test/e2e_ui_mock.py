#!/usr/bin/env python3
"""Mocked UI test: serves frontend/out and fakes the Go API with Playwright route interception.

Usage:  python3 test/e2e_ui_mock.py            (builds the frontend first; SKIP_BUILD=1 to reuse frontend/out)
Screenshots go to test/screens/.
"""
import json, os, re, subprocess, sys, time, signal
from urllib.parse import urlparse, parse_qs
from playwright.sync_api import sync_playwright

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
FE = os.path.join(ROOT, "frontend")
SHOTS = os.path.join(ROOT, "test", "screens")
os.makedirs(SHOTS, exist_ok=True)
API = "http://localhost:3999"
SITE = "http://localhost:3000"
TODAY = "2026-12-21"  # Monday

passed, failed = 0, []


def check(name, cond, extra=""):
    global passed
    if cond:
        passed += 1
        print(f"  ok   {name}")
    else:
        failed.append(name)
        print(f"  FAIL {name} {extra}")


# ---------------------------------------------------------------- fixtures
SETTINGS = dict(shop_name="Yoguruto", grace_minutes=0, notify_before_minutes=30, standard_minutes=540, ot_multiplier=1.5,
                ft_days_per_month=30, ft_hours_per_day=8, break_minutes=60, break_min_shift_minutes=360)
BRANCHES = [
    dict(id=1, name="สาขาสยาม", lat=13.7456, lng=100.5342, radius_m=150, active=True),
    dict(id=2, name="สาขาอารีย์", lat=13.7790, lng=100.5448, radius_m=150, active=True),
]


def employees():
    return [
        dict(id=1, name="สมหญิง ใจดี", nickname="หญิง", emp_type="part_time", hourly_rate=50, monthly_salary=0, late_rate_per_min=0,
             home_branch_id=1, active=True, pin_pending=False, pin_issued_at=None,
             device=dict(created_at="2026-12-01T10:00:00+07:00", last_seen_at="2026-12-21T09:20:00+07:00", user_agent="x"), push=True),
        dict(id=2, name="ธนากร รักงาน", nickname="นะ", emp_type="full_time", hourly_rate=0, monthly_salary=15000, late_rate_per_min=5,
             home_branch_id=2, active=True, pin_pending=True, pin_issued_at="2026-12-20T10:00:00+07:00", device=None, push=False),
        dict(id=3, name="พิมพ์ชนก สุขใจ", nickname=None, emp_type="part_time", hourly_rate=55, monthly_salary=0, late_rate_per_min=0,
             home_branch_id=1, active=True, pin_pending=False, pin_issued_at=None, device=None, push=False),
    ]


def new_state():
    return dict(
        token_ok=True, calls=[], held=[], hold_paths=[],
        checkin="ok",  # ok | out | pending
        has_shift=True, attendance=None, requests=[],
        revoke_month=False, expired=False, login_mode="ok", pw_mode="ok",
        employees=employees(), branches=[dict(b) for b in BRANCHES], settings=dict(SETTINGS),
        shifts=[
            dict(id=1, employee_id=1, work_date="2026-12-21", start_time="10:00", end_time="19:00", branch_id=1, note=None, attendance="approved"),
            dict(id=2, employee_id=1, work_date="2026-12-22", start_time="10:00", end_time="21:00", branch_id=1, note=None, attendance=None),
            dict(id=3, employee_id=2, work_date="2026-12-21", start_time="09:00", end_time="18:00", branch_id=2, note=None, attendance=None),
            dict(id=4, employee_id=2, work_date="2026-12-23", start_time="09:00", end_time="18:00", branch_id=2, note=None, attendance=None),
        ],
        pend_att=[dict(id=11, employee_id=3, name="พิมพ์ชนก สุขใจ", nickname=None, work_date=TODAY, check_in_at="2026-12-21T11:02:00+07:00",
                       branch_id=1, branch_name="สาขาสยาม", distance_m=42, shift_start=None, shift_end=None)],
        pend_req=[dict(id=21, employee_id=1, name="สมหญิง ใจดี", nickname="หญิง", work_date="2026-12-20", requested_time="09:55",
                       reason="แบตมือถือหมด", created_at="2026-12-21T08:00:00+07:00", shift_start=None, shift_end=None, branch_id=1),
                  dict(id=22, employee_id=2, name="ธนากร รักงาน", nickname="นะ", work_date="2026-12-19", requested_time="08:58",
                       reason=None, created_at="2026-12-21T08:10:00+07:00", shift_start="09:00", shift_end="18:00", branch_id=2)],
    )


def me_payload(S):
    sh = None
    if S["has_shift"]:
        sh = dict(work_date=TODAY, start_time="10:00:00", end_time="19:00:00", branch_name="สาขาสยาม")
    att = S["attendance"]
    return dict(
        ok=True, now="2026-12-21T09:30:00+07:00", today=TODAY,
        employee=dict(id=1, name="สมหญิง ใจดี", nickname="หญิง", emp_type="part_time"),
        settings=dict(grace_minutes=0, notify_before_minutes=30, standard_minutes=540, shop_name="Yoguruto"),
        branches=BRANCHES, shift_today=sh, attendance_today=att,
        upcoming=[
            dict(work_date="2026-12-21", start_time="10:00:00", end_time="19:00:00", branch_name="สาขาสยาม"),
            dict(work_date="2026-12-22", start_time="10:00:00", end_time="21:00:00", branch_name="สาขาสยาม"),
            dict(work_date="2026-12-24", start_time="12:00:00", end_time="18:00:00", branch_name=None),
        ],
        requests=S["requests"], push_enabled=False)


EMP_MONTH = dict(ok=True, month="2026-12-01",
                 summary=dict(days_worked=14, days_absent=1, days_pending=1, worked_min=6720, reg_min=6240, ot_min=480, late_days=3, late_min=47),
                 days=[
                     dict(work_date="2026-12-20", start_time="10:00:00", end_time="19:00:00", check_in_at="2026-12-20T10:12:00+07:00", status="approved", state="late",
                          branch_name="สาขาสยาม", break_min=60, late_min=12, worked_min=468, ot_min=0),
                     dict(work_date="2026-12-19", start_time="10:00:00", end_time="21:00:00", check_in_at="2026-12-19T09:58:00+07:00", status="approved", state="present",
                          branch_name="สาขาสยาม", break_min=60, late_min=0, worked_min=480, ot_min=120),
                     dict(work_date="2026-12-18", start_time="10:00:00", end_time="19:00:00", check_in_at=None, status=None, state="absent",
                          branch_name="สาขาสยาม", break_min=0, late_min=0, worked_min=0, ot_min=0),
                     dict(work_date="2026-12-17", start_time=None, end_time=None, check_in_at="2026-12-17T11:05:00+07:00", status="pending", state="pending",
                          branch_name="สาขาสยาม", break_min=0, late_min=0, worked_min=0, ot_min=0),
                 ])

DAY_ROWS = [
    dict(employee_id=1, name="สมหญิง ใจดี", nickname="หญิง", emp_type="part_time", shift_id=1, start_time="10:00:00", end_time="19:00:00", shift_branch="สาขาสยาม",
         attendance_id=101, check_in_at="2026-12-21T10:12:00+07:00", status="approved", source="gps", checkin_branch="สาขาสยาม", late_min=12,
         expected_end="2026-12-21T19:00:00+07:00", distance_m=23.4, accuracy_m=12, state="late"),
    dict(employee_id=2, name="ธนากร รักงาน", nickname="นะ", emp_type="full_time", shift_id=3, start_time="09:00:00", end_time="18:00:00", shift_branch="สาขาอารีย์",
         attendance_id=None, check_in_at=None, status=None, source=None, checkin_branch=None, late_min=None, expected_end=None, distance_m=None,
         accuracy_m=None, state="not_in"),
    dict(employee_id=3, name="พิมพ์ชนก สุขใจ", nickname=None, emp_type="part_time", shift_id=None, start_time=None, end_time=None, shift_branch=None,
         attendance_id=102, check_in_at="2026-12-21T11:02:00+07:00", status="pending", source="gps", checkin_branch="สาขาสยาม", late_min=0,
         expected_end="2026-12-21T20:02:00+07:00", distance_m=42, accuracy_m=20, state="pending"),
]
SUMMARY = [
    dict(employee_id=1, name="สมหญิง ใจดี", nickname="หญิง", emp_type="part_time", hourly_rate=50, monthly_salary=0, late_rate_per_min=0, days_worked=14,
         days_absent=1, days_pending=1, worked_min=6720, reg_min=6240, ot_min=480, late_days=3, late_min=47, pay_regular=5200, pay_ot=600, late_deduct=0, net_pay=5800),
    dict(employee_id=2, name="ธนากร รักงาน", nickname="นะ", emp_type="full_time", hourly_rate=0, monthly_salary=15000, late_rate_per_min=5, days_worked=18,
         days_absent=0, days_pending=0, worked_min=8640, reg_min=8640, ot_min=0, late_days=2, late_min=30, pay_regular=15000, pay_ot=0, late_deduct=150, net_pay=14850),
]
DETAIL = [
    dict(employee_id=1, name="สมหญิง ใจดี", emp_type="part_time", work_date="2026-12-19", branch_name="สาขาสยาม", start_time="10:00:00", end_time="21:00:00",
         check_in_at="2026-12-19T09:58:00+07:00", state="present", source="gps", late_min=0, break_min=60, worked_min=480, ot_min=120, pay_regular=400, pay_ot=150, late_deduct=0),
    dict(employee_id=1, name="สมหญิง ใจดี", emp_type="part_time", work_date="2026-12-20", branch_name="สาขาสยาม", start_time="10:00:00", end_time="19:00:00",
         check_in_at="2026-12-20T10:12:00+07:00", state="late", source="request", late_min=12, break_min=60, worked_min=468, ot_min=0, pay_regular=390, pay_ot=0, late_deduct=0),
    dict(employee_id=2, name="ธนากร รักงาน", emp_type="full_time", work_date="2026-12-19", branch_name="สาขาอารีย์", start_time="09:00:00", end_time="18:00:00",
         check_in_at="2026-12-19T09:10:00+07:00", state="late", source="gps", late_min=10, break_min=60, worked_min=480, ot_min=0, pay_regular=0, pay_ot=0, late_deduct=50),
]
STATUS = dict(api_url="https://yoguruto-api.onrender.com", last_cron_at="2026-12-21T09:29:01+07:00", last_push_at="2026-12-21T09:00:03+07:00",
              last_push_result="ส่ง 2 สำเร็จ 0 ล้มเหลว", has_vapid=True, now="2026-12-21T09:30:00+07:00", today=TODAY, pending_attendance=1, pending_requests=2)


# ---------------------------------------------------------------- mock API
CORS = {"access-control-allow-origin": "*", "access-control-allow-headers": "Authorization, Content-Type",
        "access-control-allow-methods": "GET, POST, PUT, DELETE, OPTIONS"}


def j(route, data, status=200):
    route.fulfill(status=status, headers={**CORS, "content-type": "application/json; charset=utf-8"}, body=json.dumps(data, ensure_ascii=False))


def make_handler(S):
    def handler(route):
        req = route.request
        u = urlparse(req.url)
        path, q, m = u.path, {k: v[0] for k, v in parse_qs(u.query).items()}, req.method
        if m == "OPTIONS":
            return route.fulfill(status=204, headers=CORS)
        body = None
        if req.post_data:
            try: body = json.loads(req.post_data)
            except Exception: body = None
        S["calls"].append(dict(method=m, path=path, q=q, body=body, auth=req.headers.get("authorization")))
        if path in S["hold_paths"]:
            S["held"].append((route, path)); return
        if path == "/healthz":
            return j(route, dict(ok=True))
        if path == "/api/vapid-public-key":
            return j(route, dict(key="BPh0Zq7T1NQKcZ0V8L0w9m4Zr3Qm6kq8c1d0b8a3Zyq0n4x7mVjH5s2tW6yA1uXqE8rDfG3hJkLpOiUyTrEwQaSdFgHjKlZx"))
        if path.startswith("/api/employee/"):
            return employee_api(route, S, path[len("/api/employee"):], m, q, body)
        if path.startswith("/api/admin/"):
            return admin_api(route, S, path[len("/api/admin"):], m, q, body)
        route.fulfill(status=404, headers=CORS, body="{}")
    return handler


def employee_api(route, S, p, m, q, body):
    if p == "/activate":
        if body and body.get("pin") == "123456":
            return j(route, dict(ok=True, token="a" * 64, employee=dict(id=1, name="สมหญิง ใจดี", nickname="หญิง")))
        return j(route, dict(ok=False, error="PIN ไม่ถูกต้องหรือถูกใช้ไปแล้ว"))
    if not S["token_ok"]:
        return j(route, dict(ok=False, error="device_revoked"))
    if p == "/me":
        return j(route, me_payload(S))
    if p == "/check-in":
        if S["checkin"] == "out":
            return j(route, dict(ok=False, error="out_of_range", branch_name="สาขาสยาม", distance_m=1234, radius_m=150))
        pend = S["checkin"] == "pending"
        S["attendance"] = dict(id=1, check_in_at="2026-12-21T09:31:00+07:00", status="pending" if pend else "approved", source="gps",
                               branch_name="สาขาสยาม", late_min=0, expected_end="2026-12-21T19:00:00+07:00" if not pend else "2026-12-21T18:31:00+07:00",
                               has_shift=not pend)
        return j(route, dict(ok=True, status="pending" if pend else "approved", branch_name="สาขาสยาม", distance_m=20))
    if p == "/month":
        if S["revoke_month"]:
            S["token_ok"] = False
            return j(route, dict(ok=False, error="device_revoked"))
        return j(route, EMP_MONTH)
    if p == "/forgot":
        S["requests"].insert(0, dict(id=5, work_date=body["date"], requested_time=body["time"], reason=body["reason"], status="pending", created_at=TODAY))
        return j(route, dict(ok=True))
    if p == "/push" or p == "/push/test":
        return j(route, dict(ok=True))
    route.fulfill(status=404, headers=CORS, body="{}")


def admin_api(route, S, p, m, q, body):
    if p == "/login":
        if S["login_mode"] == "429":
            return j(route, dict(error="ลองผิดหลายครั้งเกินไป กรุณารอ 15 นาที"), 429)
        if S["login_mode"] == "401" or not body or body.get("password") != "secret-pass-1":
            return j(route, dict(error="อีเมลหรือรหัสผ่านไม่ถูกต้อง"), 401)
        return j(route, dict(token="owner-token-123", email=body["email"]))
    if S["expired"]:
        return j(route, dict(error="unauthorized"), 401)
    if p == "/logout": return j(route, dict(ok=True))
    if p == "/me": return j(route, dict(email="owner@yoguruto.test"))
    if p == "/status": return j(route, STATUS)
    if p == "/settings" and m == "GET": return j(route, S["settings"])
    if p == "/settings" and m == "PUT": S["settings"].update(body); return j(route, dict(ok=True))
    if p == "/branches" and m == "GET": return j(route, S["branches"])
    if p == "/branches" and m == "POST":
        b = dict(body)
        if not b.get("id"):
            b["id"] = 3
            S["branches"].append(b)
        else:
            S["branches"] = [b if x["id"] == b["id"] else x for x in S["branches"]]
        return j(route, dict(id=b["id"]))
    if p == "/employees" and m == "GET": return j(route, S["employees"])
    if p == "/employees" and m == "POST":
        e = dict(body)
        if not e.get("id"):
            e.update(id=4, pin_pending=False, pin_issued_at=None, device=None, push=False)
            S["employees"].append(e)
        return j(route, dict(id=e["id"]))
    if re.fullmatch(r"/employees/\d+/pin", p): return j(route, dict(pin="482913"))
    if re.fullmatch(r"/employees/\d+/revoke", p): return j(route, dict(ok=True))
    if p == "/day": return j(route, DAY_ROWS)
    if p == "/shifts" and m == "GET": return j(route, S["shifts"])
    if p == "/shifts" and m in ("PUT", "DELETE"): return j(route, dict(ok=True))
    if p == "/shifts/copy-week": return j(route, dict(count=5))
    if p == "/pending": return j(route, dict(attendance=S["pend_att"], requests=S["pend_req"]))
    if re.fullmatch(r"/attendance/\d+/(approve|reject)", p) or p == "/attendance" or re.fullmatch(r"/attendance/\d+", p):
        return j(route, dict(ok=True))
    if re.fullmatch(r"/requests/\d+/decide", p): return j(route, dict(ok=True))
    if p == "/month/summary": return j(route, SUMMARY)
    if p == "/month/detail": return j(route, DETAIL)
    if p == "/password":
        if S["pw_mode"] == "wrong":
            return j(route, dict(error="รหัสผ่านปัจจุบันไม่ถูกต้อง"), 400)
        return j(route, dict(ok=True))
    route.fulfill(status=404, headers=CORS, body="{}")


def calls(S, method, path):
    return [c for c in S["calls"] if c["method"] == method and c["path"] == path]


# ---------------------------------------------------------------- helpers
def shot(page, name):
    page.wait_for_timeout(250)
    page.screenshot(path=os.path.join(SHOTS, name + ".png"), full_page=False)


def shot_full(page, name):
    page.evaluate("window.scrollTo(0,0)")
    page.wait_for_timeout(250)
    page.screenshot(path=os.path.join(SHOTS, name + ".png"), full_page=True)


def text(page):
    return page.inner_text("body")


def set_ls(page, k, v, url):
    page.goto(url)
    page.evaluate("([k,v]) => localStorage.setItem(k,v)", [k, v])
    page.goto(url)


def new_ctx(browser, S, width, height, mobile=True, geo=None, tz="America/New_York"):
    kw = dict(viewport=dict(width=width, height=height), timezone_id=tz, locale="th-TH", accept_downloads=True,
              has_touch=mobile, is_mobile=mobile, device_scale_factor=2 if mobile else 1)
    if geo:
        kw.update(geolocation=geo, permissions=["geolocation"])
    ctx = browser.new_context(**kw)
    ctx.route(re.compile(r"^http://localhost:3999/.*"), make_handler(S))
    return ctx


# ---------------------------------------------------------------- employee tests
def test_employee(browser):
    print("== employee app")
    S = new_state()
    S["token_ok"] = True
    ctx = new_ctx(browser, S, 390, 844, geo=dict(latitude=13.7456, longitude=100.5342, accuracy=15))
    page = ctx.new_page()
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(SITE + "/")
    page.wait_for_selector("#pinForm")
    check("PIN screen shown without token", "ผูกเครื่องนี้กับร้าน" in text(page))
    check("employee page does not show iOS install gate on Android/Chrome", "เพิ่มไปยังหน้าจอโฮมก่อน" not in text(page))
    shot(page, "emp_pin")
    page.fill("#pin", "12ab34")
    check("PIN input strips non-digits", page.input_value("#pin") == "1234")
    page.fill("#pin", "000000"); page.click("#pinBtn")
    page.wait_for_selector("text=PIN ไม่ถูกต้องหรือถูกใช้ไปแล้ว")
    check("wrong PIN message shown", True)
    page.fill("#pin", "123456"); page.click("#pinBtn")
    page.wait_for_selector("#punch")
    check("activation stores device token", page.evaluate("localStorage.getItem('yg_device_token')") == "a" * 64)
    act = calls(S, "POST", "/api/employee/activate")
    check("activate sends pin + user_agent", act and act[-1]["body"]["pin"] == "123456" and act[-1]["body"].get("user_agent"))
    me_calls = calls(S, "GET", "/api/employee/me")
    check("me uses Bearer token", me_calls and me_calls[-1]["auth"] == "Bearer " + "a" * 64)
    t = text(page)
    check("today shows Thai long date (Bangkok)", "จันทร์" in t and "21 ธันวาคม" in t)
    check("shift line shown", "10:00–19:00" in t and "สาขาสยาม" in t)
    check("countdown to shift start uses server now (30 min)", "อีก 30 นาที เข้างาน" in t, t[:300])
    check("service worker registered", page.evaluate("navigator.serviceWorker.getRegistrations().then(r => r.length)") >= 1)
    shot(page, "emp_today_before")

    # check in (inside radius) - and never double submit
    page.click("#punch")
    page.wait_for_selector(".stamp")
    n = len(calls(S, "POST", "/api/employee/check-in"))
    check("check-in sent exactly once", n == 1, str(n))
    body = calls(S, "POST", "/api/employee/check-in")[0]["body"]
    check("check-in body has lat/lng/accuracy", abs(body["lat"] - 13.7456) < 1e-6 and abs(body["lng"] - 100.5342) < 1e-6 and body["accuracy"] > 0, str(body))
    t = text(page)
    check("stamp shows check-in time in Bangkok (09:31) despite New York tz", "09:31" in t and "เข้างาน" in t)
    check("leave time 19:00 + remaining + on-time chip", "19:00" in t and "อีก 9 ชม." in t and "ตรงเวลา" in t, t)
    check("push row offers enabling notifications", "รับแจ้งเตือนก่อนเข้างาน" in t or "ไม่รองรับแจ้งเตือน" in t or "แจ้งเตือนถูกปิดไว้" in t)
    page.wait_for_timeout(600)
    shot(page, "emp_today_after")

    # tabs
    page.click("[role=tab]:has-text('ตารางกะ')")
    page.wait_for_selector("text=ตารางกะ 14 วัน")
    t = text(page)
    check("shifts tab lists upcoming with today badge & fallback branch", "ยังไม่ระบุสาขา" in t and "12:00–18:00" in t)
    shot(page, "emp_shifts")

    page.click("[role=tab]:has-text('สรุปเดือน')")
    page.wait_for_selector("text=ชั่วโมงทำงาน")
    t = text(page)
    check("month tab: hours/late/absent/pending shown", "112.00" in t and "47" in t and "นาที" in t and "ขาดงาน" in t and "รออนุมัติ" in t, t)
    check("month tab: NO money", not re.search(r"บาท|฿|net_pay|pay_", t) and not re.search(r"\d,\d{3}\.\d{2}", t), t)
    check("month tab: absent day row", "ขาด" in t and "สาย 12 นาที" in t)
    api_month = calls(S, "GET", "/api/employee/month")
    check("month request carries month=2026-12-01", api_month and api_month[-1]["q"].get("month") == "2026-12-01")
    page.click("#mPrev")
    page.wait_for_function("() => document.querySelector('.month-nav h2')?.textContent.includes('พฤศจิกายน')")
    check("month prev navigates", True)
    check("next month button disabled at current month only", not page.is_disabled("#mNext"))
    page.click("#mNext")
    page.wait_for_function("() => document.querySelector('.month-nav h2')?.textContent.includes('ธันวาคม')")
    check("next disabled again at current month", page.is_disabled("#mNext"))
    shot(page, "emp_month")

    page.click("[role=tab]:has-text('ลืมเช็คอิน')")
    page.wait_for_selector("#forgotForm")
    page.fill("#fDate", "2026-12-20"); page.fill("#fTime", "09:50"); page.fill("#fReason", "ลืมกด")
    page.click("#fBtn")
    page.wait_for_selector("text=ส่งคำขอแล้ว")
    fc = calls(S, "POST", "/api/employee/forgot")
    check("forgot sends date/time/reason", fc and fc[-1]["body"] == dict(date="2026-12-20", time="09:50", reason="ลืมกด"), str(fc))
    page.wait_for_selector(".rows .chip.pending")
    check("forgot: request listed as pending + tab dot", page.locator(".tabs .dot").count() == 1)
    shot(page, "emp_forgot")
    check("no uncaught page errors", not errors, str(errors))

    # revoked -> PIN screen
    S["revoke_month"] = True
    page.click("[role=tab]:has-text('สรุปเดือน')")
    page.wait_for_selector("#pinForm")
    t = text(page)
    check("device_revoked -> PIN screen with message", "ถูกยกเลิกแล้ว" in t)
    check("device_revoked clears token", page.evaluate("localStorage.getItem('yg_device_token')") is None)
    check("tabs hidden on PIN screen", page.locator(".tabs").count() == 0)
    shot(page, "emp_revoked")
    ctx.close()

    # out of range
    S = new_state(); S["checkin"] = "out"
    ctx = new_ctx(browser, S, 390, 844, geo=dict(latitude=13.80, longitude=100.60, accuracy=80))
    page = ctx.new_page()
    set_ls(page, "yg_device_token", "b" * 64, SITE + "/")
    page.wait_for_selector("#punch"); page.click("#punch")
    page.wait_for_selector("text=อยู่นอกพื้นที่ร้าน")
    t = text(page)
    check("out-of-range shows branch + distance + radius", "สาขาสยาม" in t and "1,234" in t and "150" in t, t)
    check("out-of-range shows GPS accuracy hint + forgot hint", "คลาดเคลื่อนประมาณ 80" in t and "ลืมเช็คอิน" in t)
    check("punch button still available after rejection", page.locator("#punch").count() == 1 and not page.is_disabled("#punch"))
    shot(page, "emp_out_of_range")
    ctx.close()

    # pending (no shift)
    S = new_state(); S["has_shift"] = False; S["checkin"] = "pending"
    ctx = new_ctx(browser, S, 390, 844, geo=dict(latitude=13.7456, longitude=100.5342, accuracy=15))
    page = ctx.new_page()
    set_ls(page, "yg_device_token", "b" * 64, SITE + "/")
    page.wait_for_selector("#punch")
    check("no-shift day message", "วันนี้ไม่มีกะ" in text(page))
    page.click("#punch"); page.wait_for_selector(".stamp.pending")
    t = text(page)
    check("pending stamp + waiting chip + approx leave", "รออนุมัติ" in t and "รอเจ้าของอนุมัติ" in t and "เลิกงานโดยประมาณ" in t, t)
    shot(page, "emp_pending")
    ctx.close()

    # geolocation denied
    S = new_state()
    ctx = new_ctx(browser, S, 390, 844)  # no permission
    page = ctx.new_page()
    set_ls(page, "yg_device_token", "b" * 64, SITE + "/")
    page.wait_for_selector("#punch"); page.click("#punch")
    page.wait_for_selector("text=หาตำแหน่งไม่ได้")
    check("geolocation denied -> help text, no API call", len(calls(S, "POST", "/api/employee/check-in")) == 0)
    ctx.close()

    # cold start
    S = new_state()
    ctx = new_ctx(browser, S, 390, 844)
    page = ctx.new_page()
    set_ls(page, "yg_device_token", "b" * 64, SITE + "/")
    page.wait_for_selector("#punch")
    S["hold_paths"] = ["/api/employee/me"]
    page.reload()
    page.wait_for_timeout(1200)
    check("no cold-start message before 3 s", "กำลังเชื่อมต่อเซิร์ฟเวอร์" not in text(page))
    page.wait_for_selector("text=กำลังเชื่อมต่อเซิร์ฟเวอร์ อาจใช้เวลาสักครู่", timeout=5000)
    check("cold-start message appears after 3 s", True)
    shot(page, "emp_coldstart")
    S["hold_paths"] = []
    for rt, _ in S["held"]:
        me_payload_ = me_payload(S)
        j(rt, me_payload_)
    S["held"] = []
    page.wait_for_selector("#punch")
    page.wait_for_function("() => !document.body.innerText.includes('กำลังเชื่อมต่อเซิร์ฟเวอร์')")
    check("cold-start message disappears after response", True)
    ctx.unroute_all(behavior="ignoreErrors")
    ctx.close()

    # 75 s timeout -> error + retry (fake clock)
    S = new_state()
    ctx = new_ctx(browser, S, 390, 844)
    page = ctx.new_page()
    set_ls(page, "yg_device_token", "b" * 64, SITE + "/")
    page.wait_for_selector("#punch")
    S["hold_paths"] = ["/api/employee/me"]
    page.clock.install()
    page.reload()
    page.wait_for_timeout(300)
    page.clock.run_for(80000)
    page.wait_for_selector("text=เซิร์ฟเวอร์ไม่ตอบสนอง", timeout=8000)
    check("timeout after 75 s shows error", True)
    check("timeout error has retry button", page.locator("button:has-text('ลองใหม่')").count() == 1)
    S["hold_paths"] = []; S["held"] = []
    page.click("button:has-text('ลองใหม่')")
    page.wait_for_selector("#punch")
    check("retry recovers", True)
    ctx.unroute_all(behavior="ignoreErrors")
    ctx.close()

    # missing API url message is covered by a separate build in test_missing_env


# ---------------------------------------------------------------- owner tests
def test_owner(browser):
    print("== owner app")
    S = new_state()
    ctx = new_ctx(browser, S, 1280, 800, mobile=False, geo=dict(latitude=13.7456, longitude=100.5342, accuracy=10))
    page = ctx.new_page()
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(SITE + "/admin/")
    page.wait_for_selector("#loginForm")
    check("owner login shown without token", "เข้าสู่หลังร้าน" in text(page))
    shot(page, "owner_desktop_login")
    page.fill("#email", "owner@yoguruto.test"); page.fill("#pw", "wrong")
    page.click("#loginBtn")
    page.wait_for_selector("text=อีเมลหรือรหัสผ่านไม่ถูกต้อง")
    check("401 login message", True)
    S["login_mode"] = "429"
    page.click("#loginBtn")
    page.wait_for_selector("text=ลองผิดหลายครั้งเกินไป กรุณารอ 15 นาที")
    check("429 rate-limit message", True)
    S["login_mode"] = "ok"
    page.fill("#pw", "secret-pass-1"); page.click("#loginBtn")
    page.wait_for_selector("#bar")
    check("login stores owner token", page.evaluate("localStorage.getItem('yg_owner_token')") == "owner-token-123")
    lc = calls(S, "POST", "/api/admin/login")
    check("login body {email,password}", lc[-1]["body"] == dict(email="owner@yoguruto.test", password="secret-pass-1"))
    check("login request had no Authorization header", lc[-1]["auth"] is None)

    # today
    page.wait_for_selector("table.t")
    t = text(page)
    check("today: counts + rows + statuses", "สมหญิง" in t and "ยังไม่มา" in t and "สาย 12 นาที" in t and "รออนุมัติ" in t and "ไม่มีกะ" in t, t)
    check("today: nav badge shows 3 pending", page.inner_text("#badge") == "3")
    check("today: cron banner absent (cron fresh)", "ระบบแจ้งเตือนอัตโนมัติยังไม่ทำงาน" not in t)
    check("owner calls carry Bearer token", calls(S, "GET", "/api/admin/day")[-1]["auth"] == "Bearer owner-token-123")
    shot(page, "owner_desktop_today")
    page.click("button[data-edit='2']")  # full-time, no attendance yet: "ใส่เวลาเข้า"
    page.wait_for_selector("#eForm")
    page.fill("#eTime", "09:20"); page.click("#eSave")
    page.wait_for_selector("text=บันทึกเวลาเข้างานแล้ว")
    pc = calls(S, "PUT", "/api/admin/attendance")
    check("set check-in PUT body", pc and pc[-1]["body"] == dict(employee_id=2, date=TODAY, time="09:20"), str(pc))
    page.click("button[data-del='101']")
    page.click("#cOk")
    page.wait_for_selector("text=ลบแล้ว")
    check("delete attendance DELETE /attendance/101", len(calls(S, "DELETE", "/api/admin/attendance/101")) == 1)
    page.click("#dPrev")
    page.wait_for_function("() => document.querySelector('h1').innerText.includes('รายวัน')")
    check("day stepper goes to previous day", calls(S, "GET", "/api/admin/day")[-1]["q"]["date"] == "2026-12-20")
    page.click("#dToday")

    # schedule
    page.click("a[href='#schedule']")
    page.wait_for_selector("table.grid")
    t = text(page)
    check("schedule grid: shifts + OT note", "10:00–19:00" in t and "OT 2 ชม." in t and "สาขาอารีย์" in t, t)
    check("schedule request range = Mon..Sun", calls(S, "GET", "/api/admin/shifts")[-1]["q"] == dict(**{"from": "2026-12-21", "to": "2026-12-27"}))
    shot(page, "owner_desktop_schedule")
    page.click("button.cell[data-e='3'][data-d='2026-12-24']")
    page.wait_for_selector("#sForm")
    page.fill("#sStart", "12:00"); page.fill("#sEnd", "23:00")
    check("shift dialog shows calc line with OT and break", "OT 2 ชม." in page.inner_text("#sCalc") and "พัก 1 ชม." in page.inner_text("#sCalc"), page.inner_text("#sCalc"))
    shot(page, "owner_desktop_shift_dialog")
    page.select_option("#sBranch", "2")
    page.click("#sSave")
    page.wait_for_selector("text=บันทึกกะแล้ว")
    sc = calls(S, "PUT", "/api/admin/shifts")
    check("save shift PUT body", sc and sc[-1]["body"] == dict(employee_id=3, date="2026-12-24", start="12:00", end="23:00", branch_id=2), str(sc))
    page.click("button.cell.has[data-e='1'][data-d='2026-12-22']")
    page.wait_for_selector("#sDel"); page.click("#sDel")
    page.wait_for_selector("text=ลบกะแล้ว")
    dc = calls(S, "DELETE", "/api/admin/shifts")
    check("delete shift DELETE ?employee_id&date", dc and dc[-1]["q"] == dict(employee_id="1", date="2026-12-22"), str(dc))
    page.click("#wCopy"); page.click("#cOk")
    page.wait_for_selector("text=คัดลอกแล้ว 5 กะ")
    cw = calls(S, "POST", "/api/admin/shifts/copy-week")
    check("copy week body", cw and cw[-1]["body"] == dict(src_monday="2026-12-14", dst_monday="2026-12-21"), str(cw))

    # approve
    page.click("a[href='#approve']")
    page.wait_for_selector("[data-att]")
    t = text(page)
    check("approve: both lists rendered", "พิมพ์ชนก" in t and "แบตมือถือหมด" in t and "วันนั้นไม่มีกะ" in t, t)
    check("approve: request with shift has no shift inputs", page.locator("[data-req='22'] .rStart").count() == 0 and page.locator("[data-req='21'] .rStart").count() == 1)
    shot(page, "owner_desktop_approve")
    page.fill("[data-att='11'] .aStart", "11:00"); page.fill("[data-att='11'] .aEnd", "20:00")
    page.click("[data-att='11'] .aOk")
    page.wait_for_selector("text=อนุมัติแล้ว")
    ac = calls(S, "POST", "/api/admin/attendance/11/approve")
    check("approve attendance body", ac and ac[-1]["body"] == dict(start="11:00", end="20:00", branch_id=1), str(ac))
    page.fill("[data-req='21'] .rTime", "10:00")
    page.click("[data-req='21'] .rOk")
    page.wait_for_function("() => document.querySelectorAll('.toast:not(.hidden)').length")
    rc = calls(S, "POST", "/api/admin/requests/21/decide")
    check("approve request body (no shift -> start/end/branch)", rc and rc[-1]["body"]["approve"] is True and rc[-1]["body"]["time"] == "10:00"
          and rc[-1]["body"]["start"] == "09:55" and rc[-1]["body"]["branch_id"] == 1, str(rc))
    page.click("[data-req='22'] .rOk")
    page.wait_for_timeout(300)
    rc2 = calls(S, "POST", "/api/admin/requests/22/decide")
    check("approve request with shift sends nulls", rc2 and rc2[-1]["body"]["start"] is None and rc2[-1]["body"]["end"] is None, str(rc2))
    page.click("[data-req='22'] .rNo"); page.click("#cOk")
    page.wait_for_timeout(300)
    rc3 = calls(S, "POST", "/api/admin/requests/22/decide")
    check("reject request body {approve:false}", rc3[-1]["body"] == dict(approve=False), str(rc3[-1]["body"]))
    page.click("[data-att='11'] .aNo"); page.click("#cOk")
    page.wait_for_timeout(300)
    check("reject attendance POST", len(calls(S, "POST", "/api/admin/attendance/11/reject")) == 1)

    # month
    page.click("a[href='#month']")
    page.wait_for_selector("tr[data-emp]")
    t = text(page)
    check("month table shows money and totals", "5,800.00" in t and "14,850.00" in t and "20,650.00" in t and "−150.00" in t, t)
    check("month pending banner", "มี 1 วันที่ยังรออนุมัติ" in t)
    page.click("tr[data-emp='1'] td:first-child .link-btn")
    page.wait_for_selector("text=ค่าแรง")
    check("month row expands to per-day detail", "19 ธ.ค." in text(page) or "ศ. 19" in text(page))
    page.click("tr[data-emp='2'] td:nth-child(3)")
    page.wait_for_selector("text=หักสาย >> nth=-1")
    shot(page, "owner_desktop_month")
    with page.expect_download() as d1:
        page.click("#csvSum")
    path1 = d1.value.path()
    raw = open(path1, "rb").read()
    check("summary CSV starts with UTF-8 BOM", raw[:3] == b"\xef\xbb\xbf")
    s1 = raw.decode("utf-8-sig")
    check("summary CSV Thai headers", s1.splitlines()[0].startswith("เดือน,พนักงาน,ชื่อเล่น,ประเภท") and "สุทธิ" in s1.splitlines()[0], s1.splitlines()[0])
    check("summary CSV rows", "2026-12,สมหญิง ใจดี,หญิง,Part-time,50.00" in s1 and "5800.00" in s1 and "14850.00" in s1, s1)
    check("summary CSV filename", d1.value.suggested_filename == "yoguruto-สรุป-2026-12.csv", d1.value.suggested_filename)
    with page.expect_download() as d2:
        page.click("#csvDet")
    raw2 = open(d2.value.path(), "rb").read()
    s2 = raw2.decode("utf-8-sig")
    check("detail CSV BOM + Thai headers", raw2[:3] == b"\xef\xbb\xbf" and s2.splitlines()[0].startswith("วันที่,พนักงาน,ประเภท,สาขา,กะเริ่ม,กะเลิก,เวลาเข้า,สถานะ,ที่มา"))
    check("detail CSV time is Bangkok", "2026-12-20,สมหญิง ใจดี,Part-time,สาขาสยาม,10:00,19:00,10:12,สาย,คำขอลืมเช็คอิน,12,60" in s2, s2)
    page.click("#mPrev")
    page.wait_for_function("() => document.querySelector('.stepper .label')?.textContent.includes('พฤศจิกายน')")
    check("month summary request month param", calls(S, "GET", "/api/admin/month/summary")[-1]["q"]["month"] == "2026-11-01")

    # staff
    page.click("a[href='#staff']")
    page.wait_for_selector("[data-pin]")
    t = text(page)
    check("staff list shows device/pin/push chips", "ผูกเครื่องแล้ว" in t and "รอใส่ PIN" in t and "ยังไม่ผูก" in t and "50.00 บาท/ชม." in t and "เงินเดือน 15,000.00" in t, t)
    check("employee app link = origin + /", page.input_value("#appUrl") == SITE + "/")
    shot(page, "owner_desktop_staff")
    page.click("#addEmp"); page.wait_for_selector("#empForm")
    page.fill("#fName", "วิภา แสนดี"); page.fill("#fNick", "วิ")
    page.click("label:has(input[value=full_time])")
    check("full-time shows salary + late rate, hides hourly", page.locator("#fSalary").count() == 1 and page.locator("#fHourly").count() == 0)
    page.fill("#fSalary", "12000"); page.fill("#fLate", "3")
    shot(page, "owner_desktop_emp_dialog")
    page.click("#empSave")
    page.wait_for_selector("#pinShow")
    ec = calls(S, "POST", "/api/admin/employees")
    check("add employee body", ec and ec[-1]["body"]["name"] == "วิภา แสนดี" and ec[-1]["body"]["emp_type"] == "full_time"
          and ec[-1]["body"]["monthly_salary"] == 12000 and ec[-1]["body"]["late_rate_per_min"] == 3 and ec[-1]["body"]["id"] is None, str(ec))
    check("PIN dialog shows PIN + app URL", page.inner_text("#pinShow") == "482913" and SITE + "/" in text(page))
    shot(page, "owner_desktop_pin_dialog")
    page.click("button:has-text('เสร็จแล้ว')")
    page.click("button[data-pin='2']")  # has pin_pending -> confirm
    page.wait_for_selector("text=ออก PIN ใหม่ให้"); page.click("#cOk")
    page.wait_for_selector("#pinShow")
    check("re-issue PIN POST", len(calls(S, "POST", "/api/admin/employees/2/pin")) == 1)
    page.keyboard.press("Escape")

    # settings
    page.click("a[href='#settings']")
    page.wait_for_selector("#setForm")
    check("settings: status lists api_url", "yoguruto-api.onrender.com" in text(page) and "ทำงานปกติ" in text(page))
    page.fill("#sGrace", "5"); page.fill("#sStd", "9"); page.fill("#sOt", "2")
    page.click("#setSave")
    page.wait_for_selector("text=บันทึกกติกาแล้ว")
    sc = calls(S, "PUT", "/api/admin/settings")
    check("settings PUT body (minutes conversion)", sc and sc[-1]["body"]["grace_minutes"] == 5 and sc[-1]["body"]["standard_minutes"] == 540
          and sc[-1]["body"]["break_min_shift_minutes"] == 360 and sc[-1]["body"]["ot_multiplier"] == 2, str(sc))
    page.locator("[data-branch='1'] .bRad").fill("200")
    page.locator("[data-branch='1'] .bSave").click()
    page.wait_for_selector("text=บันทึกสาขาแล้ว")
    bc = calls(S, "POST", "/api/admin/branches")
    check("branch save body", bc and bc[-1]["body"]["id"] == 1 and bc[-1]["body"]["radius_m"] == 200 and abs(bc[-1]["body"]["lat"] - 13.7456) < 1e-9, str(bc))
    page.click("#addBranch")
    new_b = page.locator("#branches .item").last
    new_b.locator(".bName").fill("สาขาใหม่")
    new_b.locator(".bHere").click()
    page.wait_for_function("() => [...document.querySelectorAll('#branches .bLat')].pop().value !== ''")
    check("'use my location' fills lat/lng from geolocation", abs(float(new_b.locator(".bLat").input_value()) - 13.7456) < 1e-6)
    new_b.locator(".bSave").click()
    page.wait_for_selector("text=บันทึกสาขาแล้ว")
    check("new branch POST id=null", calls(S, "POST", "/api/admin/branches")[-1]["body"]["id"] is None)
    # password
    page.fill("#pwCur", "secret-pass-1"); page.fill("#pwNew", "short"); page.fill("#pwCf", "short")
    page.evaluate("document.getElementById('pwForm').noValidate = true")
    page.click("#pwSave")
    page.wait_for_selector("text=อย่างน้อย 8 ตัวอักษร >> nth=-1")
    check("password min-8 validation (no API call)", len(calls(S, "POST", "/api/admin/password")) == 0)
    page.fill("#pwNew", "new-secret-99"); page.fill("#pwCf", "other-secret-99")
    page.click("#pwSave")
    page.wait_for_selector("text=ไม่ตรงกัน")
    check("password mismatch message", len(calls(S, "POST", "/api/admin/password")) == 0)
    page.fill("#pwCf", "new-secret-99")
    S["pw_mode"] = "wrong"
    page.click("#pwSave")
    page.wait_for_selector("text=รหัสผ่านปัจจุบันไม่ถูกต้อง")
    check("wrong current password -> server Thai error toasted", True)
    S["pw_mode"] = "ok"
    page.click("#pwSave")
    page.wait_for_selector("text=เปลี่ยนรหัสผ่านแล้ว")
    pw = calls(S, "POST", "/api/admin/password")
    check("password POST body {current,new}", pw and pw[-1]["body"] == dict(current="secret-pass-1", new="new-secret-99"), str(pw))
    shot_full(page, "owner_desktop_settings")

    # session expiry -> login
    S["expired"] = True
    page.click("a[href='#today']")
    page.wait_for_selector("#loginForm")
    check("401 on a call -> login screen with message", "กรุณาเข้าสู่ระบบอีกครั้ง" in text(page))
    check("401 clears owner token", page.evaluate("localStorage.getItem('yg_owner_token')") is None)
    check("no uncaught page errors (owner)", not errors, str(errors))
    ctx.close()

    # logout
    S = new_state()
    ctx = new_ctx(browser, S, 1280, 800, mobile=False)
    page = ctx.new_page()
    set_ls(page, "yg_owner_token", "owner-token-123", SITE + "/admin/")
    page.wait_for_selector("#bar")
    page.click("#logout")
    page.wait_for_selector("#loginForm")
    check("logout calls API and clears token", len(calls(S, "POST", "/api/admin/logout")) == 1 and page.evaluate("localStorage.getItem('yg_owner_token')") is None)
    ctx.close()

    # mobile screenshots + overflow checks
    S = new_state()
    ctx = new_ctx(browser, S, 390, 844, mobile=True)
    page = ctx.new_page()
    page.goto(SITE + "/admin/")
    page.wait_for_selector("#loginForm")
    shot(page, "owner_mobile_login")
    page.evaluate("localStorage.setItem('yg_owner_token','owner-token-123')")
    page.goto(SITE + "/admin/")
    page.wait_for_selector("table.t")

    def no_hscroll(name):
        w = page.evaluate("() => [document.documentElement.scrollWidth, window.innerWidth]")
        check(f"mobile {name}: no horizontal page overflow", w[0] <= w[1] + 1, str(w))
    no_hscroll("today"); shot(page, "owner_mobile_today")
    for key, sel, nm in [("schedule", "table.grid", "schedule"), ("approve", "[data-att]", "approve"), ("month", "tr[data-emp]", "month"),
                         ("staff", "[data-pin]", "staff"), ("settings", "#setForm", "settings")]:
        page.click(f"a[href='#{key}']")
        page.wait_for_selector(sel)
        page.wait_for_timeout(200)
        no_hscroll(nm)
        shot(page, f"owner_mobile_{nm}")
    # tap target sizes on the staff page
    page.click("a[href='#staff']"); page.wait_for_selector("[data-pin]")
    small = page.evaluate("""() => [...document.querySelectorAll('button, a.btn, .nav a, select, input:not([type=radio]):not([type=checkbox])')]
        .filter(e => e.offsetParent !== null).map(e => [e.textContent.trim().slice(0,20) || e.id, e.getBoundingClientRect().height]).filter(x => x[1] < 43.5)""")
    check("tap targets >= 44px on mobile owner staff page", not small, str(small))
    ctx.close()


def test_a11y_employee(browser):
    print("== accessibility / reduced motion")
    S = new_state()
    ctx = browser.new_context(viewport=dict(width=390, height=844), reduced_motion="reduce", locale="th-TH", has_touch=True, is_mobile=True)
    ctx.route(re.compile(r"^http://localhost:3999/.*"), make_handler(S))
    page = ctx.new_page()
    set_ls(page, "yg_device_token", "b" * 64, SITE + "/")
    page.wait_for_selector("#punch")
    box = page.locator("#punch").bounding_box()
    check("punch button is large", box["width"] >= 200)
    page.keyboard.press("Tab")
    outline = page.evaluate("() => getComputedStyle(document.activeElement).outlineStyle")
    check("keyboard focus is visible (outline)", outline != "none", outline)
    tabs = page.evaluate("() => [...document.querySelectorAll('.tabs button')].map(b => b.getBoundingClientRect().height)")
    check("bottom tabs >= 44px", all(h >= 44 for h in tabs), str(tabs))
    w = page.evaluate("() => [document.documentElement.scrollWidth, innerWidth]")
    check("employee today: no horizontal overflow", w[0] <= w[1])
    ctx.close()


def test_missing_env(browser):
    print("== missing NEXT_PUBLIC_API_URL")
    page = browser.new_page()
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    for path in ["/", "/admin/"]:
        page.goto(SITE + path)
        page.wait_for_selector("text=ยังไม่ได้ตั้งค่าเซิร์ฟเวอร์")
        check(f"{path} shows Thai setup message without API url", "NEXT_PUBLIC_API_URL" in text(page))
    page.screenshot(path=os.path.join(SHOTS, "missing_env.png"))
    check("missing env: no crash", not errors, str(errors))
    page.close()


def build(api):
    env = dict(os.environ)
    env.pop("NEXT_PUBLIC_API_URL", None)
    if api:
        env["NEXT_PUBLIC_API_URL"] = api
    r = subprocess.run(["npm", "run", "build"], cwd=FE, env=env, capture_output=True, text=True)
    if r.returncode != 0:
        print(r.stdout[-1500:], r.stderr[-1500:])
        sys.exit("build failed")


def serve():
    srv = subprocess.Popen([sys.executable, "-m", "http.server", "3000", "--directory", os.path.join(FE, "out")],
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(1)
    return srv


# ---------------------------------------------------------------- main
def main():
    srv = None
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch()
            if not os.environ.get("SKIP_BUILD"):
                build(None)
                srv = serve(); test_missing_env(browser); srv.terminate(); srv.wait(timeout=5)
                build(API)
            srv = serve()
            test_employee(browser)
            test_owner(browser)
            test_a11y_employee(browser)
            browser.close()
    finally:
        if srv and srv.poll() is None:
            srv.terminate(); srv.wait(timeout=5)
    print(f"\n{passed} passed, {len(failed)} failed")
    for f in failed:
        print("  FAILED:", f)
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
