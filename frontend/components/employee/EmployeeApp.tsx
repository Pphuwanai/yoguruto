"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import "@/app/employee.css";
import { API_URL, DEVICE_KEY, DeviceRevokedError, ApiError, emp, errText, setAuthHooks } from "@/lib/api";
import { store, isIOS, isStandalone } from "@/lib/fmt";
import type { Me } from "@/lib/types";
import { ColdStart, SetupMissing, Toaster, toast } from "@/lib/ui";
import Today from "./Today";
import { Shifts, MonthView, Forgot } from "./Views";
import { Messages } from "./Messages";

type Phase = "boot" | "gate" | "app" | "fail";
type Tab = "today" | "shifts" | "month" | "forgot" | "messages";
const TABS: [Tab, string][] = [["today", "วันนี้"], ["shifts", "ตารางกะ"], ["month", "สรุปเดือน"], ["forgot", "ลืมเช็คอิน"], ["messages", "ข้อความ"]];

export default function EmployeeApp() {
  const [phase, setPhase] = useState<Phase>("boot");
  const [me, setMe] = useState<Me | null>(null);
  const [now, setNow] = useState(0); // server-adjusted clock (ms)
  const [tab, setTab] = useState<Tab>("today");
  const [gateMsg, setGateMsg] = useState("");
  const [failMsg, setFailMsg] = useState("");
  const offset = useRef(0);

  const loadMe = useCallback(async (): Promise<Me> => {
    const r = await emp<Me>("/me");
    offset.current = new Date(r.now).getTime() - Date.now();
    setNow(Date.now() + offset.current);
    setMe(r);
    return r;
  }, []);

  const repliesSeen = useCallback(() => setMe((m) => (m && m.unseen_replies ? { ...m, unseen_replies: 0 } : m)), []);

  const start = useCallback(async () => {
    if (!store.get(DEVICE_KEY)) { setPhase("gate"); return; }
    setPhase("boot");
    try { await loadMe(); setPhase("app"); }
    catch (e) {
      if (e instanceof DeviceRevokedError) return; // handled by hook
      setFailMsg(errText(e)); setPhase("fail");
    }
  }, [loadMe]);

  useEffect(() => {
    if (!API_URL) return;
    setAuthHooks({
      onRevoked: () => { setMe(null); setGateMsg("เครื่องนี้ถูกยกเลิกแล้ว ขอ PIN ใหม่จากเจ้าของร้าน"); setPhase("gate"); },
    });
    if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(() => { /* push unavailable */ });
    // eslint-disable-next-line react-hooks/set-state-in-effect
    void start();
  }, [start]);

  // countdown tick + refresh when the app comes back to the foreground
  useEffect(() => {
    if (phase !== "app") return;
    const t = setInterval(() => setNow(Date.now() + offset.current), 30000);
    const vis = () => {
      if (document.visibilityState === "visible") loadMe().catch(() => { /* keep showing last data */ });
    };
    document.addEventListener("visibilitychange", vis);
    return () => { clearInterval(t); document.removeEventListener("visibilitychange", vis); };
  }, [phase, loadMe]);

  if (!API_URL) return <main className="app"><SetupMissing /></main>;

  if (phase === "boot") {
    return <main className="app"><p className="muted" style={{ paddingTop: "30vh", textAlign: "center" }}>กำลังโหลด…</p>
      <div style={{ marginTop: 16 }}><ColdStart /></div><Toaster /></main>;
  }
  if (phase === "fail") {
    return (
      <main className="app"><div className="gate"><div className="brand">Yoguruto</div>
        <ColdStart />
        <div className="notice bad" role="alert">{failMsg}</div>
        <button className="btn" onClick={() => void start()}>ลองใหม่</button></div><Toaster /></main>
    );
  }
  if (phase === "gate" || !me) {
    return (
      <main className="app" aria-live="polite">
        <Gate message={gateMsg} onDone={async (name) => { toast(`สวัสดี ${name} ผูกเครื่องเรียบร้อย`); setGateMsg(""); await start(); }} />
        <Toaster />
      </main>
    );
  }

  const pendingReq = (me.requests || []).some((r) => r.status === "pending");
  const name = me.employee.nickname || me.employee.name;
  const go = (t: Tab) => { setTab(t); window.scrollTo(0, 0); };
  return (
    <>
      <main className="app">
        <header className="top">
          <span className="brand">{me.settings.shop_name || "Yoguruto"}</span>
          <span className="top-right">
            <span className="who">{name}</span>
            <RefreshButton />
          </span>
        </header>
        <ColdStart />
        {tab === "today" && <Today me={me} now={now} reload={loadMe} />}
        {tab === "shifts" && <Shifts me={me} />}
        {tab === "month" && <MonthView me={me} />}
        {tab === "forgot" && <Forgot me={me} reload={loadMe} />}
        {tab === "messages" && <Messages onSeen={repliesSeen} />}
      </main>
      <nav className="tabs" role="tablist" aria-label="เมนู">
        {TABS.map(([k, label]) => (
          <button key={k} role="tab" aria-selected={tab === k} onClick={() => go(k)}>
            {label}{k === "forgot" && pendingReq && <span className="dot" aria-label="มีคำขอรออนุมัติ" />}
            {k === "messages" && me.unseen_replies > 0 && <span className="dot" aria-label="เจ้าของร้านตอบข้อความแล้ว" />}
          </button>
        ))}
      </nav>
      <Toaster />
    </>
  );
}

/* ------------------------------------------------------------------ refresh (installed app has no browser reload) */
function RefreshButton() {
  const [busy, setBusy] = useState(false);
  return (
    <button type="button" className="refresh-btn" aria-label="รีเฟรช" title="รีเฟรช" disabled={busy}
      onClick={() => { setBusy(true); window.location.reload(); }}>
      <svg className={busy ? "spin" : undefined} viewBox="0 0 24 24" width="19" height="19" fill="none" stroke="currentColor"
        strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M3 12a9 9 0 0 1 15.36-6.36L21 8" /><path d="M21 3v5h-5" />
        <path d="M21 12a9 9 0 0 1-15.36 6.36L3 16" /><path d="M3 21v-5h5" />
      </svg>
    </button>
  );
}

/* ------------------------------------------------------------------ PIN activation */
function Gate({ message, onDone }: { message: string; onDone: (name: string) => Promise<void> }) {
  const [env] = useState(() => ({ ios: isIOS(), standalone: isStandalone() }));
  const [pin, setPin] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const iosNeedsInstall = env.ios && !env.standalone;

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (busy) return;
    if (!/^\d{6}$/.test(pin)) { setErr("PIN ต้องเป็นตัวเลข 6 หลัก"); return; }
    setBusy(true); setErr("");
    try {
      const r = await emp<{ token: string; employee: { name: string; nickname: string | null } }>("/activate", {
        method: "POST", auth: false, body: { pin, user_agent: navigator.userAgent },
      });
      store.set(DEVICE_KEY, r.token);
      await onDone(r.employee.nickname || r.employee.name);
    } catch (e2) {
      setErr(e2 instanceof ApiError || e2 instanceof Error ? e2.message : "เกิดข้อผิดพลาด");
      setBusy(false);
    }
  };

  return (
    <div className="gate">
      <div className="brand">Yoguruto</div>
      <h1>ผูกเครื่องนี้กับร้าน</h1>
      <ColdStart />
      {message && <div className="notice warn">{message}</div>}
      {iosNeedsInstall ? (
        <div className="notice">
          <p style={{ marginBottom: 8 }}><b>iPhone ต้องเพิ่มแอปไว้ที่หน้าจอโฮมก่อน</b> ไม่อย่างนั้นแจ้งเตือนจะไม่เด้ง และเครื่องจะจำ PIN ไม่ได้</p>
          <ol className="steps">
            <li>แตะปุ่มแชร์ <svg className="share-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="M12 15V3m0 0L8 7m4-4 4 4" /><path d="M6 11H5a1 1 0 0 0-1 1v8a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-8a1 1 0 0 0-1-1h-1" /></svg> ด้านล่างของ Safari</li>
            <li>เลือก “เพิ่มไปยังหน้าจอโฮม” แล้วกด “เพิ่ม”</li>
            <li>ปิด Safari แล้วเปิดแอป Yoguruto จากไอคอนบนหน้าจอโฮม</li>
          </ol>
        </div>
      ) : (
        <>
          <p className="muted">ใส่ PIN 6 หลักที่ได้จากเจ้าของร้าน ใช้ได้ครั้งเดียว ครั้งต่อไปเปิดแอปแล้วเช็คอินได้เลย</p>
          <form className="stack" id="pinForm" autoComplete="off" onSubmit={submit}>
            <label className="field">PIN
              <input className="pin-input" id="pin" type="text" inputMode="numeric" pattern="[0-9]{6}" maxLength={6}
                autoComplete="one-time-code" required autoFocus value={pin} onChange={(e) => setPin(e.target.value.replace(/\D/g, "").slice(0, 6))} />
            </label>
            <button className="btn btn-block" type="submit" id="pinBtn" disabled={busy}>{busy ? "กำลังตรวจสอบ…" : "ผูกเครื่องนี้"}</button>
            {err && <div className="notice bad" role="alert">{err}</div>}
          </form>
          {!env.standalone && !env.ios && <p className="muted" style={{ fontSize: 14 }}>แนะนำ: กดเมนู ⋮ ของ Chrome แล้วเลือก “เพิ่มลงในหน้าจอหลัก” หรือ “ติดตั้งแอป” จะเปิดได้เร็วขึ้น</p>}
        </>
      )}
    </div>
  );
}
