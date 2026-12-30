"use client";
import { useCallback, useEffect, useState } from "react";
import "@/app/admin.css";
import { API_URL, OWNER_KEY, ApiError, UnauthorizedError, admGet, adm, errText, setAuthHooks } from "@/lib/api";
import { store } from "@/lib/fmt";
import type { AdminStatus, Branch, Employee, Settings } from "@/lib/types";
import { ColdStart, ErrorBox, SetupMissing, Toaster, useConfirm } from "@/lib/ui";
import { useHash } from "@/lib/useHash";
import { AdminCtx, type Ctx } from "./ctx";
import { ViewToday, ViewSchedule } from "./DayViews";
import { ViewApprove } from "./Approve";
import { ViewMonth } from "./Month";
import { ViewStaff } from "./Staff";
import { ViewSettings } from "./Settings";
import { ViewMessages } from "./Messages";

type Phase = "boot" | "login" | "app" | "fail";
const NAV: [string, string][] = [["today", "วันนี้"], ["schedule", "ตารางกะ"], ["approve", "อนุมัติ"], ["messages", "ข้อความ"], ["month", "สรุปเดือน"], ["staff", "พนักงาน"], ["settings", "ตั้งค่า"]];

interface Base { email: string; status: AdminStatus; settings: Settings; branches: Branch[]; employees: Employee[] }

export default function AdminApp() {
  const [phase, setPhase] = useState<Phase>("boot");
  const [base, setBase] = useState<Base | null>(null);
  const [loginMsg, setLoginMsg] = useState("");
  const [failMsg, setFailMsg] = useState("");
  const [nav, setNavState] = useState<Ctx["nav"]>({ day: null, week: null, month: null, openEmp: null });
  const [confirm, confirmNode] = useConfirm();
  const hash = useHash();

  const boot = useCallback(async () => {
    if (!store.get(OWNER_KEY)) { setPhase("login"); return; }
    setPhase("boot");
    try {
      const me = await admGet<{ email: string }>("/me");
      const [status, settings, branches, employees] = await Promise.all([
        admGet<AdminStatus>("/status"), admGet<Settings>("/settings"), admGet<Branch[]>("/branches"), admGet<Employee[]>("/employees"),
      ]);
      setBase({ email: me.email, status, settings, branches, employees });
      setPhase("app");
    } catch (e) {
      if (e instanceof UnauthorizedError) return;
      setFailMsg(errText(e)); setPhase("fail");
    }
  }, []);

  useEffect(() => {
    if (!API_URL) return;
    setAuthHooks({ onUnauthorized: () => { setBase(null); setLoginMsg("กรุณาเข้าสู่ระบบอีกครั้ง"); setPhase("login"); } });
    // eslint-disable-next-line react-hooks/set-state-in-effect
    void boot();
  }, [boot]);

  const refreshStatus = useCallback(async () => {
    const s = await admGet<AdminStatus>("/status");
    setBase((b) => (b ? { ...b, status: s } : b));
    return s;
  }, []);
  const loadBase = useCallback(async () => {
    const [settings, branches, employees] = await Promise.all([admGet<Settings>("/settings"), admGet<Branch[]>("/branches"), admGet<Employee[]>("/employees")]);
    setBase((b) => (b ? { ...b, settings, branches, employees } : b));
  }, []);
  const logout = useCallback(() => {
    void adm("/logout", { method: "POST", body: {} }).catch(() => { /* session may already be gone */ });
    store.del(OWNER_KEY); setBase(null); setLoginMsg(""); setPhase("login");
  }, []);

  if (!API_URL) return <main className="wrap"><SetupMissing /></main>;

  if (phase === "boot") {
    return <main className="wrap"><p className="muted" style={{ paddingTop: "20vh", textAlign: "center" }}>กำลังโหลด…</p>
      <div style={{ maxWidth: 460, margin: "16px auto" }}><ColdStart /></div><Toaster /></main>;
  }
  if (phase === "fail") {
    return <main className="wrap" style={{ maxWidth: 460, paddingTop: "15vh" }}><ColdStart /><ErrorMsg msg={failMsg} onRetry={() => void boot()} /><Toaster /></main>;
  }
  if (phase === "login" || !base) {
    return <><Login message={loginMsg} onDone={() => { setLoginMsg(""); void boot(); }} /><Toaster /></>;
  }

  const ctx: Ctx = {
    ...base, today: base.status.today, refreshStatus, loadBase, confirm, logout, nav,
    setEmployees: (employees) => setBase((b) => (b ? { ...b, employees } : b)),
    setNav: (p) => setNavState((n) => ({ ...n, ...p })),
  };
  const key = (hash || "#today").slice(1).split("?")[0];
  const pend = Number(base.status.pending_attendance) + Number(base.status.pending_requests);
  const unread = Number(base.status.unread_messages) || 0;

  return (
    <AdminCtx.Provider value={ctx}>
      <header className="bar" id="bar">
        <div className="bar-in">
          <div className="brand">Yoguruto<span>หลังร้าน</span></div>
          <nav className="nav" id="nav" aria-label="เมนูหลัก">
            {NAV.map(([k, label]) => (
              <a key={k} href={`#${k}`} aria-current={key === k || (k === "today" && !NAV.some(([x]) => x === key)) ? "page" : undefined}>
                {label}{k === "approve" && pend > 0 && <span className="badge" id="badge">{pend}</span>}
                {k === "messages" && unread > 0 && <span className="badge">{unread}</span>}
              </a>
            ))}
          </nav>
          <button className="out" id="logout" onClick={logout}>ออกจากระบบ</button>
        </div>
      </header>
      <main className="wrap" id="view">
        <ColdStart />
        {key === "schedule" ? <ViewSchedule /> : key === "approve" ? <ViewApprove /> : key === "messages" ? <ViewMessages /> : key === "month" ? <ViewMonth />
          : key === "staff" ? <ViewStaff /> : key === "settings" ? <ViewSettings /> : <ViewToday />}
      </main>
      {confirmNode}
      <Toaster />
    </AdminCtx.Provider>
  );
}

function ErrorMsg({ msg, onRetry }: { msg: string; onRetry: () => void }) { return <ErrorBox message={msg} onRetry={onRetry} />; }

function Login({ message, onDone }: { message: string; onDone: () => void }) {
  const [email, setEmail] = useState("");
  const [pw, setPw] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true); setErr("");
    try {
      const r = await adm<{ token: string }>("/login", { method: "POST", auth: false, body: { email: email.trim(), password: pw } });
      store.set(OWNER_KEY, r.token);
      onDone();
    } catch (e2) {
      setErr(e2 instanceof ApiError && e2.status === 401 ? (e2.message || "อีเมลหรือรหัสผ่านไม่ถูกต้อง") : errText(e2));
      setBusy(false);
    }
  };
  return (
    <form className="login" id="loginForm" onSubmit={submit}>
      <div className="brand" style={{ fontFamily: "var(--digits)", fontWeight: 700 }}>Yoguruto</div>
      <h1>เข้าสู่หลังร้าน</h1>
      <ColdStart />
      {(err || message) && <div className="notice bad" role="alert">{err || message}</div>}
      <label className="field">อีเมล<input type="email" id="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} /></label>
      <label className="field">รหัสผ่าน<input type="password" id="pw" autoComplete="current-password" required value={pw} onChange={(e) => setPw(e.target.value)} /></label>
      <button className="btn btn-block" id="loginBtn" disabled={busy}>{busy ? "กำลังเข้าสู่ระบบ…" : "เข้าสู่ระบบ"}</button>
      <p className="muted" style={{ fontSize: 14 }}>ลืมรหัสผ่าน: ติดต่อผู้ดูแลระบบเพื่อรีเซ็ตให้</p>
    </form>
  );
}
