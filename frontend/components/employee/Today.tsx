"use client";
import { useRef, useState } from "react";
import { ApiError, DeviceRevokedError, emp, errPayload, errText, getVapidKey } from "@/lib/api";
import { b64uToBytes, bytesToB64u, dayLong, dm, dur, hm, isIOS, isStandalone, timeHM } from "@/lib/fmt";
import type { Me, MyLeave, OutOfRange, TeamShift } from "@/lib/types";
import { leaveLabel } from "@/lib/leave";
import { Stamp, toast } from "@/lib/ui";

interface Msg { kind: "bad" | "ok" | "warn"; node: React.ReactNode }

function getPosition(): Promise<GeolocationPosition> {
  return new Promise((resolve, reject) => {
    if (!("geolocation" in navigator)) return reject({ code: 0 });
    navigator.geolocation.getCurrentPosition(resolve, reject, { enableHighAccuracy: true, timeout: 20000, maximumAge: 0 });
  });
}

export default function Today({ me, now, reload }: { me: Me; now: number; reload: () => Promise<Me> }) {
  const [busy, setBusy] = useState(false);
  const [fresh, setFresh] = useState(false);
  const [msgs, setMsgs] = useState<Msg[]>([]);
  const inflight = useRef(false); // never double-submit a check-in
  const [pushOn, setPushOn] = useState(me.push_enabled);
  const shift = me.shift_today;
  const att = me.attendance_today;

  async function doCheckIn() {
    if (inflight.current) return;
    inflight.current = true;
    setBusy(true); setMsgs([]);
    const finish = () => { inflight.current = false; setBusy(false); };
    let pos: GeolocationPosition;
    try {
      pos = await getPosition();
    } catch (err) {
      finish();
      const code = (err as { code?: number })?.code;
      const how = code === 1
        ? (isIOS() ? "เปิดที่ การตั้งค่า > ความเป็นส่วนตัวและความปลอดภัย > บริการหาตำแหน่ง > เปิด และอนุญาตให้ Safari/เว็บไซต์ใช้ตำแหน่ง"
                   : "กดรูปแม่กุญแจข้างแถบที่อยู่ > สิทธิ์ > ตำแหน่ง > อนุญาต")
        : "เปิด GPS ของเครื่อง ออกไปใกล้หน้าร้านหรือที่โล่ง แล้วลองอีกครั้ง";
      setMsgs([{ kind: "bad", node: <><b>หาตำแหน่งไม่ได้</b><br />{how}</> }]);
      return;
    }
    const c = pos.coords;
    try {
      const r = await emp<{ status: string; branch_name: string }>("/check-in", {
        method: "POST", body: { lat: c.latitude, lng: c.longitude, accuracy: c.accuracy },
      });
      setFresh(true);
      await reload();
      finish();
      if (navigator.vibrate) navigator.vibrate(30);
      toast(r.status === "pending" ? "เช็คอินแล้ว รอเจ้าของอนุมัติ" : `เช็คอินแล้วที่ ${r.branch_name}`);
      setTimeout(() => setFresh(false), 400);
    } catch (err) {
      if (err instanceof DeviceRevokedError) { finish(); return; }
      const p = errPayload<OutOfRange>(err);
      if (err instanceof ApiError && p && p.error === "out_of_range") {
        finish();
        setMsgs([{ kind: "bad", node: <>
          {p.shift_branch
            ? <><b>กะวันนี้อยู่ที่ {p.branch_name}</b><br />ต้องเช็คอินที่สาขานี้เท่านั้น ตอนนี้ห่างจาก</>
            : <><b>อยู่นอกพื้นที่ร้าน</b><br />ตอนนี้ห่างจาก</>} {p.branch_name} ประมาณ {Number(p.distance_m).toLocaleString("th-TH")} ม. (ต้องไม่เกิน {p.radius_m} ม.)
          {c.accuracy > 60 && <><br />สัญญาณ GPS คลาดเคลื่อนประมาณ {Math.round(c.accuracy)} ม. ลองขยับใกล้ประตูหรือหน้าต่างแล้วกดใหม่</>}
          <br />ถ้าอยู่ที่ร้านจริงแต่เช็คอินไม่ได้ ให้ไปที่แท็บ “ลืมเช็คอิน” เพื่อส่งคำขอ</> }]);
        return;
      }
      // network/timeout: the server may have recorded it, so look before asking the user to retry
      if (err instanceof ApiError && err.status === 0) {
        try {
          const m = await reload();
          if (m.attendance_today) { finish(); toast("เช็คอินแล้ว"); return; }
        } catch { /* fall through */ }
      }
      finish();
      setMsgs([{ kind: "bad", node: <>{errText(err)}{err instanceof ApiError && err.status === 0 ? " กดปุ่มเช็คอินอีกครั้งเมื่อพร้อม" : ""}</> }]);
    }
  }

  /* ---------------- push ---------------- */
  async function enablePush() {
    let perm = Notification.permission;
    if (perm !== "granted") perm = await Notification.requestPermission(); // must come directly from the tap
    if (perm !== "granted") { toast("ยังไม่ได้อนุญาตแจ้งเตือน"); setPushOn(false); return; }
    try {
      const key = await getVapidKey();
      if (!key) throw new Error("เจ้าของร้านยังไม่ได้เปิดระบบแจ้งเตือน");
      const reg = await navigator.serviceWorker.ready;
      let sub = await reg.pushManager.getSubscription();
      if (sub) {
        const cur = sub.options?.applicationServerKey ? bytesToB64u(sub.options.applicationServerKey) : null;
        if (cur && cur !== key) { await sub.unsubscribe(); sub = null; }
      }
      if (!sub) sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: b64uToBytes(key) });
      const j = sub.toJSON();
      await emp("/push", { method: "POST", body: { endpoint: j.endpoint, p256dh: j.keys?.p256dh, auth: j.keys?.auth } });
      setPushOn(true);
      toast("เปิดแจ้งเตือนแล้ว");
    } catch (err) {
      if (!(err instanceof DeviceRevokedError)) toast(`เปิดแจ้งเตือนไม่สำเร็จ: ${errText(err)}`, 5000);
    }
  }
  async function testPush() {
    try { await emp("/push/test", { method: "POST" }); toast("ส่งแล้ว แจ้งเตือนจะเด้งภายใน 1–2 นาที", 4500); }
    catch (err) { if (!(err instanceof DeviceRevokedError)) toast(errText(err), 4500); }
  }

  /* ---------------- render ---------------- */
  let center: React.ReactNode, below: React.ReactNode = null;
  if (att) {
    const pending = att.status === "pending", rejected = att.status === "rejected";
    center = (
      <div className="stamp-wrap"><div className={`stamp ${pending || rejected ? "pending" : ""} ${fresh ? "fresh" : ""}`}>
        <Stamp label={rejected ? "ไม่อนุมัติ" : pending ? "รออนุมัติ" : "เข้างาน"} time={timeHM(att.check_in_at)} date={dm(me.today)} />
      </div></div>
    );
    if (!rejected) {
      const left = Math.round((new Date(att.expected_end).getTime() - now) / 60000);
      below = (
        <div className="leave">
          <div className="leave-label">{att.has_shift ? "เลิกงาน" : "เลิกงานโดยประมาณ"}</div>
          <div className="leave-time">{timeHM(att.expected_end)}</div>
          <div className="leave-left">{left > 0 ? `อีก ${dur(left)}` : "ถึงเวลาเลิกงานแล้ว"}</div>
          <div className="leave-chips">
            {att.has_shift && (att.late_min > 0 ? <span className="chip late">สาย {dur(att.late_min)}</span> : <span className="chip ok">ตรงเวลา</span>)}
            {pending && <span className="chip pending">รอเจ้าของอนุมัติ</span>}
            {att.source === "request" && <span className="chip">จากคำขอลืมเช็คอิน</span>}
          </div>
        </div>
      );
    } else {
      below = <div className="notice bad">เจ้าของไม่อนุมัติการเช็คอินวันนี้ ถ้าคิดว่าผิดพลาดให้คุยกับเจ้าของ</div>;
    }
  } else {
    let hint = "กดเมื่อถึงร้าน";
    if (shift) {
      const diff = Math.round((new Date(`${me.today}T${hm(shift.start_time)}:00+07:00`).getTime() - now) / 60000);
      hint = diff > 0 ? `อีก ${dur(diff)} เข้างาน` : diff === 0 ? "ถึงเวลาเข้างานแล้ว" : `เลยเวลาเข้างาน ${dur(-diff)}`;
    }
    center = (
      <button className="punch" id="punch" onClick={doCheckIn} disabled={busy}>
        {busy ? <><div className="spin" aria-hidden="true" /><span className="small">กำลังเช็คอิน…</span></>
              : <><span className="big">เช็คอิน</span><span className="small">{hint}</span></>}
      </button>
    );
  }

  return (
    <section>
      <h1 className="today-date">{dayLong(me.today)}</h1>
      <p className="today-shift">
        {shift ? <>กะวันนี้ <strong>{hm(shift.start_time)}–{hm(shift.end_time)}</strong>{shift.branch_name && <><br />{shift.branch_name}</>}</>
               : me.days?.[0]?.leave ? "วันนี้เป็นวันหยุดของคุณ ถ้าเจ้าของเรียกมาทำงาน เช็คอินได้ แล้วรอเจ้าของอนุมัติ"
               : "วันนี้ไม่มีกะ ถ้ามาทำงานเช็คอินได้ แล้วรอเจ้าของอนุมัติ"}
      </p>
      <div className="punch-area">{center}</div>
      {below}
      <div className="msg">{msgs.map((m, i) => <div key={i} className={`notice ${m.kind}`} role="alert">{m.node}</div>)}</div>
      <Team me={me} />
      <PushRow me={me} on={pushOn} onEnable={enablePush} onTest={testPush} />
    </section>
  );
}

/* ---------------- today and the next 2 days: my day off, or who works with me ---------------- */
const DAY_LABELS = ["วันนี้", "พรุ่งนี้", "มะรืนนี้"];
function Team({ me }: { me: Me }) {
  // the API sends team = null for days the employee does not work, leave = null for days not off
  const days = (me.days || [])
    .map((d, i) => ({ key: d.date, label: DAY_LABELS[i] || "", date: d.date, rows: d.team, leave: d.leave }))
    .filter((d) => d.rows || d.leave);
  if (days.length === 0) return null;
  return (
    <div className="team">
      {days.map((d) => d.leave
        ? <LeaveDay key={d.key} id={`leave-${d.key}`} label={d.label} date={d.date} l={d.leave} />
        : <TeamDay key={d.key} label={d.label} date={d.date} rows={d.rows!} />)}
    </div>
  );
}

function LeaveDay({ id, label, date, l }: { id: string; label: string; date: string; l: MyLeave }) {
  return (
    <div className="team-day" id={id}>
      <div className="team-head"><b>{label}</b> <span className="muted">{dm(date)}</span></div>
      <div className="leave-card"><span>วันหยุดของคุณ</span><span className="lc-what">{leaveLabel(l)}</span></div>
    </div>
  );
}

function TeamDay({ label, date, rows }: { label: string; date: string; rows: TeamShift[] }) {
  // group by branch only when the day has more than one branch
  const branches = [...new Set(rows.map((r) => r.branch_name || ""))];
  const groups = branches.length > 1 ? branches.map((b) => [b, rows.filter((r) => (r.branch_name || "") === b)] as const) : [["", rows] as const];
  return (
    <div className="team-day">
      <div className="team-head"><b>{label}</b> <span className="muted">{dm(date)}</span>
        {rows.length > 0 && <span className="muted"> · {rows.length} คน</span>}
        {branches.length === 1 && branches[0] && <span className="muted"> · {branches[0]}</span>}</div>
      {groups.map(([b, list]) => (
        <div key={b || "-"}>
          {branches.length > 1 && <div className="team-branch">{b || "ไม่ระบุสาขา"}</div>}
          <ul className="team-list">
            {list.map((r, i) => (
              <li key={i} className={r.me ? "is-me" : ""}>
                <span className="t-name">{r.name}{r.me && <span className="t-me">คุณ</span>}</span>
                <span className="t-time">{hm(r.start_time)}–{hm(r.end_time)}</span>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  );
}

function PushRow({ me, on, onEnable, onTest }: { me: Me; on: boolean; onEnable: () => void; onTest: () => void }) {
  const supported = "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
  if (!supported) {
    return <div className="push-row"><span className="muted">{isIOS() && !isStandalone()
      ? "เปิดแอปจากไอคอนบนหน้าจอโฮมเพื่อรับแจ้งเตือน" : "เครื่องนี้ไม่รองรับแจ้งเตือน"}</span></div>;
  }
  if (on && Notification.permission === "granted") {
    return <div className="push-row"><span>แจ้งเตือนเปิดอยู่ ก่อนเข้าและก่อนเลิกงาน {me.settings.notify_before_minutes} นาที</span>
      <button className="btn btn-quiet btn-sm" id="pushTest" onClick={onTest}>ทดสอบ</button></div>;
  }
  if (Notification.permission === "denied") {
    return <div className="push-row"><span className="muted">แจ้งเตือนถูกปิดไว้ เปิดได้ที่การตั้งค่าของเครื่อง &gt; การแจ้งเตือน</span></div>;
  }
  return <div className="push-row"><span>รับแจ้งเตือนก่อนเข้างานและก่อนเลิกงาน</span>
    <button className="btn btn-sm" id="pushOn" onClick={onEnable}>เปิดแจ้งเตือน</button></div>;
}
