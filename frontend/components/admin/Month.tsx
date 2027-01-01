"use client";
import { useState } from "react";
import { admGet } from "@/lib/api";
import { addMonths, baht, dayShort, downloadText, hm, hours, monthName, num2, timeHM, toCSV } from "@/lib/fmt";
import type { DetailRow, Leave, SummaryRow } from "@/lib/types";
import { ErrorBox, useLoad } from "@/lib/ui";
import { LEAVE_KINDS, TYPE, empName, leaveLabel, leaveShort, useAdmin } from "./ctx";
import { SystemBanner } from "./DayViews";

const ST_LABEL: Record<string, string> = { present: "ตรงเวลา", late: "สาย", absent: "ขาด", pending: "รออนุมัติ", rejected: "ไม่อนุมัติ" };
const ST_CLS: Record<string, string> = { present: "ok", late: "late", absent: "absent", pending: "pending", rejected: "bad" };
const WD = ["อา", "จ", "อ", "พ", "พฤ", "ศ", "ส"];

/** What the shop pays for that day. Full-time: only the extras (OT + holiday − late); the salary is monthly. */
const dayPay = (x: DetailRow) => Number(x.pay_regular) + Number(x.pay_ot) + Number(x.pay_holiday) - Number(x.late_deduct);
/** 7.5 h -> "7.5", 8 h -> "8" */
const hShort = (min: number) => { const h = Math.round((Number(min) / 60) * 100) / 100; return h ? String(h) : ""; };
const money0 = (n: number) => (n ? Math.round(n).toLocaleString("th-TH") : "");

function monthDays(m: string): string[] {
  const [y, mo] = m.split("-").map(Number);
  const n = new Date(Date.UTC(y, mo, 0)).getUTCDate();
  return Array.from({ length: n }, (_, i) => `${m.slice(0, 8)}${String(i + 1).padStart(2, "0")}`);
}
const weekday = (d: string) => new Date(`${d}T00:00:00Z`).getUTCDay();

export function ViewMonth() {
  const ctx = useAdmin();
  const m = ctx.nav.month || ctx.today.slice(0, 7) + "-01";
  const q = useLoad(`month|${m}`, async () => {
    const days = monthDays(m);
    const [sum, det, leaves] = await Promise.all([admGet<SummaryRow[]>("/month/summary", { month: m }), admGet<DetailRow[]>("/month/detail", { month: m }),
      admGet<Leave[]>("/leaves", { from: days[0], to: days[days.length - 1] }).catch(() => [] as Leave[])]); // older API: no leaves
    return { sum, det, leaves };
  });
  const who = ctx.nav.openEmp; // null = everyone
  const go = (mm: string) => ctx.setNav({ month: mm });
  const pick = (id: number | null) => { ctx.setNav({ openEmp: id }); window.scrollTo(0, 0); };
  const d = q.data;
  const pend = d ? d.sum.reduce((a, r) => a + r.days_pending, 0) : 0;
  const ym = m.slice(0, 7);
  const person = d && who != null ? d.sum.find((r) => r.employee_id === who) : undefined;

  const csvSummary = () => {
    if (!d) return;
    const rows: (string | number)[][] = [["เดือน", "พนักงาน", "ชื่อเล่น", "ประเภท", "ค่าแรง/ชม.", "เงินเดือน", "หักสาย/นาที", "วันทำงาน", "ขาด", "รออนุมัติ",
      "ชม.ทำงาน(หักพัก)", "ชม.ปกติ", "ชม.OT", "สาย(ครั้ง)", "สาย(นาที)", "วันหยุดนักขัตฯ(วัน)", "วันหยุด/ลา(วัน)", ...LEAVE_KINDS.map(([, label]) => `${label}(วัน)`), "ค่าแรง/เงินเดือน", "ค่าOT", "ค่าวันหยุด", "หักสาย", "สุทธิ"]];
    d.sum.forEach((r) => rows.push([ym, r.name, r.nickname || "", TYPE[r.emp_type], num2(r.hourly_rate), num2(r.monthly_salary), num2(r.late_rate_per_min),
      r.days_worked, r.days_absent, r.days_pending, hours(r.worked_min), hours(r.reg_min), hours(r.ot_min), r.late_days, r.late_min, r.holiday_days, r.leave_days ?? 0,
      ...LEAVE_KINDS.map(([k]) => d.leaves.filter((l) => l.employee_id === r.employee_id && l.kind === k).length),
      num2(r.pay_regular), num2(r.pay_ot), num2(r.pay_holiday), num2(r.late_deduct), num2(r.net_pay)]));
    downloadText(`yoguruto-สรุป-${ym}.csv`, toCSV(rows));
  };
  const csvDetail = () => {
    if (!d) return;
    const SRC: Record<string, string> = { gps: "GPS", request: "คำขอลืมเช็คอิน", admin: "เจ้าของแก้" };
    const rows: (string | number)[][] = [["วันที่", "พนักงาน", "ประเภท", "สาขา", "วันหยุดนักขัตฯ", "กะเริ่ม", "กะเลิก", "เวลาเข้า", "สถานะ", "ที่มา", "สาย(นาที)", "พัก(นาที)",
      "ชม.ทำงาน", "ชม.OT", "ค่าแรงปกติ", "ค่าOT", "ค่าวันหยุด", "หักสาย", "รวมวันนี้"]];
    d.det.filter((x) => who == null || x.employee_id === who).forEach((x) => rows.push([x.work_date, x.name, TYPE[x.emp_type], x.branch_name || "",
      x.holiday ? "ใช่" : "", hm(x.start_time), hm(x.end_time), x.check_in_at ? timeHM(x.check_in_at) : "", ST_LABEL[x.state] || x.state,
      SRC[x.source || ""] || "", x.late_min, x.break_min, hours(x.worked_min), hours(x.ot_min),
      num2(x.pay_regular), num2(x.pay_ot), num2(x.pay_holiday), num2(x.late_deduct), num2(dayPay(x))]));
    downloadText(`yoguruto-รายวัน-${ym}${person ? `-${person.nickname || person.name}` : ""}.csv`, toCSV(rows));
  };

  return (
    <>
      <SystemBanner />
      <div className="page-head"><h1>สรุปเดือน</h1>
        <div className="tools">
          <span className="stepper">
            <button className="icon-btn" id="mPrev" aria-label="เดือนก่อน" onClick={() => go(addMonths(m, -1))}>‹</button>
            <span className="label">{monthName(m)}</span>
            <button className="icon-btn" id="mNext" aria-label="เดือนถัดไป" onClick={() => go(addMonths(m, 1))}>›</button>
          </span>
          <select id="mWho" aria-label="เลือกพนักงาน" className="who-pick" value={who ?? ""} disabled={!d}
            onChange={(e) => pick(e.target.value ? Number(e.target.value) : null)}>
            <option value="">ทุกคน</option>
            {d?.sum.map((r) => <option key={r.employee_id} value={r.employee_id}>{empName(r)}</option>)}
          </select>
          <button className="btn btn-quiet btn-sm" id="csvSum" disabled={!d} onClick={csvSummary}>ดาวน์โหลดสรุป (CSV)</button>
          <button className="btn btn-quiet btn-sm" id="csvDet" disabled={!d} onClick={csvDetail}>ดาวน์โหลดรายวัน (CSV)</button>
        </div>
      </div>
      {q.error && <ErrorBox message={q.error} onRetry={q.reload} />}
      {!d && !q.error && <p className="muted">กำลังโหลด…</p>}
      {d && pend > 0 && <div className="notice warn banner">มี {pend} วันที่ยังรออนุมัติ ยอดเงินจะเปลี่ยนหลังอนุมัติ <a href="#approve">ไปอนุมัติ</a></div>}
      {d && (person
        ? <PersonView r={person} rows={d.det.filter((x) => x.employee_id === person.employee_id)}
            leaves={d.leaves.filter((l) => l.employee_id === person.employee_id)} onBack={() => pick(null)} />
        : <EveryoneView m={m} sum={d.sum} det={d.det} leaves={d.leaves} onPick={pick} />)}
    </>
  );
}

/** "ป่วย 1 · พักร้อน 2" (kinds with at least one day) */
function leaveBreakdown(ls: Leave[]): string {
  return LEAVE_KINDS.map(([k, , short]) => [short, ls.filter((l) => l.kind === k).length] as const)
    .filter(([, n]) => n > 0).map(([s, n]) => `${s} ${n}`).join(" · ");
}

/* ---------------------------------------------------------------- everyone */
function EveryoneView({ m, sum, det, leaves, onPick }: { m: string; sum: SummaryRow[]; det: DetailRow[]; leaves: Leave[]; onPick: (id: number) => void }) {
  const tot = sum.reduce((a, r) => a + Number(r.net_pay), 0);
  return (
    <>
      <div className="scroll-x">
        <table className="t" style={{ minWidth: 1060 }}>
          <thead><tr>
            <th>พนักงาน</th><th className="num">มาทำงาน</th><th className="num">ขาด</th><th className="num">หยุด/ลา</th><th className="num">ชม.ทำงาน</th><th className="num">OT (ชม.)</th>
            <th className="num">สาย</th><th className="num">ค่าแรง/เงินเดือน</th><th className="num">ค่า OT</th><th className="num">ค่าวันหยุด</th>
            <th className="num">หักสาย</th><th className="num">สุทธิ</th></tr></thead>
          <tbody>
            {sum.map((r) => (
              <tr key={r.employee_id} className="click" data-emp={r.employee_id} onClick={() => onPick(r.employee_id)}>
                <td><button className="link-btn" style={{ textDecoration: "none", font: "inherit", fontWeight: 700, textAlign: "left", minHeight: 24 }}
                    onClick={(e) => { e.stopPropagation(); onPick(r.employee_id); }}>{empName(r)}</button>
                  <span className="sub">{TYPE[r.emp_type]} · {r.emp_type === "part_time" ? `${baht(r.hourly_rate)} บาท/ชม.` : `หักสาย ${baht(r.late_rate_per_min)} บาท/นาที`}</span></td>
                <td className="num">{r.days_worked}{r.days_pending > 0 && <span className="sub">รอ {r.days_pending}</span>}</td>
                <td className="num">{r.days_absent}</td>
                <td className="num">{r.leave_days ?? 0}{r.leave_days > 0 && <span className="sub">{leaveBreakdown(leaves.filter((l) => l.employee_id === r.employee_id))}</span>}</td>
                <td className="num">{hours(r.worked_min)}</td>
                <td className="num">{hours(r.ot_min)}</td>
                <td className="num">{r.late_min} นาที<span className="sub">{r.late_days} ครั้ง</span></td>
                <td className="num">{baht(r.pay_regular)}</td>
                <td className="num">{baht(r.pay_ot)}</td>
                <td className="num">{Number(r.pay_holiday) ? <>{baht(r.pay_holiday)}<span className="sub">{r.holiday_days} วัน</span></> : "–"}</td>
                <td className="num">{Number(r.late_deduct) ? `−${baht(r.late_deduct)}` : "–"}</td>
                <td className="num"><b>{baht(r.net_pay)}</b></td>
              </tr>
            ))}
          </tbody>
          <tfoot><tr><td colSpan={11}>รวมทั้งร้าน</td><td className="num">{baht(tot)}</td></tr></tfoot>
        </table>
      </div>
      <p className="muted" style={{ marginTop: 10, fontSize: 14 }}>กดชื่อเพื่อดูรายวันของคนนั้น · ชั่วโมงทำงานหักพักแล้ว · พนักงานประจำ สุทธิ = เงินเดือน + OT + ค่าวันหยุด − หักสาย</p>
      <MonthGrid m={m} sum={sum} det={det} leaves={leaves} onPick={onPick} />
    </>
  );
}

/** Employees x days: who came which day, with hours or pay, plus day and month totals. */
function MonthGrid({ m, sum, det, leaves, onPick }: { m: string; sum: SummaryRow[]; det: DetailRow[]; leaves: Leave[]; onPick: (id: number) => void }) {
  const [mode, setMode] = useState<"hours" | "pay">("hours");
  const days = monthDays(m);
  const by = new Map(det.map((x) => [`${x.employee_id}|${x.work_date}`, x]));
  const off = new Map(leaves.map((l) => [`${l.employee_id}|${l.work_date}`, l]));
  const dayTot = days.map((day) => det.filter((x) => x.work_date === day)
    .reduce((a, x) => a + (mode === "hours" ? Number(x.worked_min) : dayPay(x)), 0));
  const anyHoliday = new Set(det.filter((x) => x.holiday).map((x) => x.work_date));
  const rowTot = (r: SummaryRow) => (mode === "hours" ? hours(r.worked_min) : baht(r.net_pay));
  const grand = mode === "hours" ? hours(sum.reduce((a, r) => a + Number(r.worked_min), 0)) : baht(sum.reduce((a, r) => a + Number(r.net_pay), 0));
  return (
    <section style={{ marginTop: 28 }}>
      <div className="page-head" style={{ marginBottom: 10 }}>
        <h2 style={{ fontSize: 20 }}>ตารางรายวัน</h2>
        <div className="seg" role="radiogroup" aria-label="แสดง">
          <label><input type="radio" name="gmode" checked={mode === "hours"} onChange={() => setMode("hours")} />ชั่วโมง</label>
          <label><input type="radio" name="gmode" checked={mode === "pay"} onChange={() => setMode("pay")} />ค่าแรง (บาท)</label>
        </div>
      </div>
      <div className="scroll-x">
        <table className="mgrid">
          <thead><tr>
            <th className="who">พนักงาน</th>
            {days.map((day) => (
              <th key={day} className={`${[0, 6].includes(weekday(day)) ? "we" : ""} ${anyHoliday.has(day) ? "hol" : ""}`}>
                <span className="dn">{Number(day.slice(8))}</span><span className="wd">{WD[weekday(day)]}</span></th>))}
            <th className="tot">รวม</th>
          </tr></thead>
          <tbody>
            {sum.map((r) => (
              <tr key={r.employee_id}>
                <th className="who"><button className="link-btn" onClick={() => onPick(r.employee_id)}>{empName(r)}</button></th>
                {days.map((day) => {
                  const x = by.get(`${r.employee_id}|${day}`);
                  const lv = off.get(`${r.employee_id}|${day}`);
                  if (!x && lv) return <td key={day} className="st-leave" title={`${dayShort(day)} · ${leaveLabel(lv)}`}>{leaveShort(lv)}</td>;
                  if (!x) return <td key={day} />;
                  const v = mode === "hours" ? hShort(x.worked_min) : money0(dayPay(x));
                  const title = `${dayShort(day)} · ${ST_LABEL[x.state] || x.state}${x.start_time ? ` · กะ ${hm(x.start_time)}–${hm(x.end_time)}` : ""}` +
                    `${x.check_in_at ? ` · เข้า ${timeHM(x.check_in_at)}` : ""} · ${hours(x.worked_min)} ชม.${Number(x.ot_min) ? ` (OT ${hours(x.ot_min)})` : ""}` +
                    ` · ${baht(dayPay(x))} บาท${x.holiday ? " · วันหยุดนักขัตฯ ×2" : ""}`;
                  return (
                    <td key={day} className={`st-${x.state}${x.holiday ? " hol" : ""}`} title={title}>
                      {x.state === "absent" ? "ขาด" : x.state === "pending" ? "รอ" : x.state === "rejected" ? "✕" : v || "·"}
                      {mode === "hours" && Number(x.ot_min) > 0 && <span className="ot">+{hShort(x.ot_min)}</span>}
                    </td>
                  );
                })}
                <td className="tot">{rowTot(r)}</td>
              </tr>
            ))}
          </tbody>
          <tfoot><tr>
            <th className="who">รวมต่อวัน</th>
            {dayTot.map((v, i) => <td key={days[i]}>{mode === "hours" ? hShort(v) : money0(v)}</td>)}
            <td className="tot">{grand}</td>
          </tr></tfoot>
        </table>
      </div>
      <p className="muted mgrid-legend">
        <span className="lg st-present">8</span> มาทำงาน (ชม.) <span className="lg st-late">8</span> สาย <span className="lg st-absent">ขาด</span> ไม่มา
        <span className="lg st-pending">รอ</span> รออนุมัติ <span className="lg st-leave">หยุด</span> วันหยุด/ลา <span className="lg hol">8</span> วันหยุดนักขัตฯ ×2 · <b>+2</b> = OT
        {mode === "pay" && <><br />ค่าแรงรายวันของพนักงานประจำนับเฉพาะ OT + ค่าวันหยุด − หักสาย เงินเดือนรวมอยู่ในช่อง &quot;รวม&quot; ท้ายแถว</>}
        <br />ชี้หรือแตะค้างที่ช่องเพื่อดูรายละเอียด
      </p>
    </section>
  );
}

/* ---------------------------------------------------------------- one person */
function PersonView({ r, rows, leaves, onBack }: { r: SummaryRow; rows: DetailRow[]; leaves: Leave[]; onBack: () => void }) {
  const ft = r.emp_type === "full_time";
  const sumOf = (f: (x: DetailRow) => number) => rows.reduce((a, x) => a + f(x), 0);
  return (
    <>
      <div className="person-head">
        <button className="btn btn-quiet btn-sm" id="mBack" onClick={onBack}>‹ ทุกคน</button>
        <h2 style={{ fontSize: 22 }}>{empName(r)}</h2>
        <span className="muted">{TYPE[r.emp_type]} · {ft ? `เงินเดือน ${baht(r.monthly_salary)} บาท` : `${baht(r.hourly_rate)} บาท/ชม.`}</span>
      </div>
      <div className="kpis">
        <div><div className="n">{r.days_worked}</div><div className="k">วันมาทำงาน{r.days_pending > 0 ? ` (รอ ${r.days_pending})` : ""}</div></div>
        <div><div className="n">{hours(r.worked_min)}</div><div className="k">ชม.ทำงาน</div></div>
        <div><div className="n">{hours(r.ot_min)}</div><div className="k">ชม. OT</div></div>
        <div><div className="n">{r.days_absent}</div><div className="k">วันขาด</div></div>
        <div><div className="n">{leaves.length}</div><div className="k">วันหยุด/ลา{leaves.length > 0 ? ` (${leaveBreakdown(leaves)})` : ""}</div></div>
        <div><div className="n">{r.holiday_days}</div><div className="k">วันนักขัตฯ</div></div>
        <div className="money"><div className="n">{baht(r.net_pay)}</div><div className="k">ต้องจ่ายเดือนนี้</div></div>
      </div>
      {leaves.length > 0 && (
        <p className="leave-list"><b>วันหยุด/ลา {leaves.length} วัน:</b>{" "}
          {leaves.map((l) => <span key={l.work_date} className="chip">{dayShort(l.work_date)} · {leaveLabel(l)}</span>)}</p>
      )}
      {rows.length ? (
        <div className="scroll-x">
          <table className="t" style={{ minWidth: 860 }}>
            <thead><tr><th>วัน</th><th>กะ</th><th>เข้า</th><th>สถานะ</th><th className="num">ชม.ทำงาน</th><th className="num">OT</th>
              {!ft && <th className="num">ค่าแรงปกติ</th>}<th className="num">ค่า OT</th><th className="num">ค่าวันหยุด</th>
              {ft && <th className="num">หักสาย</th>}<th className="num">รวมวันนี้</th></tr></thead>
            <tbody>
              {rows.map((x) => (
                <tr key={x.work_date} className={x.holiday ? "hol-row" : ""}>
                  <td>{dayShort(x.work_date)}{x.holiday && <span className="hol-tag" style={{ marginLeft: 6 }}>นักขัตฯ ×2</span>}</td>
                  <td className="time">{x.start_time ? `${hm(x.start_time)}–${hm(x.end_time)}` : "–"}</td>
                  <td className="time">{x.check_in_at ? timeHM(x.check_in_at) : "–"}</td>
                  <td><span className={`chip ${ST_CLS[x.state] || ""}`}>{ST_LABEL[x.state] || x.state}{x.state === "late" ? ` ${x.late_min} นาที` : ""}</span></td>
                  <td className="num">{hours(x.worked_min)}</td><td className="num">{hours(x.ot_min)}</td>
                  {!ft && <td className="num">{baht(x.pay_regular)}</td>}
                  <td className="num">{baht(x.pay_ot)}</td>
                  <td className="num">{Number(x.pay_holiday) ? baht(x.pay_holiday) : "–"}</td>
                  {ft && <td className="num">{Number(x.late_deduct) ? `−${baht(x.late_deduct)}` : "–"}</td>}
                  <td className="num"><b>{baht(dayPay(x))}</b></td>
                </tr>
              ))}
            </tbody>
            <tfoot><tr>
              <td colSpan={4}>รวม</td>
              <td className="num">{hours(r.worked_min)}</td><td className="num">{hours(r.ot_min)}</td>
              {!ft && <td className="num">{baht(r.pay_regular)}</td>}
              <td className="num">{baht(r.pay_ot)}</td><td className="num">{baht(r.pay_holiday)}</td>
              {ft && <td className="num">{Number(r.late_deduct) ? `−${baht(r.late_deduct)}` : "–"}</td>}
              <td className="num">{baht(sumOf(dayPay))}</td>
            </tr>
            {ft && <tr><td colSpan={9}>+ เงินเดือน</td><td className="num">{baht(r.monthly_salary)}</td></tr>}
            <tr><td colSpan={9}><b>ต้องจ่ายเดือนนี้</b></td><td className="num"><b>{baht(r.net_pay)}</b></td></tr>
            </tfoot>
          </table>
        </div>
      ) : <p className="muted" style={{ padding: "20px 0" }}>เดือนนี้ยังไม่มีข้อมูลของ {empName(r)}</p>}
    </>
  );
}
