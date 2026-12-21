/* Typed fetch client for the Go API. */
import { store } from "./fmt";

export const API_URL = (process.env.NEXT_PUBLIC_API_URL || "").replace(/\/+$/, "");
export const DEVICE_KEY = "yg_device_token";
export const OWNER_KEY = "yg_owner_token";

const SLOW_MS = 3000;
const TIMEOUT_MS = 75000;

export class ApiError extends Error {
  status: number;
  constructor(message: string, status = 0) { super(message); this.status = status; }
}
/** employee token rejected (already cleared from storage) */
export class DeviceRevokedError extends Error { constructor() { super("device_revoked"); } }
/** owner session rejected (already cleared from storage) */
export class UnauthorizedError extends Error { constructor() { super("unauthorized"); } }

/* ---- slow-request tracker (cold start of the free Render instance) ---- */
let slowCount = 0;
const slowListeners = new Set<() => void>();
const bumpSlow = (d: number) => { slowCount += d; slowListeners.forEach((f) => f()); };
export const slowStore = {
  subscribe(f: () => void) { slowListeners.add(f); return () => { slowListeners.delete(f); }; },
  get: () => slowCount > 0,
  getServer: () => false,
};

/* ---- revoke / unauthorized hooks (set by the app shells) ---- */
const hooks: { onRevoked?: () => void; onUnauthorized?: () => void } = {};
export function setAuthHooks(h: typeof hooks) { hooks.onRevoked = h.onRevoked; hooks.onUnauthorized = h.onUnauthorized; }

interface ReqOpts { method?: string; body?: unknown; token?: string | null }

async function raw(path: string, o: ReqOpts): Promise<{ status: number; data: unknown }> {
  if (!API_URL) throw new ApiError("ยังไม่ได้ตั้งค่าที่อยู่เซิร์ฟเวอร์ (NEXT_PUBLIC_API_URL)");
  const ctrl = new AbortController();
  const killer = setTimeout(() => ctrl.abort(), TIMEOUT_MS);
  let slow = false;
  const slowTimer = setTimeout(() => { slow = true; bumpSlow(1); }, SLOW_MS);
  try {
    const headers: Record<string, string> = {};
    if (o.body !== undefined) headers["Content-Type"] = "application/json";
    if (o.token) headers.Authorization = `Bearer ${o.token}`;
    const res = await fetch(API_URL + path, {
      method: o.method || "GET", headers, signal: ctrl.signal,
      body: o.body === undefined ? undefined : JSON.stringify(o.body),
    });
    let data: unknown = null;
    try { data = await res.json(); } catch { /* empty / non-JSON body */ }
    return { status: res.status, data };
  } catch (e) {
    if (e instanceof ApiError) throw e;
    if (ctrl.signal.aborted) throw new ApiError("เซิร์ฟเวอร์ไม่ตอบสนอง ลองใหม่อีกครั้ง");
    throw new ApiError("เชื่อมต่ออินเทอร์เน็ตไม่ได้ ลองใหม่อีกครั้ง");
  } finally {
    clearTimeout(killer);
    clearTimeout(slowTimer);
    if (slow) bumpSlow(-1);
  }
}

const qs = (p?: Record<string, string | number | null | undefined>) => {
  if (!p) return "";
  const e = Object.entries(p).filter(([, v]) => v != null && v !== "");
  return e.length ? "?" + e.map(([k, v]) => `${k}=${encodeURIComponent(String(v))}`).join("&") : "";
};

/* ---- public ---- */
export async function getVapidKey(): Promise<string | null> {
  const { status, data } = await raw("/api/vapid-public-key", {});
  if (status >= 400) throw new ApiError("เกิดข้อผิดพลาดในระบบ ลองใหม่อีกครั้ง", status);
  return (data as { key?: string | null } | null)?.key ?? null;
}

/* ---- employee: always {ok:true,...} | {ok:false,error} ---- */
export type EmpOk<T> = { ok: true } & T;
export async function emp<T = Record<string, never>>(
  path: string, o: { method?: string; body?: unknown; query?: Record<string, string | null | undefined>; auth?: boolean } = {},
): Promise<EmpOk<T>> {
  const token = o.auth === false ? null : store.get(DEVICE_KEY);
  const { status, data } = await raw("/api/employee" + path + qs(o.query), { method: o.method, body: o.body, token });
  const d = data as ({ ok?: boolean; error?: string } & Record<string, unknown>) | null;
  if (!d || typeof d !== "object") throw new ApiError("เกิดข้อผิดพลาดในระบบ ลองใหม่อีกครั้ง", status);
  if (d.ok === false) {
    if (d.error === "device_revoked") {
      store.del(DEVICE_KEY);
      hooks.onRevoked?.();
      throw new DeviceRevokedError();
    }
    const err = new ApiError(String(d.error || "เกิดข้อผิดพลาด"), status);
    (err as ApiError & { payload?: unknown }).payload = d;
    throw err;
  }
  return d as EmpOk<T>;
}
/** error payload (e.g. out_of_range with distance) carried by ApiError from emp() */
export const errPayload = <T,>(e: unknown): T | null => ((e as { payload?: T })?.payload ?? null);

/* ---- owner ---- */
export async function adm<T>(
  path: string, o: { method?: string; body?: unknown; query?: Record<string, string | number | null | undefined>; auth?: boolean } = {},
): Promise<T> {
  const token = o.auth === false ? null : store.get(OWNER_KEY);
  const { status, data } = await raw("/api/admin" + path + qs(o.query), { method: o.method, body: o.body, token });
  if (status === 401 && o.auth !== false) {
    store.del(OWNER_KEY);
    hooks.onUnauthorized?.();
    throw new UnauthorizedError();
  }
  if (status < 200 || status >= 300) {
    const msg = (data as { error?: string } | null)?.error;
    throw new ApiError(msg || (status === 429 ? "ลองผิดหลายครั้งเกินไป กรุณารอ 15 นาที" : "เกิดข้อผิดพลาดในระบบ ลองใหม่อีกครั้ง"), status);
  }
  return data as T;
}
export const admGet = <T,>(path: string, query?: Record<string, string | number | null | undefined>) => adm<T>(path, { query });
export const admPost = <T,>(path: string, body?: unknown) => adm<T>(path, { method: "POST", body: body ?? {} });
export const admPut = <T,>(path: string, body?: unknown) => adm<T>(path, { method: "PUT", body });
export const admDel = <T,>(path: string, query?: Record<string, string | number | null | undefined>) => adm<T>(path, { method: "DELETE", query });

export const errText = (e: unknown) => (e instanceof Error ? e.message : "เกิดข้อผิดพลาด");
