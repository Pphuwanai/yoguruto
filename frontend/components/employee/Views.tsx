"use client";
import { useState } from "react";
import { DeviceRevokedError, emp, errText } from "@/lib/api";
import { addDays, addMonths, dayShort, dur, hm, hours, monthName, timeHM } from "@/lib/fmt";
import type { EmpMonth, Me } from "@/lib/types";
import { ErrorBox, toast, useLoad } from "@/lib/ui";

/* ------------------------------------------------------------------ shifts */
export function Shifts({ me }: { me: Me }) {
  const list = me.upcoming || [];
  return (
    <>
      <h2 className="section-title">ตารางกะ 14 วัน</h2>
      {!list.length ? <p className="empty">ยังไม่มีกะ เจ้าของร้านจะเป็นคนลงกะให้</p> : (
        <ul className="rows">
          {list.map((s) => (
            <li key={s.work_date} className={s.work_date === me.today ? "is-today" : ""}>
              <span className="r-main">{dayShort(s.work_date)}</span>
              <span className="r-sub">{s.branch_name || "ยังไม่ระบุสาขา"}</span>
              <span className="r-right r-time">{hm(s.start_time)}–{hm(s.end_time)}</span>
            </li>
          ))}
        </ul>
      )}
    </>
  );
}

/* ------------------------------------------------------------------ month (hours & late only, never money) */
const STATE_LABEL: Record<string, [string, string]> = {
  present: ["ตรงเวลา", "ok"], late: ["สาย", "late"], absent: ["ขาด", "absent"], pending: ["รออนุมัติ", "pending"], rejected: ["ไม่อนุมัติ", "bad"],
};

export function MonthView({ me }: { me: Me }) {
  const thisMonth = me.today.slice(0, 7) + "-01";
  const [m, setM] = useState(thisMonth);
  const q = useLoad(m, async () => (await emp<EmpMonth>("/month", { query: { month: m } })));

  const nav = (
    <div className="month-nav">
      <button className="icon-btn" id="mPrev" aria-label="เดือนก่อน" onClick={() => setM(addMonths(m, -1))}>‹</button>
      <h2>{monthName(m)}</h2>
      <button className="icon-btn" id="mNext" aria-label="เดือนถัดไป" disabled={m >= thisMonth} onClick={() => setM(addMonths(m, 1))}>›</button>
    </div>
  );
  if (q.error) return <>{nav}<ErrorBox message={q.error} onRetry={q.reload} /></>;
  const d = q.data;
  if (!d) return <>{nav}<p className="empty">กำลังโหลด…</p></>;
  const s = d.summary;
  return (
    <>
      {nav}
      <div className="stats">
        <div className="stat wide"><div className="v">{hours(s.worked_min)}<small>ชม.</small></div><div className="k">ชั่วโมงทำงาน (หักพักแล้ว) · OT {hours(s.ot_min)} ชม.</div></div>
        <div className="stat"><div className="v">{s.days_worked}<small>วัน</small></div><div className="k">มาทำงาน</div></div>
        <div className="stat"><div className="v">{s.late_min}<small>นาที</small></div><div className="k">มาสาย {s.late_days} ครั้ง</div></div>
        <div className="stat"><div className="v">{s.days_absent}<small>วัน</small></div><div className="k">ขาดงาน</div></div>
        <div className="stat"><div className="v">{s.days_pending}<small>วัน</small></div><div className="k">รออนุมัติ</div></div>
      </div>
      {d.days.length ? (
        <ul className="rows">
          {d.days.map((x) => {
            const [label, cls] = STATE_LABEL[x.state] || [x.state, ""];
            const shiftTxt = x.start_time ? `กะ ${hm(x.start_time)}–${hm(x.end_time)}` : "";
            const detail = x.state === "absent" ? shiftTxt
              : `${shiftTxt ? shiftTxt + " · " : ""}เข้า ${timeHM(x.check_in_at)}${Number(x.worked_min) ? ` · ${dur(x.worked_min)}` : ""}`;
            return (
              <li key={x.work_date}>
                <span className="r-main">{dayShort(x.work_date)}</span>
                <span className="r-sub">{detail}</span>
                <span className="r-right"><span className={`chip ${cls}`}>{label}{x.state === "late" ? ` ${x.late_min} นาที` : ""}</span></span>
              </li>
            );
          })}
        </ul>
      ) : <p className="empty">เดือนนี้ยังไม่มีข้อมูล</p>}
    </>
  );
}

/* ------------------------------------------------------------------ forgot to check in */
const REQ_ST: Record<string, [string, string]> = { pending: ["รออนุมัติ", "pending"], approved: ["อนุมัติแล้ว", "ok"], rejected: ["ไม่อนุมัติ", "bad"] };

export function Forgot({ me, reload }: { me: Me; reload: () => Promise<Me> }) {
  const today = me.today;
  const [date, setDate] = useState(today);
  const [time, setTime] = useState("");
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const reqs = me.requests || [];

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true); setErr("");
    try {
      await emp("/forgot", { method: "POST", body: { date, time, reason } });
      await reload();
      setTime(""); setReason("");
      toast("ส่งคำขอแล้ว รอเจ้าของอนุมัติ");
    } catch (e2) {
      if (!(e2 instanceof DeviceRevokedError)) setErr(errText(e2));
    }
    setBusy(false);
  };

  return (
    <>
      <h2 className="section-title">ขอเวลาเข้างาน (ลืมเช็คอิน)</h2>
      <p className="muted" style={{ marginBottom: 14 }}>ส่งเวลาที่มาถึงร้านจริง เจ้าของจะตรวจกับกล้องวงจรปิดก่อนอนุมัติ</p>
      <form className="stack" id="forgotForm" onSubmit={submit}>
        <label className="field">วันที่
          <input type="date" id="fDate" required value={date} max={today} min={addDays(today, -14)} onChange={(e) => setDate(e.target.value)} />
        </label>
        <label className="field">เวลาที่มาถึงร้าน
          <input type="time" id="fTime" required step={60} value={time} onChange={(e) => setTime(e.target.value)} />
        </label>
        <label className="field">เหตุผล <span className="field-hint">ไม่บังคับ</span>
          <textarea id="fReason" maxLength={300} placeholder="เช่น แบตหมด, ลืมกด" value={reason} onChange={(e) => setReason(e.target.value)} />
        </label>
        <button className="btn btn-block" type="submit" id="fBtn" disabled={busy}>{busy ? "กำลังส่ง…" : "ส่งคำขอ"}</button>
        {err && <div className="notice bad" role="alert">{err}</div>}
      </form>
      <h3 style={{ margin: "28px 0 10px", fontSize: 17 }}>คำขอของฉัน</h3>
      {reqs.length ? (
        <ul className="rows">
          {reqs.map((r) => (
            <li key={r.id}>
              <span className="r-main">{dayShort(r.work_date)} <span className="digits">{hm(r.requested_time)}</span></span>
              <span className="r-sub">{r.reason || "ไม่ได้ใส่เหตุผล"}</span>
              <span className="r-right"><span className={`chip ${REQ_ST[r.status][1]}`}>{REQ_ST[r.status][0]}</span></span>
            </li>
          ))}
        </ul>
      ) : <p className="empty">ยังไม่มีคำขอ</p>}
    </>
  );
}
