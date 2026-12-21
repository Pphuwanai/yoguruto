"use client";
import { useState } from "react";
import { admGet, admPost } from "@/lib/api";
import { addMinutesHM, dayLong, hm, timeHM } from "@/lib/fmt";
import type { Pending, PendingAtt, PendingReq } from "@/lib/types";
import { ErrorBox, toast, useLoad } from "@/lib/ui";
import { empName, useAction, useAdmin } from "./ctx";
import { ShiftCalc, SystemBanner } from "./DayViews";

export function ViewApprove() {
  const ctx = useAdmin();
  const q = useLoad("approve", async () => {
    const [p] = await Promise.all([admGet<Pending>("/pending"), ctx.refreshStatus()]);
    return p;
  });
  const p = q.data;
  const after = (msg: string) => { toast(msg); q.reload(); void ctx.refreshStatus(); };
  return (
    <>
      <SystemBanner />
      <div className="page-head"><h1>อนุมัติ</h1></div>
      {q.error && <ErrorBox message={q.error} onRetry={q.reload} />}
      {p ? <>
        <h2 className="sec">เช็คอินวันที่ไม่มีกะ <span className="muted" style={{ fontWeight: 500 }}>({p.attendance.length})</span></h2>
        {p.attendance.length ? <div className="list-card">{p.attendance.map((a) => <AttItem key={a.id} a={a} done={after} />)}</div> : <p className="muted">ไม่มีรายการ</p>}
        <h2 className="sec">คำขอลืมเช็คอิน <span className="muted" style={{ fontWeight: 500 }}>({p.requests.length})</span></h2>
        {p.requests.length ? <div className="list-card">{p.requests.map((r) => <ReqItem key={r.id} r={r} done={after} />)}</div> : <p className="muted">ไม่มีคำขอ</p>}
        <p className="muted" style={{ marginTop: 20, fontSize: 14 }}>ตรวจกับกล้องวงจรปิดก่อนอนุมัติ เวลาที่อนุมัติจะใช้คำนวณสายและค่าแรง</p>
      </> : !q.error && <p className="muted">กำลังโหลด…</p>}
    </>
  );
}

function BranchOptions() {
  const { branches } = useAdmin();
  return <><option value="">ไม่ระบุ</option>{branches.filter((b) => b.active).map((b) => <option key={b.id} value={b.id ?? ""}>{b.name}</option>)}</>;
}

function AttItem({ a, done }: { a: PendingAtt; done: (m: string) => void }) {
  const ctx = useAdmin();
  const st = timeHM(a.check_in_at);
  const [start, setStart] = useState(a.shift_start || st);
  const [end, setEnd] = useState(a.shift_end || addMinutesHM(st, ctx.settings.standard_minutes));
  const [branch, setBranch] = useState(String(a.branch_id ?? ""));
  const { busy, run } = useAction();
  return (
    <div className="item" data-att={a.id}>
      <div className="item-head"><b>{empName(a)}</b><span>{dayLong(a.work_date)} เข้า <b className="digits">{st}</b> ที่ {a.branch_name || "–"} (ห่าง {a.distance_m ?? "–"} ม.)</span></div>
      <div className="item-form">
        <label className="field">นับเวลาเริ่ม<input type="time" className="aStart" value={start} onChange={(e) => setStart(e.target.value)} /></label>
        <label className="field">เลิกงาน<input type="time" className="aEnd" value={end} onChange={(e) => setEnd(e.target.value)} /></label>
        <label className="field grow">สาขา<select className="aBranch" value={branch} onChange={(e) => setBranch(e.target.value)}><BranchOptions /></select></label>
        <button className="btn btn-ok aOk" disabled={busy} onClick={async () => {
          if ((await run(() => admPost(`/attendance/${a.id}/approve`, { start, end, branch_id: branch ? Number(branch) : null }))) !== undefined) done("อนุมัติแล้ว");
        }}>อนุมัติ</button>
        <button className="btn btn-danger aNo" disabled={busy} onClick={async () => {
          if (!(await ctx.confirm("ไม่อนุมัติ วันนี้จะไม่นับเวลาทำงานให้", "ไม่อนุมัติ", true))) return;
          if ((await run(() => admPost(`/attendance/${a.id}/reject`))) !== undefined) done("บันทึกแล้ว");
        }}>ไม่อนุมัติ</button>
      </div>
      <p className="calc-line aCalc"><ShiftCalc start={start} end={end} /></p>
    </div>
  );
}

function ReqItem({ r, done }: { r: PendingReq; done: (m: string) => void }) {
  const ctx = useAdmin();
  const hasShift = !!r.shift_start;
  const [time, setTime] = useState(hm(r.requested_time));
  const [start, setStart] = useState(hm(r.requested_time));
  const [end, setEnd] = useState(addMinutesHM(hm(r.requested_time), ctx.settings.standard_minutes));
  const [branch, setBranch] = useState(String(r.branch_id ?? ""));
  const { busy, run } = useAction();
  return (
    <div className="item" data-req={r.id} data-shift={hasShift ? 1 : 0}>
      <div className="item-head"><b>{empName(r)}</b>
        <span>{dayLong(r.work_date)} ขอเวลาเข้า <b className="digits">{hm(r.requested_time)}</b>{hasShift ? ` · กะ ${hm(r.shift_start)}–${hm(r.shift_end)}` : <> · <b>วันนั้นไม่มีกะ</b></>}</span></div>
      <p>{r.reason ? `เหตุผล: ${r.reason}` : <span className="muted">ไม่ได้ใส่เหตุผล</span>}</p>
      <div className="item-form">
        <label className="field">เวลาเข้าที่อนุมัติ<input type="time" className="rTime" value={time} onChange={(e) => setTime(e.target.value)} /></label>
        {!hasShift && <>
          <label className="field">กะเริ่ม<input type="time" className="rStart" value={start} onChange={(e) => setStart(e.target.value)} /></label>
          <label className="field">กะเลิก<input type="time" className="rEnd" value={end} onChange={(e) => setEnd(e.target.value)} /></label>
          <label className="field grow">สาขา<select className="rBranch" value={branch} onChange={(e) => setBranch(e.target.value)}><BranchOptions /></select></label></>}
        <button className="btn btn-ok rOk" disabled={busy} onClick={async () => {
          const body = { approve: true, time, start: hasShift ? null : start, end: hasShift ? null : end, branch_id: !hasShift && branch ? Number(branch) : null };
          if ((await run(() => admPost(`/requests/${r.id}/decide`, body))) !== undefined) done("อนุมัติแล้ว");
        }}>อนุมัติ</button>
        <button className="btn btn-danger rNo" disabled={busy} onClick={async () => {
          if (!(await ctx.confirm("ไม่อนุมัติคำขอนี้?", "ไม่อนุมัติ", true))) return;
          if ((await run(() => admPost(`/requests/${r.id}/decide`, { approve: false }))) !== undefined) done("บันทึกแล้ว");
        }}>ไม่อนุมัติ</button>
      </div>
    </div>
  );
}
