"use client";
import { Fragment } from "react";
import { admGet } from "@/lib/api";
import { addMonths, baht, dayShort, downloadText, hm, hours, monthName, num2, timeHM, toCSV } from "@/lib/fmt";
import type { DetailRow, SummaryRow } from "@/lib/types";
import { ErrorBox, useLoad } from "@/lib/ui";
import { TYPE, empName, useAdmin } from "./ctx";
import { SystemBanner } from "./DayViews";

const ST_LABEL: Record<string, string> = { present: "ตรงเวลา", late: "สาย", absent: "ขาด", pending: "รออนุมัติ", rejected: "ไม่อนุมัติ" };
const ST_CLS: Record<string, string> = { present: "ok", late: "late", absent: "absent", pending: "pending", rejected: "bad" };

export function ViewMonth() {
  const ctx = useAdmin();
  const m = ctx.nav.month || ctx.today.slice(0, 7) + "-01";
  const q = useLoad(`month|${m}`, async () => {
    const [sum, det] = await Promise.all([admGet<SummaryRow[]>("/month/summary", { month: m }), admGet<DetailRow[]>("/month/detail", { month: m })]);
    return { sum, det };
  });
  const go = (mm: string) => ctx.setNav({ month: mm, openEmp: null });
  const d = q.data;
  const tot = d ? d.sum.reduce((a, r) => a + Number(r.net_pay), 0) : 0;
  const pend = d ? d.sum.reduce((a, r) => a + r.days_pending, 0) : 0;
  const ym = m.slice(0, 7);

  const csvSummary = () => {
    if (!d) return;
    const rows: (string | number)[][] = [["เดือน", "พนักงาน", "ชื่อเล่น", "ประเภท", "ค่าแรง/ชม.", "เงินเดือน", "หักสาย/นาที", "วันทำงาน", "ขาด", "รออนุมัติ",
      "ชม.ทำงาน(หักพัก)", "ชม.ปกติ", "ชม.OT", "สาย(ครั้ง)", "สาย(นาที)", "ค่าแรง/เงินเดือน", "ค่าOT", "หักสาย", "สุทธิ"]];
    d.sum.forEach((r) => rows.push([ym, r.name, r.nickname || "", TYPE[r.emp_type], num2(r.hourly_rate), num2(r.monthly_salary), num2(r.late_rate_per_min),
      r.days_worked, r.days_absent, r.days_pending, hours(r.worked_min), hours(r.reg_min), hours(r.ot_min), r.late_days, r.late_min,
      num2(r.pay_regular), num2(r.pay_ot), num2(r.late_deduct), num2(r.net_pay)]));
    downloadText(`yoguruto-สรุป-${ym}.csv`, toCSV(rows));
  };
  const csvDetail = () => {
    if (!d) return;
    const SRC: Record<string, string> = { gps: "GPS", request: "คำขอลืมเช็คอิน", admin: "เจ้าของแก้" };
    const rows: (string | number)[][] = [["วันที่", "พนักงาน", "ประเภท", "สาขา", "กะเริ่ม", "กะเลิก", "เวลาเข้า", "สถานะ", "ที่มา", "สาย(นาที)", "พัก(นาที)",
      "ชม.ทำงาน", "ชม.OT", "ค่าแรงปกติ", "ค่าOT", "หักสาย"]];
    d.det.forEach((x) => rows.push([x.work_date, x.name, TYPE[x.emp_type], x.branch_name || "", hm(x.start_time), hm(x.end_time),
      x.check_in_at ? timeHM(x.check_in_at) : "", ST_LABEL[x.state] || x.state, SRC[x.source || ""] || "", x.late_min, x.break_min,
      hours(x.worked_min), hours(x.ot_min), num2(x.pay_regular), num2(x.pay_ot), num2(x.late_deduct)]));
    downloadText(`yoguruto-รายวัน-${ym}.csv`, toCSV(rows));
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
          <button className="btn btn-quiet btn-sm" id="csvSum" disabled={!d} onClick={csvSummary}>ดาวน์โหลดสรุป (CSV)</button>
          <button className="btn btn-quiet btn-sm" id="csvDet" disabled={!d} onClick={csvDetail}>ดาวน์โหลดรายวัน (CSV)</button>
        </div>
      </div>
      {q.error && <ErrorBox message={q.error} onRetry={q.reload} />}
      {!d && !q.error && <p className="muted">กำลังโหลด…</p>}
      {d && <>
        {pend > 0 && <div className="notice warn banner">มี {pend} วันที่ยังรออนุมัติ ยอดเงินจะเปลี่ยนหลังอนุมัติ <a href="#approve">ไปอนุมัติ</a></div>}
        <div className="scroll-x">
          <table className="t" style={{ minWidth: 920 }}>
            <thead><tr>
              <th>พนักงาน</th><th className="num">มาทำงาน</th><th className="num">ขาด</th><th className="num">ชม.ทำงาน</th><th className="num">OT (ชม.)</th>
              <th className="num">สาย</th><th className="num">ค่าแรง/เงินเดือน</th><th className="num">ค่า OT</th><th className="num">หักสาย</th><th className="num">สุทธิ</th></tr></thead>
            <tbody>
              {d.sum.map((r) => {
                const open = ctx.nav.openEmp === r.employee_id;
                const toggle = () => ctx.setNav({ openEmp: open ? null : r.employee_id });
                return (
                  <Fragment key={r.employee_id}>
                    <tr className={`click ${open ? "open" : ""}`} data-emp={r.employee_id} onClick={toggle}>
                      <td><button className="link-btn" style={{ textDecoration: "none", font: "inherit", fontWeight: 700, textAlign: "left", minHeight: 24 }}
                          aria-expanded={open} onClick={(e) => { e.stopPropagation(); toggle(); }}>{empName(r)}</button>
                        <span className="sub">{TYPE[r.emp_type]} · {r.emp_type === "part_time" ? `${baht(r.hourly_rate)} บาท/ชม.` : `หักสาย ${baht(r.late_rate_per_min)} บาท/นาที`}</span></td>
                      <td className="num">{r.days_worked}{r.days_pending > 0 && <span className="sub">รอ {r.days_pending}</span>}</td>
                      <td className="num">{r.days_absent}</td>
                      <td className="num">{hours(r.worked_min)}</td>
                      <td className="num">{hours(r.ot_min)}</td>
                      <td className="num">{r.late_min} นาที<span className="sub">{r.late_days} ครั้ง</span></td>
                      <td className="num">{baht(r.pay_regular)}</td>
                      <td className="num">{baht(r.pay_ot)}</td>
                      <td className="num">{Number(r.late_deduct) ? `−${baht(r.late_deduct)}` : "–"}</td>
                      <td className="num"><b>{baht(r.net_pay)}</b></td>
                    </tr>
                    {open && <tr><td colSpan={10} style={{ background: "#f8f9fc", padding: 0 }}><DetailTable rows={d.det.filter((x) => x.employee_id === r.employee_id)} type={r.emp_type} /></td></tr>}
                  </Fragment>
                );
              })}
            </tbody>
            <tfoot><tr><td colSpan={9}>รวมทั้งร้าน</td><td className="num">{baht(tot)}</td></tr></tfoot>
          </table>
        </div>
        <p className="muted" style={{ marginTop: 10, fontSize: 14 }}>กดชื่อเพื่อดูรายวัน · ชั่วโมงทำงานหักพักแล้ว · พนักงานประจำ สุทธิ = เงินเดือน + OT − หักสาย</p>
      </>}
    </>
  );
}

function DetailTable({ rows, type }: { rows: DetailRow[]; type: string }) {
  if (!rows.length) return <p className="muted" style={{ padding: 14 }}>ไม่มีข้อมูลเดือนนี้</p>;
  return (
    <table className="t" style={{ border: 0, borderRadius: 0 }}>
      <thead><tr><th>วัน</th><th>กะ</th><th>เข้า</th><th>สถานะ</th><th className="num">ชม.ทำงาน</th><th className="num">OT</th>
        <th className="num">{type === "part_time" ? "ค่าแรง" : "ค่า OT"}</th>{type === "full_time" && <th className="num">หักสาย</th>}</tr></thead>
      <tbody>
        {rows.map((x) => (
          <tr key={x.work_date}>
            <td>{dayShort(x.work_date)}</td>
            <td className="time">{x.start_time ? `${hm(x.start_time)}–${hm(x.end_time)}` : "–"}</td>
            <td className="time">{x.check_in_at ? timeHM(x.check_in_at) : "–"}</td>
            <td><span className={`chip ${ST_CLS[x.state] || ""}`}>{ST_LABEL[x.state] || x.state}{x.state === "late" ? ` ${x.late_min} นาที` : ""}</span></td>
            <td className="num">{hours(x.worked_min)}</td><td className="num">{hours(x.ot_min)}</td>
            <td className="num">{baht(type === "part_time" ? Number(x.pay_regular) + Number(x.pay_ot) : x.pay_ot)}</td>
            {type === "full_time" && <td className="num">{Number(x.late_deduct) ? `−${baht(x.late_deduct)}` : "–"}</td>}
          </tr>
        ))}
      </tbody>
    </table>
  );
}
