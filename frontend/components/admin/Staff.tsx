"use client";
import { useState } from "react";
import { admGet, admPost } from "@/lib/api";
import { baht, dmTime } from "@/lib/fmt";
import type { Employee, EmpType } from "@/lib/types";
import { ErrorBox, Modal, toast, useLoad } from "@/lib/ui";
import { TYPE, empName, useAction, useAdmin } from "./ctx";
import { SystemBanner } from "./DayViews";

const appUrl = () => `${location.origin}/`;
async function copyText(t: string) {
  try { await navigator.clipboard.writeText(t); toast("คัดลอกแล้ว"); }
  catch { toast("คัดลอกไม่ได้ กดค้างที่ช่องแล้วคัดลอกเอง"); }
}

export function ViewStaff() {
  const ctx = useAdmin();
  const { setEmployees } = ctx;
  const q = useLoad("staff", async () => { const e = await admGet<Employee[]>("/employees"); setEmployees(e); return e; });
  const [edit, setEdit] = useState<Employee | "new" | null>(null);
  const [pin, setPin] = useState<{ e: Employee; pin: string } | null>(null);
  const { busy, run } = useAction();
  const list = q.data || ctx.employees;
  const branchName = (id: number | null) => ctx.branches.find((b) => b.id === id)?.name || "";

  const issuePin = async (e: Employee, fresh?: boolean) => {
    if (!fresh && (e.device || e.pin_pending)) {
      if (!(await ctx.confirm(<>ออก PIN ใหม่ให้ <b>{empName(e)}</b>? เครื่องเดิมจะใช้ไม่ได้ทันที ต้องใส่ PIN ใหม่ในเครื่องที่จะใช้</>, "ออก PIN ใหม่", true))) return;
    }
    const r = await run(() => admPost<{ pin: string }>(`/employees/${e.id}/pin`));
    if (r) setPin({ e, pin: r.pin });
  };

  return (
    <>
      <SystemBanner />
      <div className="page-head"><h1>พนักงาน</h1><div className="tools"><button className="btn" id="addEmp" onClick={() => setEdit("new")}>เพิ่มพนักงาน</button></div></div>
      {q.error && <ErrorBox message={q.error} onRetry={q.reload} />}
      {list.length ? (
        <table className="t stack">
          <thead><tr><th>ชื่อ</th><th>ประเภท / ค่าแรง</th><th>เครื่อง</th><th>แจ้งเตือน</th><th></th></tr></thead>
          <tbody>
            {list.map((e) => (
              <tr key={e.id} style={e.active ? undefined : { opacity: 0.55 }}>
                <td><b>{empName(e)}</b>{!e.active && <span className="sub">ปิดใช้งาน</span>}<span className="sub">{branchName(e.home_branch_id)}</span></td>
                <td data-k="ประเภท">{TYPE[e.emp_type]}<span className="sub">{e.emp_type === "part_time" ? `${baht(e.hourly_rate)} บาท/ชม.` : `เงินเดือน ${baht(e.monthly_salary)} · หักสาย ${baht(e.late_rate_per_min)}/นาที`}</span></td>
                <td data-k="เครื่อง">{e.device ? <><span className="chip ok">ผูกเครื่องแล้ว</span><span className="sub">ใช้ล่าสุด {e.device.last_seen_at ? dmTime(e.device.last_seen_at) : "–"}</span></>
                  : e.pin_pending ? <span className="chip pending">รอใส่ PIN</span> : <span className="chip">ยังไม่ผูก</span>}</td>
                <td data-k="แจ้งเตือน">{e.push ? <span className="chip ok">เปิด</span> : <span className="chip">ปิด</span>}</td>
                <td className="actions">
                  {e.active && <button className="btn btn-sm" data-pin={e.id} disabled={busy} onClick={() => void issuePin(e)}>{e.device || e.pin_pending ? "ออก PIN ใหม่" : "ออก PIN"}</button>}
                  <button className="btn btn-quiet btn-sm" data-edit={e.id} onClick={() => setEdit(e)}>แก้ไข</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : !q.loading && <div className="notice">ยังไม่มีพนักงาน กด “เพิ่มพนักงาน” เพื่อเริ่ม</div>}
      <h2 className="sec">ลิงก์แอปพนักงาน</h2>
      <div className="copy-row"><input type="text" readOnly aria-label="ลิงก์แอปพนักงาน" value={appUrl()} id="appUrl" /><button className="btn btn-quiet" id="copyUrl" onClick={() => void copyText(appUrl())}>คัดลอก</button></div>
      <p className="muted" style={{ marginTop: 8, fontSize: 14 }}>ส่งลิงก์นี้ให้พนักงาน เปิดในมือถือ เพิ่มไปยังหน้าจอโฮม แล้วใส่ PIN ที่ออกให้ (PIN ใช้ได้ครั้งเดียว 1 คน 1 เครื่อง)</p>

      {edit && <EmpDialog e={edit === "new" ? null : edit} onClose={() => setEdit(null)} onSaved={async (id, isNew) => {
        setEdit(null); toast("บันทึกแล้ว");
        const fresh = await admGet<Employee[]>("/employees"); setEmployees(fresh); q.reload();
        const e = fresh.find((x) => x.id === id);
        if (isNew && e) void issuePin(e, true);
      }} />}
      {pin && <PinDialog e={pin.e} pin={pin.pin} onClose={() => { setPin(null); q.reload(); }} />}
    </>
  );
}

function EmpDialog({ e, onClose, onSaved }: { e: Employee | null; onClose: () => void; onSaved: (id: number, isNew: boolean) => void }) {
  const ctx = useAdmin();
  const isNew = !e;
  const [name, setName] = useState(e?.name ?? "");
  const [nick, setNick] = useState(e?.nickname ?? "");
  const [type, setType] = useState<EmpType>(e?.emp_type ?? "part_time");
  const [hourly, setHourly] = useState(String(e?.hourly_rate ?? 0));
  const [salary, setSalary] = useState(String(e?.monthly_salary ?? 0));
  const [late, setLate] = useState(String(e?.late_rate_per_min ?? 0));
  const [branch, setBranch] = useState(String(e ? e.home_branch_id ?? "" : ctx.branches.find((b) => b.active)?.id ?? ""));
  const [active, setActive] = useState(e?.active ?? true);
  const [err, setErr] = useState("");
  const { busy, run } = useAction();
  const ft = type === "full_time";

  const save = async () => {
    if (!name.trim()) { setErr("กรุณาใส่ชื่อ"); return; }
    setErr("");
    if (e && e.active && !active && !(await ctx.confirm(<>ปิดใช้งาน {name}? เครื่องที่ผูกไว้จะใช้เช็คอินไม่ได้</>, "ปิดใช้งาน", true))) return;
    const r = await run(() => admPost<{ id: number }>("/employees", {
      id: e ? e.id : null, name: name.trim(), nickname: nick, emp_type: type,
      hourly_rate: Number(hourly || 0), monthly_salary: Number(salary || 0), late_rate_per_min: Number(late || 0),
      home_branch_id: branch ? Number(branch) : null, active,
    }));
    if (r) onSaved(r.id ?? e!.id, isNew);
  };

  return (
    <Modal onClose={onClose} label={isNew ? "เพิ่มพนักงาน" : "แก้ไขพนักงาน"}>
      <form className="dlg-body" id="empForm" onSubmit={(ev) => { ev.preventDefault(); void save(); }}>
        <h2 style={{ fontSize: 20 }}>{isNew ? "เพิ่มพนักงาน" : "แก้ไขพนักงาน"}</h2>
        <label className="field">ชื่อ<input type="text" id="fName" value={name} onChange={(x) => setName(x.target.value)} required maxLength={80} /></label>
        <label className="field">ชื่อเล่น <span className="field-hint">ไม่บังคับ</span><input type="text" id="fNick" value={nick} onChange={(x) => setNick(x.target.value)} maxLength={40} /></label>
        <div className="field">ประเภท
          <div className="seg" role="radiogroup" aria-label="ประเภทพนักงาน">
            <label><input type="radio" name="fType" value="part_time" checked={!ft} onChange={() => setType("part_time")} />Part-time</label>
            <label><input type="radio" name="fType" value="full_time" checked={ft} onChange={() => setType("full_time")} />ประจำ</label>
          </div></div>
        {!ft && <label className="field pt">ค่าแรงต่อชั่วโมง (บาท)<input type="number" id="fHourly" min="0" step="0.01" value={hourly} onChange={(x) => setHourly(x.target.value)} /></label>}
        {ft && <>
          <label className="field ft">เงินเดือน (บาท)<input type="number" id="fSalary" min="0" step="0.01" value={salary} onChange={(x) => setSalary(x.target.value)} /></label>
          <label className="field ft">หักมาสาย (บาทต่อนาที)<input type="number" id="fLate" min="0" step="0.01" value={late} onChange={(x) => setLate(x.target.value)} /></label></>}
        <label className="field">สาขาหลัก <span className="field-hint">ใช้เป็นค่าเริ่มต้นตอนลงกะ</span>
          <select id="fBranch" value={branch} onChange={(x) => setBranch(x.target.value)}><option value="">ไม่ระบุ</option>
            {ctx.branches.filter((b) => b.active).map((b) => <option key={b.id} value={b.id ?? ""}>{b.name}</option>)}</select></label>
        {!isNew && <label className="check-row"><input type="checkbox" id="fActive" checked={active} onChange={(x) => setActive(x.target.checked)} /> ยังทำงานอยู่ (เอาออก = ยกเลิกเครื่องและซ่อนจากตารางกะ)</label>}
        {err && <div className="notice bad" role="alert">{err}</div>}
      </form>
      <div className="dlg-actions"><button className="btn btn-quiet" onClick={onClose}>ยกเลิก</button><button className="btn" id="empSave" disabled={busy} onClick={() => void save()}>บันทึก</button></div>
    </Modal>
  );
}

function PinDialog({ e, pin, onClose }: { e: Employee; pin: string; onClose: () => void }) {
  return (
    <Modal onClose={onClose} label="PIN พนักงาน">
      <div className="dlg-body">
        <h2 style={{ fontSize: 20 }}>PIN ของ {empName(e)}</h2>
        <div className="pin-show" id="pinShow">{pin}</div>
        <ol className="steps" style={{ margin: 0, paddingLeft: 20, display: "grid", gap: 6 }}>
          <li>พนักงานเปิดลิงก์แอปในมือถือ<br /><span className="digits" style={{ wordBreak: "break-all" }}>{appUrl()}</span></li>
          <li>เพิ่มไปยังหน้าจอโฮม แล้วเปิดจากไอคอน</li>
          <li>ใส่ PIN นี้ (ใช้ได้ครั้งเดียว)</li>
        </ol>
        <p className="muted" style={{ fontSize: 14 }}>ระบบไม่เก็บ PIN ไว้ให้ดูซ้ำ ถ้าลืมให้กดออก PIN ใหม่ ถ้าเปลี่ยนเครื่องให้แจ้งเจ้าของเพื่อออก PIN ใหม่</p>
      </div>
      <div className="dlg-actions">
        <button className="btn btn-quiet" id="pinCopy" onClick={() => void copyText(`แอปเช็คอิน Yoguruto: ${appUrl()}\nPIN ของ ${e.nickname || e.name}: ${pin} (ใช้ได้ครั้งเดียว)`)}>คัดลอกข้อความ</button>
        <button className="btn" onClick={onClose}>เสร็จแล้ว</button>
      </div>
    </Modal>
  );
}
