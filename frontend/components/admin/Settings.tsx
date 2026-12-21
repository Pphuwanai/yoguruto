"use client";
import { useEffect, useState } from "react";
import { admPost, admPut } from "@/lib/api";
import { dmTime, timeHM } from "@/lib/fmt";
import type { Branch } from "@/lib/types";
import { toast } from "@/lib/ui";
import { useAction, useAdmin } from "./ctx";
import { SystemBanner } from "./DayViews";

export function ViewSettings() {
  const ctx = useAdmin();
  const { settings: st, status: ss, email } = ctx;
  const { loadBase, refreshStatus } = ctx;
  // refresh once on entry so the form reflects the latest server values
  useEffect(() => {
    Promise.all([loadBase(), refreshStatus()]).catch(() => { /* errors surface on actions */ });
  }, [loadBase, refreshStatus]);
  const cronOk = ss.last_cron_at && new Date(ss.now).getTime() - new Date(ss.last_cron_at).getTime() < 5 * 60000;
  // rebuild the form when the server values change
  const formKey = JSON.stringify(st);

  return (
    <>
      <SystemBanner />
      <div className="page-head"><h1>ตั้งค่า</h1></div>
      <h2 className="sec">กติกาเวลาและเงิน</h2>
      <RulesForm key={formKey} />

      <h2 className="sec">สาขา</h2>
      <BranchList />

      <h2 className="sec">เปลี่ยนรหัสผ่าน</h2>
      <PasswordForm />

      <h2 className="sec">สถานะระบบ</h2>
      <dl className="kv">
        <dt>ตัวตั้งเวลา (ทุก 1 นาที)</dt><dd>{cronOk ? <><span className="chip ok">ทำงานปกติ</span> ล่าสุด {timeHM(ss.last_cron_at!)}</>
          : <><span className="chip bad">ไม่ทำงาน</span> ตรวจว่าเปิด Cron และ pg_net ใน Supabase แล้ว จากนั้นรีสตาร์ตบริการบน Render (ระบบสร้างตัวตั้งเวลาให้เองตอนเริ่ม) และ API ตอบ /healthz ได้</>}</dd>
        <dt>ส่งแจ้งเตือนล่าสุด</dt><dd>{ss.last_push_at ? `${dmTime(ss.last_push_at)} · ${ss.last_push_result || ""}` : "ยังไม่เคยส่ง"}</dd>
        <dt>คีย์แจ้งเตือน</dt><dd>{ss.has_vapid ? <span className="chip ok">พร้อม</span> : <><span className="chip bad">ยังไม่มี</span> เซิร์ฟเวอร์ยังไม่ได้สร้างคีย์ ลองรีสตาร์ต API</>}</dd>
        <dt>ที่อยู่ API</dt><dd style={{ wordBreak: "break-all" }}>{ss.api_url || "ยังไม่ได้ตั้งค่า"}</dd>
        <dt>ลิงก์แอปพนักงาน</dt><dd style={{ wordBreak: "break-all" }}>{`${location.origin}/`}</dd>
        <dt>บัญชีเจ้าของ</dt><dd>{email}</dd>
      </dl>
    </>
  );
}

function RulesForm() {
  const ctx = useAdmin();
  const st = ctx.settings;
  const [v, setV] = useState({
    shop: st.shop_name, grace: String(st.grace_minutes), notify: String(st.notify_before_minutes), std: String(st.standard_minutes / 60),
    brk: String(st.break_minutes), brkMin: String(st.break_min_shift_minutes / 60), ot: String(st.ot_multiplier),
    ftDays: String(st.ft_days_per_month), ftHours: String(st.ft_hours_per_day),
  });
  const set = (k: keyof typeof v) => (e: React.ChangeEvent<HTMLInputElement>) => setV((o) => ({ ...o, [k]: e.target.value }));
  const { busy, run } = useAction();
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const n = (s: string) => Number(s);
    const r = await run(async () => {
      await admPut("/settings", {
        shop_name: v.shop, grace_minutes: n(v.grace), notify_before_minutes: n(v.notify),
        standard_minutes: Math.round(n(v.std) * 60), break_minutes: n(v.brk), break_min_shift_minutes: Math.round(n(v.brkMin) * 60),
        ot_multiplier: n(v.ot), ft_days_per_month: n(v.ftDays), ft_hours_per_day: n(v.ftHours),
      });
      await ctx.loadBase();
      return true;
    });
    if (r) toast("บันทึกกติกาแล้ว");
  };
  return (
    <form className="form-grid" id="setForm" onSubmit={submit}>
      <label className="field">ชื่อร้าน<input type="text" id="sShop" value={v.shop} onChange={set("shop")} maxLength={40} /></label>
      <label className="field">ผ่อนผันมาสาย (นาที)<span className="field-hint">สายไม่เกินนี้ไม่นับ เกินนับเต็ม</span><input type="number" id="sGrace" min="0" max="120" value={v.grace} onChange={set("grace")} /></label>
      <label className="field">แจ้งเตือนก่อน (นาที)<span className="field-hint">ก่อนเข้างาน และก่อนเลิกงาน</span><input type="number" id="sNotify" min="5" max="180" value={v.notify} onChange={set("notify")} /></label>
      <label className="field">กะปกติ (ชั่วโมง รวมพัก)<span className="field-hint">ส่วนที่เกินนี้นับเป็น OT</span><input type="number" id="sStd" min="1" max="24" step="0.5" value={v.std} onChange={set("std")} /></label>
      <label className="field">พักไม่จ่ายเงิน (นาที)<input type="number" id="sBreak" min="0" max="240" value={v.brk} onChange={set("brk")} /></label>
      <label className="field">หักพักเมื่อกะยาวตั้งแต่ (ชั่วโมง)<input type="number" id="sBreakMin" min="0" max="24" step="0.5" value={v.brkMin} onChange={set("brkMin")} /></label>
      <label className="field">OT กี่เท่าของค่าแรงต่อชั่วโมง<input type="number" id="sOt" min="1" max="5" step="0.1" value={v.ot} onChange={set("ot")} /></label>
      <label className="field">พนักงานประจำ: วันต่อเดือน<span className="field-hint">ใช้หาค่าแรงต่อชั่วโมงสำหรับ OT</span><input type="number" id="sFtDays" min="1" max="31" step="1" value={v.ftDays} onChange={set("ftDays")} /></label>
      <label className="field">พนักงานประจำ: ชั่วโมงต่อวัน<input type="number" id="sFtHours" min="1" max="24" step="0.5" value={v.ftHours} onChange={set("ftHours")} /></label>
      <div className="full"><button className="btn" id="setSave" type="submit" disabled={busy}>บันทึกกติกา</button></div>
    </form>
  );
}

let tmpId = 0;
function BranchList() {
  const ctx = useAdmin();
  const [extra, setExtra] = useState<number[]>([]);
  return (
    <>
      <div className="list-card" id="branches">
        {ctx.branches.map((b) => <BranchItem key={`b${b.id}`} b={b} onSaved={() => { /* list refreshed by loadBase */ }} />)}
        {extra.map((k) => <BranchItem key={`n${k}`} b={{ id: null, name: "", lat: "", lng: "", radius_m: 150, active: true }}
          onSaved={() => setExtra((x) => x.filter((y) => y !== k))} />)}
      </div>
      <p style={{ marginTop: 10 }}><button className="btn btn-quiet btn-sm" id="addBranch" onClick={() => setExtra((x) => [...x, ++tmpId])}>เพิ่มสาขา</button></p>
    </>
  );
}

function BranchItem({ b, onSaved }: { b: Branch; onSaved: () => void }) {
  const ctx = useAdmin();
  const [id, setId] = useState<number | null>(b.id);
  const [name, setName] = useState(b.name);
  const [lat, setLat] = useState(String(b.lat ?? ""));
  const [lng, setLng] = useState(String(b.lng ?? ""));
  const [rad, setRad] = useState(String(b.radius_m));
  const [active, setActive] = useState(b.active);
  const [locating, setLocating] = useState(false);
  const { busy, run } = useAction();

  const here = () => {
    if (!("geolocation" in navigator)) { toast("เบราว์เซอร์นี้หาตำแหน่งไม่ได้"); return; }
    setLocating(true);
    navigator.geolocation.getCurrentPosition((p) => {
      setLat(p.coords.latitude.toFixed(7)); setLng(p.coords.longitude.toFixed(7)); setLocating(false);
      toast(`ได้ตำแหน่งแล้ว (คลาดเคลื่อน ~${Math.round(p.coords.accuracy)} ม.) กดบันทึกสาขา`);
    }, () => { setLocating(false); toast("หาตำแหน่งไม่ได้ ตรวจสิทธิ์ตำแหน่งของเบราว์เซอร์"); },
    { enableHighAccuracy: true, timeout: 20000, maximumAge: 0 });
  };
  const save = async () => {
    const r = await run(async () => {
      const out = await admPost<{ id: number }>("/branches", {
        id, name, lat: lat === "" ? null : Number(lat), lng: lng === "" ? null : Number(lng), radius_m: Number(rad || 150), active,
      });
      await ctx.loadBase();
      return out;
    });
    if (r) { setId(r.id); toast("บันทึกสาขาแล้ว"); if (b.id == null) onSaved(); }
  };
  return (
    <div className="item" data-branch={id ?? ""}>
      <div className="item-form">
        <label className="field grow">ชื่อสาขา<input type="text" className="bName" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} /></label>
        <label className="field">ละติจูด<input type="number" className="bLat" step="any" value={lat} onChange={(e) => setLat(e.target.value)} /></label>
        <label className="field">ลองจิจูด<input type="number" className="bLng" step="any" value={lng} onChange={(e) => setLng(e.target.value)} /></label>
        <label className="field">รัศมี (ม.)<input type="number" className="bRad" min="30" max="2000" value={rad} onChange={(e) => setRad(e.target.value)} /></label>
      </div>
      <div className="tools">
        <label className="check-row" style={{ marginRight: 8 }}><input type="checkbox" className="bActive" checked={active} onChange={(e) => setActive(e.target.checked)} /> เปิดใช้</label>
        <button className="btn btn-quiet btn-sm bHere" type="button" disabled={locating} onClick={here}>{locating ? "กำลังหาตำแหน่ง…" : "ใช้ตำแหน่งที่ฉันยืนอยู่"}</button>
        {lat !== "" && lng !== "" && <a className="btn btn-quiet btn-sm" target="_blank" rel="noopener" href={`https://www.google.com/maps?q=${lat},${lng}`}>ดูบนแผนที่</a>}
        <button className="btn btn-sm bSave" type="button" disabled={busy} onClick={() => void save()}>บันทึกสาขา</button>
      </div>
    </div>
  );
}

function PasswordForm() {
  const [cur, setCur] = useState("");
  const [nw, setNw] = useState("");
  const [cf, setCf] = useState("");
  const [err, setErr] = useState("");
  const { busy, run } = useAction();
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (nw.length < 8) { setErr("รหัสผ่านใหม่ต้องมีอย่างน้อย 8 ตัวอักษร"); return; }
    if (nw !== cf) { setErr("รหัสผ่านใหม่ทั้งสองช่องไม่ตรงกัน"); return; }
    setErr("");
    const r = await run(async () => { await admPost("/password", { current: cur, new: nw }); return true; });
    if (r) { toast("เปลี่ยนรหัสผ่านแล้ว"); setCur(""); setNw(""); setCf(""); }
  };
  return (
    <form className="form-grid" id="pwForm" onSubmit={submit}>
      <label className="field">รหัสผ่านปัจจุบัน<input type="password" id="pwCur" autoComplete="current-password" value={cur} onChange={(e) => setCur(e.target.value)} required /></label>
      <label className="field">รหัสผ่านใหม่<span className="field-hint">อย่างน้อย 8 ตัวอักษร</span><input type="password" id="pwNew" autoComplete="new-password" minLength={8} value={nw} onChange={(e) => setNw(e.target.value)} required /></label>
      <label className="field">ยืนยันรหัสผ่านใหม่<input type="password" id="pwCf" autoComplete="new-password" minLength={8} value={cf} onChange={(e) => setCf(e.target.value)} required /></label>
      {err && <div className="notice bad full" role="alert">{err}</div>}
      <div className="full"><button className="btn" id="pwSave" type="submit" disabled={busy}>เปลี่ยนรหัสผ่าน</button></div>
    </form>
  );
}
