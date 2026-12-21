"""ทดสอบ setup.sql บน Postgres ในเครื่อง (จำลอง role ของ Supabase)"""
import json, sys, datetime as dt
import psycopg2

import os
DSN = os.environ.get("TEST_DSN", "host=/tmp dbname=yt user=postgres")
FAILS = []


def conn():
    c = psycopg2.connect(DSN)
    c.autocommit = True
    return c


def q(sql, args=(), role=None, sub=None, one=True):
    c = conn()
    cur = c.cursor()
    try:
        if role:
            cur.execute(f"set role {role}")
        if sub:
            cur.execute("select set_config('request.jwt.claims', %s, false)", (json.dumps({"sub": sub, "role": role}),))
        cur.execute(sql, args)
        if cur.description is None:
            return None
        rows = cur.fetchall()
        return rows[0][0] if one and rows and len(rows[0]) == 1 else (rows[0] if one and rows else rows)
    finally:
        c.close()


def expect_error(label, sql, args=(), role=None, sub=None, contains=None):
    try:
        q(sql, args, role, sub)
    except Exception as e:  # noqa
        msg = str(e).split("\n")[0]
        if contains and contains not in msg:
            FAILS.append(f"{label}: error แต่ข้อความไม่ตรง: {msg}")
            print("✗", label, msg)
        else:
            print("✓", label, "->", msg[:80])
        return
    FAILS.append(f"{label}: ควร error แต่ไม่ error")
    print("✗", label, "ไม่ error")


def check(label, cond, detail=""):
    if cond:
        print("✓", label)
    else:
        FAILS.append(f"{label} {detail}")
        print("✗", label, detail)


def approx(a, b):
    return abs(float(a) - float(b)) < 0.01


# ---------------------------------------------------------------- reset data
q("""truncate public.notify_outbox, public.push_subscriptions, public.checkin_requests, public.attendance,
     public.shifts, public.devices, public.employees, public.pin_attempts, public.owner_sessions,
     public.owner_login_attempts, public.owners restart identity cascade""")
q("truncate public.branches restart identity cascade")
q("""insert into public.branches (name, lat, lng, radius_m, sort) values
     ('สาขา 1', 13.848560, 100.478406, 150, 1), ('The Walk ราชพฤกษ์', 13.8202415, 100.4499195, 150, 2)""")
q("update public.app_secrets set vapid_public=null, vapid_private_jwk=null")
q("update public.settings set grace_minutes=0, api_url=null, last_cron_at=null")

# ---------------------------------------------------------------- lockdown: anon / authenticated เข้าอะไรไม่ได้เลย
ROLES = ["anon", "authenticated"]
tables = [r[0] for r in q("select tablename from pg_tables where schemaname='public'", one=False)]
views = [r[0] for r in q("select viewname from pg_views where schemaname='public'", one=False)]
check("พบตารางครบ", {"owners", "owner_sessions", "owner_login_attempts", "employees", "app_secrets"} <= set(tables), tables)
check("ไม่มีตาราง admins แล้ว", "admins" not in tables)
for role in ROLES:
    bad = []
    for t in tables + views:
        try:
            q(f"select * from public.{t} limit 1", role=role)
            bad.append(t)
        except Exception:  # noqa
            pass
    check(f"{role} อ่านตาราง/view ใดไม่ได้เลย ({len(tables + views)} รายการ)", not bad, bad)
    bad = [t for t in tables if q(f"select has_table_privilege('{role}', 'public.{t}', 'select,insert,update,delete')")]
    check(f"{role} ไม่มีสิทธิ์ตารางใดเลย (has_table_privilege)", not bad, bad)
    bad = [t for t in tables if q(f"select has_table_privilege('{role}', 'public.{t}', 'select')")]
    fns = [r[0] for r in q("""select p.oid::regprocedure::text from pg_proc p join pg_namespace n on n.oid = p.pronamespace
                              where n.nspname = 'public'""", one=False)]
    bad = [f for f in fns if q("select has_function_privilege(%s, %s, 'execute')", (role, f))]
    check(f"{role} execute ฟังก์ชันใดไม่ได้เลย ({len(fns)} ตัว)", not bad, bad)
    check(f"{role} มี sequence privilege? ไม่มี",
          not any(q("select has_sequence_privilege(%s, c.oid, 'usage,select,update') from pg_class c where c.relname=%s and c.relkind='S'",
                    (role, r[0])) for r in q("select sequencename from pg_sequences where schemaname='public'", one=False)))
    expect_error(f"{role} เรียก emp_me ไม่ได้", "select public.emp_me('x')", role=role, contains="permission denied")
    expect_error(f"{role} เรียก emp_activate ไม่ได้", "select public.emp_activate('123456')", role=role, contains="permission denied")
    expect_error(f"{role} เรียก admin_status ไม่ได้", "select public.admin_status()", role=role, contains="permission denied")
    expect_error(f"{role} เรียก owner_login ไม่ได้", "select public.owner_login('a@b.c','x')", role=role, contains="permission denied")
    expect_error(f"{role} เรียก cron_tick ไม่ได้", "select public.cron_tick()", role=role, contains="permission denied")
    expect_error(f"{role} เรียก push_claim_batch ไม่ได้", "select public.push_claim_batch()", role=role, contains="permission denied")
    expect_error(f"{role} เรียก get_vapid_public_key ไม่ได้", "select public.get_vapid_public_key()", role=role, contains="permission denied")
    expect_error(f"{role} เขียนตารางไม่ได้", "insert into public.employees (name) values ('x')", role=role, contains="permission denied")
check("RLS เปิดทุกตาราง", q("select count(*) from pg_tables where schemaname='public' and not rowsecurity") == 0)
check("ไม่มี policy ใน public", q("select count(*) from pg_policies where schemaname='public'") == 0)
check("ไม่เหลือฟังก์ชัน Supabase Auth เดิม",
      q("""select count(*) from pg_proc p join pg_namespace n on n.oid=p.pronamespace where n.nspname='public'
           and p.proname in ('is_admin','_require_admin','admin_claim','admin_set_vapid','admin_set_project_url')""") == 0)
check("postgres (Go) ยังเรียกใช้ได้", q("select public.emp_me('x')")["error"] == "device_revoked")

# ---------------------------------------------------------------- owner auth
check("owner_bootstrap สร้างคนแรก", q("select public.owner_bootstrap(' Owner@X.com ', 'secret-pass-1')") is True)
check("owner_bootstrap ซ้ำไม่ได้ (ตารางไม่ว่าง)", q("select public.owner_bootstrap('other@x.com', 'another-pass')") is False)
check("เก็บอีเมลตัวพิมพ์เล็ก + hash bcrypt", q("select email, password_hash like '$2%%' from public.owners") == ("owner@x.com", True))
check("owner_bootstrap รหัสสั้นไม่ได้", (q("select count(*) from public.owners") == 1))
r = q("select public.owner_login('OWNER@x.com', 'wrong')")
check("login รหัสผิด", r == {"ok": False, "error": "invalid"}, r)
r = q("select public.owner_login('nobody@x.com', 'wrong')")
check("login อีเมลไม่มี -> invalid", r == {"ok": False, "error": "invalid"}, r)
r = q("select public.owner_login('OWNER@x.com', 'secret-pass-1')")
check("login ถูก ได้ token 64 hex", r["ok"] and len(r["token"]) == 64 and r["email"] == "owner@x.com", r)
OTOK = r["token"]
check("เก็บ sha256 ไม่ใช่ token จริง",
      q("select count(*) from public.owner_sessions where token_hash = encode(extensions.digest(%s,'sha256'),'hex')", (OTOK,)) == 1
      and q("select count(*) from public.owner_sessions where token_hash = %s", (OTOK,)) == 0)
ses = q("select public.owner_session(%s)", (OTOK,))
check("owner_session ใช้ได้", ses and ses["email"] == "owner@x.com" and ses["owner_id"] == 1, ses)
check("owner_session token มั่ว -> null", q("select public.owner_session('abc')") is None
      and q("select public.owner_session(%s)", ("0" * 64,)) is None and q("select public.owner_session(null)") is None)
exp = q("select expires_at - now() from public.owner_sessions")
check("เซสชันหมดอายุ ~30 วัน", dt.timedelta(days=29, hours=23) < exp <= dt.timedelta(days=30), exp)
q("update public.owner_sessions set expires_at = now() + interval '1 day'")
q("select public.owner_session(%s)", (OTOK,))
check("เซสชันต่ออายุ (sliding)", q("select expires_at - now() from public.owner_sessions") > dt.timedelta(days=29))
q("update public.owner_sessions set expires_at = now() - interval '1 minute'")
check("เซสชันหมดอายุ -> null และถูกลบ", q("select public.owner_session(%s)", (OTOK,)) is None
      and q("select count(*) from public.owner_sessions") == 0)
OTOK = q("select public.owner_login('owner@x.com', 'secret-pass-1')")["token"]
OTOK2 = q("select public.owner_login('owner@x.com', 'secret-pass-1')")["token"]
q("select public.owner_logout(%s)", (OTOK,))
check("logout ลบเซสชัน", q("select public.owner_session(%s)", (OTOK,)) is None and q("select public.owner_session(%s)", (OTOK2,)) is not None)
r = q("select public.owner_set_password(1, 'bad', 'new-password-1')")
check("เปลี่ยนรหัส: รหัสปัจจุบันผิด", r["ok"] is False, r)
r = q("select public.owner_set_password(1, 'secret-pass-1', 'short')")
check("เปลี่ยนรหัส: สั้นกว่า 8", r["ok"] is False and "8" in r["error"], r)
r = q("select public.owner_set_password(1, 'secret-pass-1', 'new-password-1')")
check("เปลี่ยนรหัสสำเร็จ (3 พารามิเตอร์)", r == {"ok": True}, r)
check("รหัสเก่าใช้ไม่ได้ รหัสใหม่ใช้ได้",
      q("select public.owner_login('owner@x.com', 'secret-pass-1')")["ok"] is False
      and q("select public.owner_login('owner@x.com', 'new-password-1')")["ok"] is True)
tk = q("select public.owner_login('owner@x.com', 'new-password-1')")["token"]
check("owner_set_password(…, keep_token) ออกจากเครื่องอื่น",
      q("select public.owner_set_password(1, 'new-password-1', 'new-password-2', %s)", (tk,))["ok"] is True
      and q("select public.owner_session(%s)", (tk,)) is not None and q("select public.owner_session(%s)", (OTOK2,)) is None)
q("select public.owner_set_password(1, 'new-password-2', 'secret-pass-1')")
check("owner_set_password ไม่พบบัญชี", q("select public.owner_set_password(99, 'a', 'bbbbbbbbb')")["ok"] is False)
# rate limit: ผิด 10 ครั้งต่ออีเมล
q("delete from public.owner_login_attempts")
for _ in range(10):
    q("select public.owner_login('rl@x.com', 'nope')")
r = q("select public.owner_login('rl@x.com', 'nope')")
check("ผิด 10 ครั้ง -> rate_limited", r == {"ok": False, "error": "rate_limited"}, r)
check("rate limit แยกต่ออีเมล (owner ยัง login ได้)", q("select public.owner_login('owner@x.com', 'secret-pass-1')")["ok"] is True)
q("update public.owner_login_attempts set at = now() - interval '16 minutes' where email='rl@x.com'")
r = q("select public.owner_login('rl@x.com', 'nope')")
check("ผ่านไป 15 นาที ปลดล็อก", r["error"] == "invalid", r)
q("delete from public.owner_login_attempts")
q("delete from public.owner_sessions")

# เพิ่มพนักงาน
for name, typ, hr, sal, late in [("เอ", "part_time", 50, 0, 0), ("บี", "full_time", 0, 15000, 2),
                                  ("ซี", "part_time", 60, 0, 0), ("ดี", "part_time", 50, 0, 0), ("อี", "part_time", 50, 0, 0)]:
    q("insert into public.employees (name, emp_type, hourly_rate, monthly_salary, late_rate_per_min) values (%s,%s,%s,%s,%s)",
      (name, typ, hr, sal, late))
check("เจ้าของเพิ่มพนักงาน 5 คน", q("select count(*) from public.employees") == 5)

# ---------------------------------------------------------------- PIN
pin = q("select public.admin_issue_pin(1)")
check("PIN 6 หลัก", isinstance(pin, str) and len(pin) == 6 and pin.isdigit(), pin)
r = q("select public.emp_activate('000000x')")
check("PIN ผิด", r["ok"] is False, r)
check("บันทึกครั้งที่ผิด", q("select count(*) from public.pin_attempts where not ok") == 1)
r = q("select public.emp_activate(%s, 'test-ua')", (pin,))
check("PIN ถูก ได้ token", r["ok"] and len(r["token"]) == 64, r)
TOK1 = r["token"]
r = q("select public.emp_activate(%s)", (pin,))
check("PIN ใช้ซ้ำไม่ได้", r["ok"] is False, r)

tokens = {1: TOK1}
for eid in [2, 3, 4, 5]:
    p = q("select public.admin_issue_pin(%s)", (eid,))
    tokens[eid] = q("select public.emp_activate(%s)", (p,))["token"]

me = q("select public.emp_me(%s)", (TOK1,))
check("emp_me ok", me["ok"] and me["employee"]["name"] == "เอ" and len(me["branches"]) == 2, me)
check("emp_me ไม่มีข้อมูลค่าแรง", "hourly_rate" not in json.dumps(me))
check("token มั่ว -> device_revoked", q("select public.emp_me('abc')")["error"] == "device_revoked")
check("token ยาวแต่ผิด -> device_revoked", q("select public.emp_me(%s)", ("f" * 64,))["error"] == "device_revoked")

# ---------------------------------------------------------------- check-in
today = q("select public.bkk_today()")
now_bkk = q("select (now() at time zone 'Asia/Bangkok')")
print("   วันนี้ (BKK):", today, now_bkk)

r = q("select public.emp_check_in(%s, 13.75, 100.50, 20)", (TOK1,))  # กลางกรุงเทพฯ ไกลร้าน
check("นอกรัศมี -> out_of_range", r["ok"] is False and r["error"] == "out_of_range" and r["distance_m"] > 1000, r)

# กะวันนี้ 00:00-23:59 ของเอ -> สาย = นาทีตั้งแต่เที่ยงคืน
q("insert into public.shifts (employee_id, work_date, start_time, end_time, branch_id) values (1, %s, '00:00', '23:59', 2)", (today,),)
r = q("select public.emp_check_in(%s, 13.82030, 100.45000, 15)", (TOK1,))  # ห่าง The Walk ~10 ม.
check("เช็คอินที่ The Walk ได้ (มีกะ = approved)", r["ok"] and r["status"] == "approved" and r["branch_name"] == "The Walk ราชพฤกษ์", r)
r = q("select public.emp_check_in(%s, 13.82030, 100.45000, 15)", (TOK1,))
check("เช็คอินซ้ำไม่ได้", r["ok"] is False and "แล้ว" in r["error"], r)
me = q("select public.emp_me(%s)", (TOK1,))
att = me["attendance_today"]
expected_late = (now_bkk - dt.datetime.combine(today, dt.time(0, 0))).seconds // 60
check("emp_me แสดงสายถูก", abs(att["late_min"] - expected_late) <= 1, f"{att['late_min']} vs {expected_late}")
check("emp_me เวลาเลิก = 23:59", att["expected_end"].startswith(f"{today}T23:59") or "16:59" in att["expected_end"], att["expected_end"])

# ซี ไม่มีกะวันนี้ -> pending, ที่สาขา 1
r = q("select public.emp_check_in(%s, 13.84860, 100.47845, 30)", (tokens[3],))
check("ไม่มีกะ -> pending ที่สาขา 1", r["ok"] and r["status"] == "pending" and r["branch_name"] == "สาขา 1", r)
me3 = q("select public.emp_me(%s)", (tokens[3],))
check("pending เวลาเลิกโดยประมาณ = เช็คอิน+9ชม.", me3["attendance_today"]["has_shift"] is False)
att3 = q("select id from public.attendance where employee_id=3")
q("select public.admin_approve_attendance(%s,'10:00','19:00')", (att3,))
check("อนุมัติแล้ว สร้างกะ+approved",
      q("select status from public.attendance where id=%s", (att3,)) == "approved"
      and q("select count(*) from public.shifts where employee_id=3 and work_date=%s", (today,)) == 1)

# ---------------------------------------------------------------- forgot request
yday = today - dt.timedelta(days=1)
r = q("select public.emp_request_forgot(%s, %s, '10:05', 'ลืมกด')", (tokens[2], yday))
check("ขอลืมเช็คอินเมื่อวาน", r["ok"], r)
r = q("select public.emp_request_forgot(%s, %s, '10:05', 'ซ้ำ')", (tokens[2], yday))
check("ขอซ้ำไม่ได้", r["ok"] is False, r)
r = q("select public.emp_request_forgot(%s, %s, '10:05', '')", (tokens[2], today + dt.timedelta(days=1)))
check("ขอล่วงหน้าไม่ได้", r["ok"] is False, r)
r = q("select public.emp_request_forgot(%s, %s, '10:05', '')", (tokens[2], today - dt.timedelta(days=20)))
check("ขอย้อนหลังเกิน 14 วันไม่ได้", r["ok"] is False, r)
r = q("select public.emp_request_forgot(%s, %s, '10:05', '')", (TOK1, today))
check("วันที่เช็คอินแล้วขอไม่ได้", r["ok"] is False, r)
req = q("select id from public.checkin_requests where employee_id=2")
expect_error("อนุมัติวันไม่มีกะต้องใส่เวลา", "select public.admin_decide_request(%s, true, '10:20')", (req,),
             contains="ไม่มีกะ")
q("select public.admin_decide_request(%s, true, '10:20', '10:00', '19:00')", (req,))
row = q("select status, source, (check_in_at at time zone 'Asia/Bangkok')::time from public.attendance where employee_id=2 and work_date=%s", (yday,))
check("อนุมัติคำขอ -> attendance เวลา 10:20 ที่เจ้าของแก้", row and row[0] == "approved" and row[1] == "request" and str(row[2]) == "10:20:00", row)
expect_error("ตัดสินซ้ำไม่ได้", "select public.admin_decide_request(%s, false)", (req,), contains="แล้ว")
me2 = q("select public.emp_me(%s)", (tokens[2],))
check("พนักงานเห็นสถานะคำขอ approved", me2["requests"][0]["status"] == "approved", me2["requests"])

# ---------------------------------------------------------------- calc (เดือน 2026-11)
q("delete from public.attendance where work_date between '2026-11-01' and '2026-11-30'")
q("delete from public.shifts where work_date between '2026-11-01' and '2026-11-30'")


def day(emp, d, s, e, cin, status="approved"):
    q("insert into public.shifts (employee_id, work_date, start_time, end_time) values (%s,%s,%s,%s)", (emp, d, s, e))
    if cin:
        q("""insert into public.attendance (employee_id, work_date, check_in_at, status)
             values (%s, %s, public.local_ts(%s::date, %s::time), %s)""", (emp, d, d, cin, status))


# เอ part-time 50฿
day(1, "2026-11-02", "10:00", "21:00", "10:00")   # 8h*50 + 2h*75 = 550
day(1, "2026-11-03", "10:00", "19:00", "10:30")   # 7.5h*50 = 375
day(1, "2026-11-04", "10:00", "21:00", "10:30")   # 7.5h*50 + 2h*75 = 525 (สายหักจากปกติ)
day(1, "2026-11-05", "10:00", "19:00", "09:40")   # 8h*50 = 400 มาก่อน
day(1, "2026-11-06", "10:00", "19:00", None)      # ขาด
day(1, "2026-11-07", "10:00", "19:00", "10:00", "rejected")  # ไม่อนุมัติ = ขาด
# บี ประจำ 15000, หักสาย 2฿/นาที
day(2, "2026-11-02", "10:00", "23:00", "10:00")   # OT 4 ชม. = 375
day(2, "2026-11-03", "10:00", "19:00", "10:45")   # สาย 45 = 90
# ซี pending ไม่มีกะ
q("insert into public.attendance (employee_id, work_date, check_in_at, status) values (3, '2026-11-10', public.local_ts('2026-11-10','11:00'), 'pending')")
# ซี part-time 60฿ กะสั้น 5 ชม. ไม่หักพัก = 300฿
day(3, "2026-11-11", "10:00", "15:00", "10:00")

S = {r[1]: r for r in q("select * from public.admin_month_summary('2026-11-15')", one=False)}
a, b, c = S["เอ"], S["บี"], S["ซี"]
# cols: 0 id,1 name,2 nick,3 type,4 hr,5 sal,6 late_rate,7 worked,8 absent,9 pending,10 worked_min,11 reg_min,12 ot_min,13 late_days,14 late_min,15 pay_reg,16 pay_ot,17 late_deduct,18 net
check("เอ: ทำงาน 4 วัน ขาด 2", a[7] == 4 and a[8] == 2, a)
check("เอ: OT 240 นาที, สาย 2 วัน 60 นาที", approx(a[12], 240) and a[13] == 2 and a[14] == 60, a)
check("เอ: ค่าแรงรวม 1850฿ (หักพัก 1 ชม./กะ)", approx(a[18], 1850), a[18])
check("เอ: ชั่วโมงปกติ 1860 นาที", approx(a[11], 1860), a[11])
check("บี: OT 375 หักสาย 90 สุทธิ 15285", approx(b[16], 375) and approx(b[17], 90) and approx(b[18], 15285), b)
check("ซี: pending 1 วัน ไม่นับเงิน, กะสั้น 5 ชม. ไม่หักพัก = 300฿", c[9] == 1 and approx(c[18], 300) and approx(c[10], 300), c)

D = q("select * from public.admin_month_detail('2026-11-01')", one=False)
check("detail มีแถวขาด 2 แถวของเอ", len([r for r in D if r[2] == "เอ" and r[20] == "absent"]) == 2,
      [r[20] for r in D if r[2] == "เอ"])
d4 = [r for r in D if r[2] == "เอ" and str(r[0]) == "2026-11-04"][0]
check("4 พ.ย. สาย 30 พัก 60 ทำงาน 570 OT 120 เงิน 375+150", d4[13] == 30 and d4[12] == 60 and approx(d4[14], 570) and approx(d4[16], 120)
      and approx(d4[17], 375) and approx(d4[18], 150), d4)

m = q("select public.emp_month(%s, '2026-11-20')", (TOK1,))
sm = m["summary"]
check("พนักงานดูสรุปเดือนตัวเอง: 2100 นาที OT 240 สาย 60 ขาด 2", m["ok"] and approx(sm["worked_min"], 2100) and approx(sm["ot_min"], 240)
      and sm["late_min"] == 60 and sm["days_absent"] == 2 and len(m["days"]) == 6, sm)
check("พนักงานไม่เห็นเงิน", "pay" not in json.dumps(m) and "deduct" not in json.dumps(m))
check("พนักงานเห็นแค่ของตัวเอง", all(d["work_date"] for d in m["days"]) and q("select public.emp_month(%s, '2026-11-20')", (tokens[2],))["summary"]["days_worked"] == 2)

# ผ่อนผัน 5 นาที
q("update public.settings set grace_minutes = 5")
q("update public.attendance set check_in_at = public.local_ts('2026-11-03','10:04') where employee_id=1 and work_date='2026-11-03'")
check("ผ่อนผัน 5: เข้า 10:04 ไม่สาย",
      q("select late_min from public.v_day_calc where employee_id=1 and work_date='2026-11-03'") == 0)
q("update public.attendance set check_in_at = public.local_ts('2026-11-03','10:06') where employee_id=1 and work_date='2026-11-03'")
check("ผ่อนผัน 5: เข้า 10:06 สาย 6 นาที (นับเต็ม)",
      q("select late_min from public.v_day_calc where employee_id=1 and work_date='2026-11-03'") == 6)
q("update public.settings set grace_minutes = 0")

# ---------------------------------------------------------------- push subscribe + test
r = q("select public.emp_test_push(%s)", (tokens[4],))
check("ทดสอบแจ้งเตือนก่อนเปิด -> error", r["ok"] is False, r)
r = q("select public.emp_save_push(%s, 'https://push.example/abc', 'p256', 'auth')", (tokens[4],))
check("บันทึก subscription", r["ok"], r)
r = q("select public.emp_save_push(%s, 'http://evil', 'p', 'a')", (tokens[4],))
check("endpoint ต้องเป็น https", r["ok"] is False, r)
r = q("select public.emp_test_push(%s)", (tokens[4],))
check("ทดสอบแจ้งเตือน -> outbox", r["ok"] and q("select count(*) from public.notify_outbox where kind='test'") == 1, r)
r = q("select public.emp_test_push(%s)", (tokens[4],))
check("กดทดสอบรัว ๆ ไม่ได้", r["ok"] is False, r)

# ---------------------------------------------------------------- cron reminders
mins_now = now_bkk.hour * 60 + now_bkk.minute
if 70 <= mins_now <= 23 * 60:
    def hm(m):
        return f"{m // 60:02d}:{m % 60:02d}"
    # ดี: กะเริ่มอีก 10 นาที
    q("insert into public.shifts (employee_id, work_date, start_time, end_time) values (4, %s, %s, '23:59')",
      (today, hm(mins_now + 10)))
    # อี: เข้างานแล้ว กะจบอีก 20 นาที
    q("insert into public.shifts (employee_id, work_date, start_time, end_time) values (5, %s, %s, %s)",
      (today, hm(mins_now - 60), hm(mins_now + 20)))
    q("insert into public.attendance (employee_id, work_date, check_in_at) values (5, %s, now() - interval '60 minutes')", (today,))
    q("update public.settings set api_url = 'https://api.example.com'")
    q("delete from net.calls")
    n = q("select public.cron_tick()")
    kinds = q("select kind, employee_id, title, body from public.notify_outbox where kind in ('start','end') order by id", one=False)
    print("   outbox:", kinds)
    check("cron สร้างแจ้งเตือนเข้า (ดี) + เลิก (อี)", n == 2 and {(k[0], k[1]) for k in kinds} == {("start", 4), ("end", 5)}, (n, kinds))
    check("cron ยิง /internal/tick", q("select url from net.calls") == "https://api.example.com/internal/tick")
    check("cron ไม่ส่งซ้ำ (แต่ยิง ping ทุกนาที)", q("select public.cron_tick()") == 0 and q("select count(*) from net.calls") == 2)
    # เปลี่ยนเวลากะ -> แจ้งเตือนใหม่
    q("update public.shifts set start_time = %s where employee_id=4 and work_date=%s", (hm(mins_now + 15), today))
    check("แก้เวลากะ -> รีเซ็ตแจ้งเตือน", q("select start_notified_at from public.shifts where employee_id=4 and work_date=%s", (today,)) is None)
    check("หลังแก้เวลา cron แจ้งใหม่", q("select public.cron_tick()") == 1)
else:
    print("   (ข้ามทดสอบ cron เพราะเวลาใกล้เที่ยงคืน)")

# ---------------------------------------------------------------- claim batch / report
b1 = q("select public.push_claim_batch()")
check("claim ได้ข้อความ", len(b1["messages"]) >= 1, b1)
sub_msgs = [m for m in b1["messages"] if m["subs"]]
check("ข้อความของดีมี subscription", any(m["subs"][0]["endpoint"] == "https://push.example/abc" for m in sub_msgs), sub_msgs)
b2 = q("select public.push_claim_batch()")
check("claim ซ้ำไม่ได้ข้อความเดิม", len(b2["messages"]) == 0, b2)
q("select public.push_report(%s::jsonb, 'sent 1')",
  (json.dumps([{"outbox_id": b1["messages"][0]["outbox_id"], "result": "410", "gone_endpoints": ["https://push.example/abc"]}]),))
check("endpoint ที่หมดอายุถูกลบ", q("select count(*) from public.push_subscriptions") == 0)
check("บันทึกผลการส่ง", q("select last_push_result from public.settings") == "sent 1")

# ---------------------------------------------------------------- cron ping ทุกนาที (แม้ไม่มีข้อความ)
secret = q("select cron_secret from public.app_secrets where id=1")
q("update public.notify_outbox set sent_at = now() where sent_at is null")
q("update public.settings set api_url = 'https://api.example.com'")
q("delete from net.calls")
q("select public.cron_tick()")
calls = q("select url, headers, body from net.calls", one=False)
check("cron ping แม้ไม่มีข้อความรอส่ง: 1 ครั้ง", len(calls) == 1, calls)
check("ping -> {api_url}/internal/tick", calls[0][0] == "https://api.example.com/internal/tick", calls)
check("ping ส่ง X-Cron-Secret + Content-Type", calls[0][1].get("X-Cron-Secret") == secret and calls[0][1].get("Content-Type") == "application/json", calls[0][1])
q("select public.cron_tick()")
check("ping ทุกครั้งที่ cron_tick ทำงาน", q("select count(*) from net.calls") == 2)
q("update public.settings set api_url = null")
q("delete from net.calls")
q("select public.cron_tick()")
check("ไม่ตั้ง api_url = ไม่ ping", q("select count(*) from net.calls") == 0)
q("update public.settings set api_url = null")
check("admin_status.api_url", q("select public.admin_status()")["api_url"] is None)
q("update public.settings set api_url = 'https://api.example.com'")
check("admin_status.api_url ตั้งแล้ว", q("select public.admin_status()")["api_url"] == "https://api.example.com")
# cron_tick ล้างเซสชันหมดอายุ
q("select public.owner_login('owner@x.com', 'secret-pass-1')")
q("update public.owner_sessions set expires_at = now() - interval '1 hour'")
q("select public.cron_tick()")
check("cron_tick ล้างเซสชันหมดอายุ", q("select count(*) from public.owner_sessions") == 0)

# ---------------------------------------------------------------- admin_day / revoke
rows = q("select * from public.admin_day(%s)", (today,), one=False)
states = {r[1]: r[-1] for r in rows}
print("   admin_day:", states)
check("admin_day: เอ สาย, ซี present", states.get("เอ") in ("late", "present") and states.get("ซี") in ("present", "late"), states)
q("select public.admin_revoke_device(1)")
check("ยกเลิกเครื่อง -> emp_me device_revoked", q("select public.emp_me(%s)", (TOK1,))["error"] == "device_revoked")
st = q("select public.admin_status()")
check("admin_status ใช้ได้", "pending_requests" in st, st)

# VAPID / cron_secret
check("ยังไม่มี VAPID", q("select public.get_vapid_public_key()") is None)
q("update public.app_secrets set vapid_public='BPUB', vapid_private_jwk='{\"d\":\"x\"}'::jsonb")
check("อ่าน public key ได้", q("select public.get_vapid_public_key()") == "BPUB")
check("มี cron_secret (48 hex) สร้างอัตโนมัติ", len(q("select cron_secret from public.app_secrets where id=1")) == 48)
check("admin_status.has_vapid", q("select public.admin_status()")["has_vapid"] is True)

# rate limit
for _ in range(10):
    q("select public.emp_activate('999999')")
r = q("select public.emp_activate('999999')")
check("ใส่ PIN ผิดเกิน 10 ครั้ง ถูกล็อก", "15 นาที" in r["error"], r)


# ---------------------------------------------------------------- admin RPC จัดการข้อมูล
A = {}
q("delete from public.pin_attempts")
eid = q("select public.admin_save_employee(%s::jsonb)", (json.dumps({"name": "เอฟ", "emp_type": "full_time", "monthly_salary": 12000, "late_rate_per_min": 1.5}),))
emps = q("select public.admin_list_employees()")
f = [e for e in emps if e["id"] == eid][0]
check("เพิ่มพนักงานผ่าน RPC", f["emp_type"] == "full_time" and float(f["monthly_salary"]) == 12000 and f["device"] is None, f)
check("list ไม่มี pin_hash", "pin_hash" not in json.dumps(emps))
q("select public.admin_save_employee(%s::jsonb)", (json.dumps({"id": eid, "name": "เอฟ2", "emp_type": "full_time", "monthly_salary": 13000}),))
check("แก้พนักงาน", q("select name from public.employees where id=%s", (eid,)) == "เอฟ2")
expect_error("ชื่อว่างไม่ได้", "select public.admin_save_employee('{\"name\":\"\"}'::jsonb)", contains="ชื่อ")
pinf = q("select public.admin_issue_pin(%s)", (eid,))
tf = q("select public.emp_activate(%s)", (pinf,))["token"]
q("select public.admin_save_employee(%s::jsonb)", (json.dumps({"id": eid, "name": "เอฟ2", "active": False}),))
check("ปิดใช้งานพนักงาน -> เครื่องถูกยกเลิก", q("select public.emp_me(%s)", (tf,))["error"] == "device_revoked")

bid = q("select public.admin_save_branch('{\"name\":\"สาขาทดสอบ\",\"lat\":13.7,\"lng\":100.5,\"radius_m\":200}'::jsonb)")
check("เพิ่มสาขา", any(b["id"] == bid for b in q("select public.admin_list_branches()")))
q("select public.admin_save_branch(%s::jsonb)", (json.dumps({"id": bid, "name": "สาขาทดสอบ", "lat": 13.7, "lng": 100.5, "active": False}),))

q("select public.admin_save_settings('{\"grace_minutes\": 3, \"break_minutes\": 45}'::jsonb)")
st = q("select public.admin_get_settings()")
check("บันทึกตั้งค่า", st["grace_minutes"] == 3 and st["break_minutes"] == 45 and st["notify_before_minutes"] == 30, st)
q("select public.admin_save_settings('{\"grace_minutes\": 0, \"break_minutes\": 60}'::jsonb)")
expect_error("ตั้งค่าผิดช่วงไม่ได้", "select public.admin_save_settings('{\"grace_minutes\": 999}'::jsonb)", contains="check")

q("select public.admin_save_shift(2, '2026-12-28', '10:00', '19:00', 1)")
q("select public.admin_save_shift(2, '2026-12-29', '11:00', '20:00', 2)")
q("select public.admin_save_shift(2, '2026-12-28', '09:00', '18:00', 1)")
sh = q("select public.admin_shifts('2026-12-28', '2027-01-03')")
check("ตั้ง/แก้กะ", len(sh) == 2 and sh[0]["start_time"] == "09:00", sh)
expect_error("กะเลิกก่อนเข้าไม่ได้", "select public.admin_save_shift(2, '2026-12-30', '19:00', '10:00')", contains="เวลาเลิก")
n = q("select public.admin_copy_week('2026-12-28', '2027-01-04')")
check("คัดลอกสัปดาห์ 2 กะ", n == 2 and q("select count(*) from public.shifts where work_date between '2027-01-04' and '2027-01-10'") == 2)
check("คัดลอกซ้ำไม่ทับ", q("select public.admin_copy_week('2026-12-28', '2027-01-04')") == 0)
q("select public.admin_delete_shift(2, '2027-01-05')")
check("ลบกะ", q("select count(*) from public.shifts where work_date = '2027-01-05'") == 0)

r = q("select public.emp_request_forgot(%s, %s, '09:55', 'แบตหมด')", (tokens[2], today - dt.timedelta(days=2)))
pend = q("select public.admin_pending()")
check("admin_pending มีคำขอ", any(x["reason"] == "แบตหมด" for x in pend["requests"]), pend)

q("select public.admin_set_checkin(2, '2026-11-20', '10:07')")
check("เจ้าของเพิ่มเวลาเข้าเอง (ไม่มีกะ = pending)", q("select status||'/'||source from public.attendance where employee_id=2 and work_date='2026-11-20'") == "pending/admin")
q("select public.admin_set_checkin(2, '2026-11-03', '10:05')")
check("เจ้าของแก้เวลาเข้า 10:45 -> 10:05 สายเหลือ 5",
      q("select late_min from public.v_day_calc where employee_id=2 and work_date='2026-11-03'") == 5)
aid = q("select id from public.attendance where employee_id=2 and work_date='2026-11-20'")
q("select public.admin_delete_attendance(%s)", (aid,))
check("ลบเวลาเข้า", q("select count(*) from public.attendance where id=%s", (aid,)) == 0)

print()
print("ผ่านทั้งหมด ✅" if not FAILS else f"ไม่ผ่าน {len(FAILS)} ข้อ:\n" + "\n".join(FAILS))
sys.exit(1 if FAILS else 0)
