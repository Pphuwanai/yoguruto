"use client";
import { useEffect, useRef, useState, useSyncExternalStore, useCallback } from "react";
import { slowStore, UnauthorizedError, DeviceRevokedError, errText } from "./api";

/* ---------------- toast ---------------- */
let toastText = "";
let toastTimer: ReturnType<typeof setTimeout> | undefined;
const toastListeners = new Set<() => void>();
export function toast(text: string, ms = 3200) {
  toastText = text;
  toastListeners.forEach((f) => f());
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { toastText = ""; toastListeners.forEach((f) => f()); }, ms);
}
export function Toaster() {
  const t = useSyncExternalStore(
    (f) => { toastListeners.add(f); return () => { toastListeners.delete(f); }; }, () => toastText, () => "");
  return <div className={`toast${t ? "" : " hidden"}`} role="status" id="toast">{t}</div>;
}

/* ---------------- cold start notice ---------------- */
export function ColdStart() {
  const slow = useSyncExternalStore(slowStore.subscribe, slowStore.get, slowStore.getServer);
  if (!slow) return null;
  return <div className="notice cold" role="status" style={{ marginBottom: 14 }}>กำลังเชื่อมต่อเซิร์ฟเวอร์ อาจใช้เวลาสักครู่…</div>;
}

/* ---------------- modal (native <dialog>) ---------------- */
export function Modal({ onClose, children, label }: { onClose: () => void; children: React.ReactNode; label?: string }) {
  const ref = useRef<HTMLDialogElement>(null);
  const closeRef = useRef(onClose);
  useEffect(() => { closeRef.current = onClose; });
  useEffect(() => {
    const d = ref.current;
    if (d && !d.open) d.showModal();
    const first = d?.querySelector<HTMLElement>("input:not([type=hidden]):not([type=radio]):not([type=checkbox]), select, textarea");
    first?.focus();
  }, []);
  return (
    <dialog ref={ref} aria-label={label} onClose={() => closeRef.current()}
      onClick={(e) => { if (e.target === ref.current) ref.current?.close(); }}>
      {children}
    </dialog>
  );
}

/* ---------------- confirm ---------------- */
export type ConfirmFn = (text: React.ReactNode, okLabel: string, danger?: boolean) => Promise<boolean>;
export function useConfirm(): [ConfirmFn, React.ReactNode] {
  const [st, setSt] = useState<{ text: React.ReactNode; ok: string; danger?: boolean } | null>(null);
  const resolver = useRef<((v: boolean) => void) | null>(null);
  const confirm = useCallback<ConfirmFn>((text, ok, danger) => new Promise((res) => {
    resolver.current = res; setSt({ text, ok, danger });
  }), []);
  const finish = (v: boolean) => { resolver.current?.(v); resolver.current = null; setSt(null); };
  const node = st ? (
    <Modal onClose={() => finish(false)} label="ยืนยัน">
      <div className="dlg-body"><p>{st.text}</p></div>
      <div className="dlg-actions">
        <button className="btn btn-quiet" onClick={() => finish(false)}>ยกเลิก</button>
        <button className={`btn ${st.danger ? "btn-danger" : ""}`} id="cOk" onClick={() => finish(true)}>{st.ok}</button>
      </div>
    </Modal>) : null;
  return [confirm, node];
}

/* ---------------- async loader ---------------- */
export interface Loaded<T> { data: T | undefined; error: string | null; loading: boolean; reload: () => void; set: (d: T) => void }
/** Loads data for `key`; keeps old data while reloading the same key. UnauthorizedError/DeviceRevoked are handled by the shell. */
export function useLoad<T>(key: string, fn: () => Promise<T>): Loaded<T> {
  const [st, setSt] = useState<{ key: string; data?: T; error?: string }>({ key: "" });
  const [tick, setTick] = useState(0);
  const fnRef = useRef(fn);
  useEffect(() => { fnRef.current = fn; });
  useEffect(() => {
    let alive = true;
    fnRef.current().then(
      (data) => { if (alive) setSt({ key, data }); },
      (e) => { if (alive && !(e instanceof UnauthorizedError || e instanceof DeviceRevokedError)) setSt({ key, error: errText(e) }); },
    );
    return () => { alive = false; };
  }, [key, tick]);
  const cur = st.key === key;
  const reload = useCallback(() => setTick((t) => t + 1), []);
  return {
    data: cur ? st.data : undefined,
    error: cur ? st.error ?? null : null,
    loading: !cur || (st.data === undefined && st.error === undefined),
    reload,
    set: (d: T) => setSt({ key, data: d }),
  };
}

export function ErrorBox({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div className="notice bad err-row" role="alert">
      <span>{message}</span>
      {onRetry && <button className="btn btn-quiet btn-sm" onClick={onRetry}>ลองใหม่</button>}
    </div>
  );
}

/* ---------------- hanko stamp ---------------- */
export function Stamp({ label, time, date }: { label: string; time: string; date: string }) {
  return (
    <svg viewBox="0 0 220 220" role="img" aria-label={`${label} ${time}`}>
      <defs>
        <filter id="ink" x="-5%" y="-5%" width="110%" height="110%">
          <feTurbulence type="fractalNoise" baseFrequency=".9" numOctaves="2" seed="7" result="n" />
          <feDisplacementMap in="SourceGraphic" in2="n" scale="2.4" />
          <feComponentTransfer><feFuncA type="discrete" tableValues="0 1 1 1 1 1 1 .85 1" /></feComponentTransfer>
        </filter>
      </defs>
      <g filter="url(#ink)" fill="none" stroke="currentColor">
        <circle cx="110" cy="110" r="102" strokeWidth="7" />
        <circle cx="110" cy="110" r="88" strokeWidth="2" />
        <line x1="42" y1="82" x2="178" y2="82" strokeWidth="2" />
        <line x1="42" y1="146" x2="178" y2="146" strokeWidth="2" />
      </g>
      <g filter="url(#ink)" fill="currentColor" textAnchor="middle">
        <text x="110" y="70" fontFamily="Anuphan, sans-serif" fontWeight="700" fontSize="21">{label}</text>
        <text x="110" y="132" fontFamily="Chakra Petch, sans-serif" fontWeight="700" fontSize="50">{time}</text>
        <text x="110" y="173" fontFamily="Anuphan, sans-serif" fontWeight="600" fontSize="18">{date}</text>
      </g>
    </svg>
  );
}

export function SetupMissing() {
  return (
    <div className="notice warn" style={{ margin: "20vh auto 0", maxWidth: 460 }}>
      <b>ยังไม่ได้ตั้งค่าเซิร์ฟเวอร์</b><br />
      ตอนสร้างเว็บ (build) ต้องกำหนดค่า <code>NEXT_PUBLIC_API_URL</code> เป็นที่อยู่ของ API เช่น
      {" "}<code>https://yoguruto-api.onrender.com</code> (ดูตัวอย่างในไฟล์ <code>frontend/.env.example</code>) แล้ว build ใหม่
    </div>
  );
}
