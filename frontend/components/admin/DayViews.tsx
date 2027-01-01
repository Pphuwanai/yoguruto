"use client";
import { useEffect, useState } from "react";
import { admDel, admGet, admPost, admPut } from "@/lib/api";
import { addDays, dayLong, dayShort, dm, dur, hm, minutesBetween, mondayOf, timeHM } from "@/lib/fmt";
import type { DayRow, Employee, Leave, LeaveKind, ShiftRow } from "@/lib/types";
import { ErrorBox, Modal, toast, useLoad } from "@/lib/ui";
import { LEAVE_KINDS, TYPE, empName, leaveLabel, leaveShort, useAction, useAdmin } from "./ctx";

export function SystemBanner() {
  const { status: st } = useAdmin();
  const last = st.last_cron_at ? new Date(st.last_cron_at) : null;
  const stale = !last || new Date(st.now).getTime() - last.getTime() > 5 * 60000;
  if (!stale) return null;
  return (
    <div className="notice warn banner">
      ระบบแจ้งเตือนอัตโนมัติยังไม่ทำงาน{last ? ` (ทำงานล่าสุด ${timeHM(last.toISOString())})` : ""} ดูวิธีแก้ที่หน้า <a href="#settings">ตั้งค่า</a>
    </div>
  );
}

/* ------------------------------------------------------------------ วันนี้ */
const DAY_STATE: Record<string, [string, string]> = {
  present: ["ตรงเวลา", "ok"], late: ["สาย", "late"], pending: ["รออนุมัติ", "pending"], rejected: ["ไม่อนุมัติ", "bad"],
  absent: ["ขาด", "absent"], not_in: ["ยังไม่มา", "warn"], upcoming: ["ยังไม่ถึงเวลา", ""], off: ["ไม่มีกะ", ""],
};

export function ViewToday() {
  const ctx = useAdmin();
  const day = ctx.nav.day || ctx.today;
  const q = useLoad(`today|${day}`, async () => {
    const [rows] = await Promise.all([admGet<DayRow[]>("/day", { date: day }), ctx.refreshStatus()]);
    return rows;
  });
  const [edit, setEdit] = useState<{ emp: number; time: string } | null>(null);
  const { run } = useAction();
  const reload = q.reload;

  useEffect(() => {
    const t = setInterval(() => { if (!edit) reload(); }, 60000);
    return () => clearInterval(t);
  }, [edit, reload]);

  const go = (d: string) => ctx.setNav({ day: d });
  const isToday = day === ctx.today;
  const rows = q.data;
  const work = rows ? rows.filter((r) => r.state !== "off") : [];
  const off = rows ? rows.filter((r) => r.state === "off") : [];
  const c = (k: string[]) => work.filter((r) => k.includes(r.state)).length;

  return (
    <>
      <SystemBanner />
      <div className="page-head">
        <h1>{isToday ? "วันนี้" : "รายวัน"} <span className="muted" style={{ fontWeight: 500, fontSize: 18 }}>{dayLong(day)}</span></h1>
        <div className="tools">
          <span className="stepper">
            <button className="icon-btn" id="dPrev" aria-label="วันก่อน" onClick={() => go(addDays(day, -1))}>‹</button>
            <input type="date" id="dPick" aria-label="เลือกวันที่" value={day} style={{ width: "auto" }} onChange={(e) => e.target.value && go(e.target.value)} />
            <button className="icon-btn" id="dNext" aria-label="วันถัดไป" onClick={() => go(addDays(day, 1))}>›</button>
          </span>
          {!isToday && <button className="btn btn-quiet btn-sm" id="dToday" onClick={() => go(ctx.today)}>กลับมาวันนี้</button>}
        </div>
      </div>
      {q.error && <ErrorBox message={q.error} onRetry={q.reload} />}
      {rows && <>
        <div className="counts">
          <div><div className="n">{c(["present", "late"])}</div><div className="k">มาแล้ว</div></div>
          <div><div className="n">{c(["late"])}</div><div className="k">มาสาย</div></div>
          <div><div className="n">{c(["not_in", "upcoming"])}</div><div className="k">ยังไม่มา</div></div>
          <div><div className="n">{c(["absent"])}</div><div className="k">ขาด</div></div>
          <div><div className="n">{c(["pending"])}</div><div className="k">รออนุมัติ</div></div>
        </div>
        {work.length ? (
          <table className="t stack">
            <thead><tr><th>พนักงาน</th><th>กะ</th><th>เข้างาน</th><th>สถานะ</th><th></th></tr></thead>
            <tbody>
              {work.map((r) => {
                const [label, cls] = DAY_STATE[r.state] || [r.state, ""];
                return (
                  <tr key={r.employee_id}>
                    <td><b>{empName(r)}</b><span className="sub">{TYPE[r.emp_type]}</span></td>
                    <td className="time" data-k="กะ">{r.shift_id ? <>{hm(r.start_time)}–{hm(r.end_time)}<span className="sub">{r.shift_branch || ""}</span></> : <span className="sub">ไม่มีกะ</span>}</td>
                    <td className="time" data-k="เข้า">{r.attendance_id ? <>{timeHM(r.check_in_at)}<span className="sub">{r.checkin_branch || ""}{r.distance_m != null ? ` ห่าง ${Math.round(r.distance_m)} ม.` : ""}{r.source === "request" ? " · จากคำขอ" : r.source === "admin" ? " · แก้โดยเจ้าของ" : ""}</span></> : "–"}</td>
                    <td><span className={`chip ${cls}`}>{label}{r.state === "late" ? ` ${r.late_min} นาที` : ""}</span></td>
                    <td className="actions">
                      {r.state === "pending" && <a className="btn btn-sm" href="#approve">ไปอนุมัติ</a>}
                      {r.attendance_id ? <>
                        <button className="btn btn-quiet btn-sm" data-edit={r.employee_id} onClick={() => setEdit({ emp: r.employee_id, time: timeHM(r.check_in_at) })}>แก้เวลาเข้า</button>
                        <button className="btn btn-quiet btn-sm" data-del={r.attendance_id} onClick={async () => {
                          if (!(await ctx.confirm(<>ลบเวลาเข้างานของ <b>{r.name}</b> วันที่ {dayLong(day)}?</>, "ลบ", true))) return;
                          if ((await run(() => admDel("/attendance/" + r.attendance_id))) !== undefined) { toast("ลบแล้ว"); reload(); }
                        }}>ลบ</button></>
                        : r.shift_id ? <button className="btn btn-quiet btn-sm" data-edit={r.employee_id} onClick={() => setEdit({ emp: r.employee_id, time: hm(r.start_time) })}>ใส่เวลาเข้า</button> : null}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        ) : <p className="empty muted" style={{ padding: "30px 0" }}>วันนี้ยังไม่มีกะ <a href="#schedule">ไปลงกะ</a></p>}
        {off.length > 0 && <p className="muted" style={{ marginTop: 14 }}>ไม่มีกะ: {off.map((r) => r.nickname || r.name).join(", ")}</p>}
      </>}
      {!rows && !q.error && <p className="muted" style={{ padding: "30px 0" }}>กำลังโหลด…</p>}
      {edit && <EditTimeDialog emp={ctx.employees.find((e) => e.id === edit.emp)} day={day} time={edit.time}
        onClose={() => setEdit(null)} onSaved={() => { setEdit(null); reload(); }} />}
    </>
  );
}

function EditTimeDialog({ emp, day, time, onClose, onSaved }: { emp?: Employee; day: string; time: string; onClose: () => void; onSaved: () => void }) {
  const [t, setT] = useState(time);
  const { busy, run } = useAction();
  const save = async () => {
    if (!emp) return;
    if ((await run(() => admPut("/attendance", { employee_id: emp.id, date: day, time: t }))) !== undefined) { toast("บันทึกเวลาเข้างานแล้ว"); onSaved(); }
  };
  return (
    <Modal onClose={onClose} label="แก้เวลาเข้างาน">
      <form className="dlg-body" id="eForm" onSubmit={(e) => { e.preventDefault(); void save(); }}>
        <h2 style={{ fontSize: 20 }}>เวลาเข้างาน {empName(emp)}</h2>
        <p className="muted">{dayLong(day)} ใช้ตอนพนักงานลืมเช็คอินหรือเวลาไม่ตรงกับกล้อง ต้องแจ้งเจ้าของและตรวจกล้องก่อนแก้</p>
        <label className="field">เวลาเข้างาน<input type="time" id="eTime" value={t} onChange={(e) => setT(e.target.value)} required /></label>
      </form>
      <div className="dlg-actions">
        <button className="btn btn-quiet" onClick={onClose}>ยกเลิก</button>
        <button className="btn" id="eSave" disabled={busy || !t} onClick={() => void save()}>บันทึก</button>
      </div>
    </Modal>
  );
}

/* ------------------------------------------------------------------ ตารางกะ */
export function ViewSchedule() {
  const ctx = useAdmin();
  const { settings: st } = ctx;
  const mon = ctx.nav.week || mondayOf(ctx.today);
  const days = [...Array(7)].map((_, i) => addDays(mon, i));
  const q = useLoad(`sched|${mon}`, async () => {
    const [shifts, leaves] = await Promise.all([admGet<ShiftRow[]>("/shifts", { from: days[0], to: days[6] }),
      admGet<Leave[]>("/leaves", { from: days[0], to: days[6] }).catch(() => [] as Leave[])]); // older API: no leaves
    return { shifts, leaves };
  });
  const [dlg, setDlg] = useState<{ emp: Employee; day: string } | null>(null);
  const { busy, run } = useAction();
  const emps = ctx.employees.filter((e) => e.active);
  const shifts = q.data?.shifts || [];
  const map = new Map(shifts.map((s) => [`${s.employee_id}|${s.work_date}`, s]));
  const leaveMap = new Map((q.data?.leaves || []).map((l) => [`${l.employee_id}|${l.work_date}`, l]));
  const usedTimes = [...new Set(shifts.map((s) => `${hm(s.start_time)}–${hm(s.end_time)}`))];
  const branchName = (id: number | null) => ctx.branches.find((b) => b.id === id)?.name || "";
  const go = (m: string) => ctx.setNav({ week: m });

  const copy = async () => {
    if (!(await ctx.confirm(`คัดลอกกะทั้งหมดจากสัปดาห์ ${dm(addDays(mon, -7))} – ${dm(addDays(mon, -1))} มาใส่สัปดาห์นี้? (ช่องที่มีกะอยู่แล้วจะไม่ถูกทับ)`, "คัดลอก"))) return;
    const r = await run(() => admPost<{ count: number }>("/shifts/copy-week", { src_monday: addDays(mon, -7), dst_monday: mon }));
    if (r) { toast(r.count ? `คัดลอกแล้ว ${r.count} กะ` : "ไม่มีกะให้คัดลอก"); q.reload(); }
  };

  return (
    <>
      <SystemBanner />
      <div className="page-head"><h1>ตารางกะ</h1>
        <div className="tools">
          <span className="stepper">
            <button className="icon-btn" id="wPrev" aria-label="สัปดาห์ก่อน" onClick={() => go(addDays(mon, -7))}>‹</button>
            <span className="label">{dm(days[0])} – {dm(days[6])}</span>
            <button className="icon-btn" id="wNext" aria-label="สัปดาห์ถัดไป" onClick={() => go(addDays(mon, 7))}>›</button>
          </span>
          <button className="btn btn-quiet btn-sm" id="wThis" onClick={() => go(mondayOf(ctx.today))}>สัปดาห์นี้</button>
          <button className="btn btn-sm" id="wCopy" disabled={busy} onClick={() => void copy()}>คัดลอกกะจากสัปดาห์ก่อน</button>
        </div>
      </div>
      {q.error && <ErrorBox message={q.error} onRetry={q.reload} />}
      {emps.length ? (
        <>
          <div className="scroll-x">
            <table className="grid">
              <thead><tr><th style={{ textAlign: "left", paddingLeft: 12 }}>พนักงาน</th>
                {days.map((d) => <th key={d} className={d === ctx.today ? "today" : ""}>{dayShort(d)}</th>)}</tr></thead>
              <tbody>
                {emps.map((e) => (
                  <tr key={e.id}>
                    <th>{e.nickname || e.name}<span className="sub">{TYPE[e.emp_type]}</span></th>
                    {days.map((d) => {
                      const s = map.get(`${e.id}|${d}`);
                      const past = d < ctx.today ? "past" : "";
                      const lv = leaveMap.get(`${e.id}|${d}`);
                      if (!s && lv) return (
                        <td key={d}><button className={`cell leave ${past}`} data-e={e.id} data-d={d} aria-label={`วันหยุด ${e.name} ${dayShort(d)}`} onClick={() => setDlg({ emp: e, day: d })}>
                          <span className="lv">{leaveShort(lv)}</span>{lv.kind === "other" && lv.note && <span className="br">{lv.note}</span>}
                        </button></td>);
                      if (!s) return <td key={d}><button className={`cell ${past}`} data-e={e.id} data-d={d} aria-label={`เพิ่มกะ ${e.name} ${dayShort(d)}`} onClick={() => setDlg({ emp: e, day: d })}>+</button></td>;
                      const len = minutesBetween(hm(s.start_time), hm(s.end_time));
                      const ot = len > st.standard_minutes;
                      return (
                        <td key={d}><button className={`cell has ${ot ? "ot" : ""} ${s.holiday ? "hol" : ""} ${past}`} data-e={e.id} data-d={d} onClick={() => setDlg({ emp: e, day: d })}>
                          <span className="tm">{hm(s.start_time)}–{hm(s.end_time)}</span>
                          <span className="br">{branchName(s.branch_id) || "–"}{ot ? ` · OT ${dur(len - st.standard_minutes)}` : ""}</span>
                          {s.holiday && <span className="hol-tag">นักขัตฯ ×2</span>}
                        </button></td>
                      );
                    })}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="muted" style={{ marginTop: 10, fontSize: 14 }}>กดช่องเพื่อลงหรือแก้กะ กรอบสีเหลืองคือกะที่ยาวเกิน {dur(st.standard_minutes)} (มี OT)</p>
        </>
      ) : <div className="notice">ยังไม่มีพนักงาน <a href="#staff">เพิ่มพนักงาน</a> ก่อนลงกะ</div>}
      {dlg && <ShiftDialog emp={dlg.emp} day={dlg.day} s={map.get(`${dlg.emp.id}|${dlg.day}`)} leave={leaveMap.get(`${dlg.emp.id}|${dlg.day}`)} usedTimes={usedTimes}
        onClose={() => setDlg(null)} onChanged={() => { setDlg(null); q.reload(); }} />}
    </>
  );
}

function ShiftCalc({ start, end }: { start: string; end: string }) {
  const { settings: st } = useAdmin();
  if (!start || !end) return null;
  const len = minutesBetween(start, end);
  if (len <= 0) return <span style={{ color: "var(--stamp)" }}>เวลาเลิกต้องหลังเวลาเข้า</span>;
  const brk = len >= st.break_min_shift_minutes ? st.break_minutes : 0;
  const ot = Math.max(0, len - st.standard_minutes);
  const reg = Math.max(0, len - ot - brk);
  return <>กะยาว {dur(len)} = ทำงานปกติ {dur(reg)}{brk ? ` + พัก ${dur(brk)}` : ""}{ot ? ` + OT ${dur(ot)}` : ""}</>;
}
export { ShiftCalc };

function ShiftDialog({ emp, day, s, leave, usedTimes, onClose, onChanged }: {
  emp: Employee; day: string; s?: ShiftRow; leave?: Leave; usedTimes: string[]; onClose: () => void; onChanged: () => void }) {
  const { branches, confirm } = useAdmin();
  // a day is either a shift or a day off / leave (counted only, never paid or deducted)
  const [mode, setMode] = useState<"shift" | "leave">(leave && !s ? "leave" : "shift");
  const [kind, setKind] = useState<LeaveKind>(leave?.kind || "weekly");
  const [note, setNote] = useState(leave?.kind === "other" ? leave.note || "" : "");
  const active = branches.filter((b) => b.active);
  const presets = [...new Set(["10:00–19:00", ...usedTimes])].slice(0, 6);
  const [start, setStart] = useState(s ? hm(s.start_time) : "10:00");
  const [end, setEnd] = useState(s ? hm(s.end_time) : "19:00");
  const [branch, setBranch] = useState<string>(String(s ? s.branch_id ?? "" : emp.home_branch_id ?? active[0]?.id ?? ""));
  const [holiday, setHoliday] = useState(!!s?.holiday);
  const { busy, run } = useAction();
  // Already checked in and the shift moves (e.g. morning -> evening, or a new shift added after a no-shift
  // check-in, or the old shift deleted and a new one made): offer to cancel that check-in so the employee can
  // check in again. The check-in is read from the day view, so it is found even when the day had no shift.
  // Ticked by default when the check-in is over an hour before the new start.
  const [dayAtt, setDayAtt] = useState<{ at: string } | null>(
    s?.attendance ? { at: s.check_in_at ? timeHM(s.check_in_at) : "" } : null);
  useEffect(() => {
    let live = true;
    admGet<DayRow[]>("/day", { date: day }).then((rows) => {
      const r = rows.find((x) => x.employee_id === emp.id);
      if (live) setDayAtt(r?.attendance_id ? { at: timeHM(r.check_in_at) } : null);
    }).catch(() => { /* keep what the week list said */ });
    return () => { live = false; };
  }, [day, emp.id]);
  const inAt = dayAtt && dayAtt.at !== "–" ? dayAtt.at : "";
  const moved = !s || start !== hm(s.start_time) || end !== hm(s.end_time);
  const farBefore = !!inAt && minutesBetween(inAt, start) > 60;
  const [resetPick, setResetPick] = useState<boolean | null>(null);
  const reset = !!dayAtt && moved && (resetPick ?? farBefore);
  const save = async () => {
    const r = await run(() => admPut<{ ok: boolean; checkin_removed?: boolean }>("/shifts",
      { employee_id: emp.id, date: day, start, end, branch_id: branch ? Number(branch) : null, reset_checkin: reset, holiday }));
    if (r !== undefined) {
      toast(r?.checkin_removed ? "บันทึกกะแล้ว ยกเลิกการเช็คอินเดิมและแจ้งพนักงานแล้ว" : "บันทึกกะแล้ว"); onChanged();
    }
  };
  const del = async () => {
    if ((await run(() => admDel("/shifts", { employee_id: emp.id, date: day }))) !== undefined) { toast("ลบกะแล้ว"); onChanged(); }
  };
  const saveLeave = async () => {
    if (s && !(await confirm(<>กะ {hm(s.start_time)}–{hm(s.end_time)} ของวันนี้จะถูกลบ แล้วลงเป็นวันหยุดแทน</>, "ลงวันหยุด"))) return;
    if (kind === "other" && !note.trim()) { toast("กรุณาระบุเหตุผลการลา"); return; }
    const body = { employee_id: emp.id, date: day, kind, note: kind === "other" ? note.trim() : "" };
    if ((await run(() => admPut("/leaves", body))) !== undefined) { toast("ลงวันหยุดแล้ว"); onChanged(); }
  };
  const delLeave = async () => {
    if ((await run(() => admDel("/leaves", { employee_id: emp.id, date: day }))) !== undefined) { toast("ลบวันหยุดแล้ว"); onChanged(); }
  };
  return (
    <Modal onClose={onClose} label="กะทำงาน">
      <form className="dlg-body" id="sForm" onSubmit={(e) => { e.preventDefault(); void (mode === "leave" ? saveLeave() : save()); }}>
        <h2 style={{ fontSize: 20 }}>{empName(emp)}</h2><p className="muted" style={{ marginTop: -8 }}>{dayLong(day)}</p>
        <div className="seg" role="radiogroup" aria-label="ประเภท" style={{ justifySelf: "start" }}>
          <label><input type="radio" name="sMode" id="sModeShift" checked={mode === "shift"} onChange={() => setMode("shift")} />กะทำงาน</label>
          <label><input type="radio" name="sMode" id="sModeLeave" checked={mode === "leave"} onChange={() => setMode("leave")} />วันหยุด / ลา</label>
        </div>
        {mode === "leave" ? <>
          <div className="leave-kinds" role="radiogroup" aria-label="ประเภทวันหยุด">
            {LEAVE_KINDS.map(([k, label]) => (
              <label key={k} className={`leave-kind${kind === k ? " on" : ""}`}>
                <input type="radio" name="lKind" value={k} id={`lKind-${k}`} checked={kind === k} onChange={() => setKind(k)} />{label}
              </label>
            ))}
          </div>
          {kind === "other" && <label className="field">เหตุผลการลา
            <input type="text" id="lNote" maxLength={200} required placeholder="เช่น ลากิจ, งานบวช, ธุระครอบครัว" value={note} onChange={(e) => setNote(e.target.value)} /></label>}
          <p className="muted" style={{ fontSize: 14 }}>ใช้นับจำนวนวันหยุดในสรุปเดือนเท่านั้น ไม่หักเงิน{s ? " · กะของวันนี้จะถูกลบ" : ""}</p>
        </> : <>
        {leave && <div className="notice">วันนี้ลงเป็น{leaveLabel(leave)}ไว้ ถ้าบันทึกกะ วันหยุดจะถูกยกเลิก</div>}
        <div className="presets">{presets.map((p) => (
          <button type="button" key={p} data-p={p} onClick={() => { const [a, z] = p.split("–"); setStart(a); setEnd(z); }}>{p}</button>))}</div>
        <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 12 }}>
          <label className="field">เข้างาน<input type="time" id="sStart" value={start} onChange={(e) => setStart(e.target.value)} required /></label>
          <label className="field">เลิกงาน<input type="time" id="sEnd" value={end} onChange={(e) => setEnd(e.target.value)} required /></label>
        </div>
        <p className="calc-line" id="sCalc"><ShiftCalc start={start} end={end} /></p>
        <label className="field">สาขา<select id="sBranch" value={branch} onChange={(e) => setBranch(e.target.value)}>
          <option value="">ไม่ระบุ</option>{active.map((b) => <option key={b.id} value={b.id ?? ""}>{b.name}</option>)}</select></label>
        <label className={`check-row holiday-pick${holiday ? " on" : ""}`}>
          <input type="checkbox" id="sHoliday" checked={holiday} onChange={(e) => setHoliday(e.target.checked)} />
          <span><b>วันหยุดนักขัตฤกษ์</b> <span className="muted">ค่าแรงทุกชั่วโมงคูณ 2</span></span>
        </label>
        {dayAtt && (moved ? (
          <div className="notice warn">
            <label className="check-row">
              <input type="checkbox" id="sReset" checked={reset} onChange={(e) => setResetPick(e.target.checked)} />
              <span><b>ยกเลิกการเช็คอินเดิม{inAt ? ` (${inAt} น.)` : ""}</b> ให้พนักงานเช็คอินใหม่ตามกะใหม่</span>
            </label>
            <span className="muted" style={{ fontSize: 14 }}>{reset
              ? "พนักงานจะได้แจ้งเตือนว่ากะเปลี่ยน และต้องกดเช็คอินใหม่เมื่อมาถึง"
              : "ถ้าไม่ติ๊ก จะใช้เวลาเช็คอินเดิมกับกะใหม่ (อาจกลายเป็นมาสาย/มาก่อน) และพนักงานเช็คอินซ้ำวันนี้ไม่ได้"}</span>
          </div>
        ) : <div className="notice warn">พนักงานเช็คอินวันนี้แล้ว{inAt ? ` ตอน ${inAt} น.` : ""} ถ้าแก้เวลากะ ระบบจะคำนวณสายและเงินใหม่ตามเวลากะใหม่</div>)}
        </>}
      </form>
      {mode === "leave" ? (
        <div className="dlg-actions">
          {leave && <button className="btn btn-danger" id="lDel" style={{ marginRight: "auto" }} disabled={busy} onClick={() => void delLeave()}>ลบวันหยุด</button>}
          <button className="btn btn-quiet" onClick={onClose}>ยกเลิก</button>
          <button className="btn" id="lSave" disabled={busy} onClick={() => void saveLeave()}>บันทึกวันหยุด</button>
        </div>
      ) : (
        <div className="dlg-actions">
          {s && <button className="btn btn-danger" id="sDel" style={{ marginRight: "auto" }} disabled={busy} onClick={() => void del()}>ลบกะ</button>}
          <button className="btn btn-quiet" onClick={onClose}>ยกเลิก</button>
          <button className="btn" id="sSave" disabled={busy} onClick={() => void save()}>บันทึก</button>
        </div>
      )}
    </Modal>
  );
}
