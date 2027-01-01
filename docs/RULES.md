# Business rules (confirmed with the shop owner)

Shop: Yoguruto (yogurt shop), 2 branches, ~5 staff. UI language: **Thai**. Time zone: Asia/Bangkok.

## Staff side (PWA, "Add to Home Screen")
* Owner issues a **6-digit PIN** per employee. PIN works **once** and binds that phone (1 person = 1 device).
  Lost PIN / new phone → owner issues a new PIN (old device stops working immediately).
  On iPhone the app must be added to the Home Screen **before** entering the PIN (Safari and the home-screen
  app have separate storage; Web Push only works from the home-screen app, iOS 16.4+).
* **Check-in only** — there is no check-out. Leave time = end of the scheduled shift.
* Check-in requires GPS within the branch radius (default 150 m, editable). Either branch is accepted; the
  nearest one is recorded. Outside radius → rejected with distance shown.
* After check-in the app shows: check-in time (as a red "hanko" stamp), leave time + countdown, late minutes.
* Day without a scheduled shift → check-in allowed but **pending**; the owner approves and sets start/end.
* Forgot to check in → staff sends a request in the app (date ≤ 14 days back, time, reason). Owner checks
  CCTV, can edit the time, approves/rejects.
* Notifications (Web Push): 30 min before shift start (only if not yet checked in) and 30 min before shift end.
  Minutes configurable.
* Staff can see: today, own upcoming shifts (14 days), own monthly **hours / late minutes / OT / absences**
  — **never money**.

## Owner side
* Today view, week schedule grid (set shifts in advance, copy previous week), approvals, monthly summary with
  CSV download (summary + per-day), staff management (rates, PIN), settings (rules, branches), system status.

## Calculation (implemented in SQL `v_day_calc`; do not re-implement in Go)
* Standard shift = 9 h **including** a 1 h break. Owner may schedule longer/shorter shifts.
* Late = minutes after shift start. If late ≤ grace minutes (setting, default 0) → 0, else the **full** late minutes.
* Arriving early counts from shift start.
* OT = the part of the scheduled shift beyond 9 h (e.g. 10:00–21:00 → 2 h OT). Lateness reduces **regular** hours first, not OT.
* Break (60 min, unpaid) is deducted only when the scheduled shift length ≥ 6 h (settings).
* Part-time: pay = regular hours × hourly rate + OT hours × hourly rate × 1.5.
* Full-time: net = monthly salary + OT pay − late deduction. OT hourly base = salary ÷ 30 ÷ 8, × 1.5.
  Late deduction = late minutes × baht/minute (per employee). **Absence is not deducted**, only counted.
* Shift with no check-in after it ended = absent. Rejected check-in on a shift day = absent.
* Examples (part-time 50 ฿/h): 10:00–19:00 on time = 8 h = 400 ฿; 10:00–21:00 on time = 8 h + 2 h OT = 550 ฿;
  10:00–21:00 arrive 10:30 = 7.5 h + 2 h OT = 525 ฿; 10:00–15:00 (5 h, no break) = 250 ฿.
* Public holiday (วันหยุดนักขัตฤกษ์): the owner ticks it per shift. Every worked hour is paid × 2, OT included
  (OT × 2 instead of × 1.5).
  * Part-time: regular h × rate × 2 + OT h × rate × 2. Shown as regular pay + "holiday pay" (one extra regular-hour
    pay) + OT; e.g. 50 ฿/h, 10:00–21:00 on a holiday = 400 + 400 + 200 = 1,000 ฿.
  * Full-time: the salary already covers the holiday, so they get one extra hour's pay (salary ÷ 30 ÷ 8) per regular
    hour, and OT × 2. Late deduction still applies.
  * Copying last week's shifts never copies the holiday flag; approving a check-in keeps it.
* Days off / leave (วันหยุด / วันลา): the owner records dates per employee with a type: หยุดประจำสัปดาห์ (weekly day off), ลาป่วย (sick), ลาพักร้อน (vacation) or ลาอื่นๆ (other, reason required). They are only counted
  in the month summary (full-time usually get 4 a month; the owner judges). No pay effect, not absent. A day is either
  a shift or a leave: saving one removes the other.
