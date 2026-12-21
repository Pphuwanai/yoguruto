/* Formatters. Everything is displayed in Asia/Bangkok regardless of the device time zone. */
export const TZ = "Asia/Bangkok";

const fmtHM = new Intl.DateTimeFormat("en-GB", { timeZone: TZ, hour: "2-digit", minute: "2-digit", hour12: false });
const fmtDayLong = new Intl.DateTimeFormat("th-TH", { timeZone: TZ, weekday: "long", day: "numeric", month: "long" });
const fmtDayShort = new Intl.DateTimeFormat("th-TH", { timeZone: TZ, weekday: "short", day: "numeric", month: "short" });
const fmtDM = new Intl.DateTimeFormat("th-TH", { timeZone: TZ, day: "numeric", month: "short" });
const fmtMonth = new Intl.DateTimeFormat("th-TH", { timeZone: TZ, month: "long", year: "numeric" });
const fmtYMD = new Intl.DateTimeFormat("en-CA", { timeZone: TZ, year: "numeric", month: "2-digit", day: "2-digit" });

const dateOf = (ymd: string) => new Date(String(ymd).slice(0, 10) + "T12:00:00+07:00");

/** ISO timestamp -> "HH:MM" in Bangkok time */
export const timeHM = (iso?: string | null) => (iso ? fmtHM.format(new Date(iso)) : "–");
/** "10:00:00" -> "10:00" */
export const hm = (t?: string | null) => (t ? String(t).slice(0, 5) : "–");
export const dayLong = (ymd: string) => fmtDayLong.format(dateOf(ymd));
export const dayShort = (ymd: string) => fmtDayShort.format(dateOf(ymd));
export const dm = (ymd: string) => fmtDM.format(dateOf(ymd));
export const monthName = (ymd: string) => fmtMonth.format(dateOf(ymd));
export const ymd = (d?: Date) => fmtYMD.format(d || new Date());
/** ISO timestamp -> "21 ธ.ค. 10:30" in Bangkok time */
export const dmTime = (iso: string) => `${dm(ymd(new Date(iso)))} ${timeHM(iso)}`;

export function addDays(day: string, n: number): string {
  const d = new Date(String(day).slice(0, 10) + "T00:00:00Z");
  d.setUTCDate(d.getUTCDate() + n);
  return d.toISOString().slice(0, 10);
}
export function addMonths(day: string, n: number): string {
  const [y, m] = String(day).slice(0, 7).split("-").map(Number);
  return new Date(Date.UTC(y, m - 1 + n, 1)).toISOString().slice(0, 10);
}
export function mondayOf(day: string): string {
  const d = new Date(String(day).slice(0, 10) + "T00:00:00Z");
  d.setUTCDate(d.getUTCDate() - ((d.getUTCDay() + 6) % 7));
  return d.toISOString().slice(0, 10);
}
/** minutes -> "8 ชม. 30 นาที" */
export function dur(min: number | string): string {
  const t = Math.max(0, Math.round(Number(min) || 0));
  const h = Math.floor(t / 60), m = t % 60;
  if (!h) return `${m} นาที`;
  return m ? `${h} ชม. ${m} นาที` : `${h} ชม.`;
}
export const hours = (min: number | string) => (Math.round(((Number(min) || 0) / 60) * 100) / 100).toFixed(2);
export const baht = (n: number | string | null | undefined) =>
  Number(n || 0).toLocaleString("th-TH", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
export function addMinutesHM(t: string, add: number): string {
  const [h, m] = t.split(":").map(Number);
  const v = Math.min(h * 60 + m + add, 23 * 60 + 59);
  return `${String(Math.floor(v / 60)).padStart(2, "0")}:${String(v % 60).padStart(2, "0")}`;
}
export function minutesBetween(a: string, b: string): number {
  const [ah, am] = a.split(":").map(Number), [bh, bm] = b.split(":").map(Number);
  return bh * 60 + bm - (ah * 60 + am);
}

export function b64uToBytes(s: string): Uint8Array<ArrayBuffer> {
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((s.length + 3) % 4));
  const out = new Uint8Array(new ArrayBuffer(bin.length));
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}
export function bytesToB64u(buf: ArrayBuffer): string {
  let s = "";
  new Uint8Array(buf).forEach((b) => (s += String.fromCharCode(b)));
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export const isIOS = () =>
  /iphone|ipad|ipod/i.test(navigator.userAgent) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
export const isStandalone = () =>
  window.matchMedia("(display-mode: standalone)").matches ||
  (window.navigator as Navigator & { standalone?: boolean }).standalone === true;

export const store = {
  get(k: string): string | null { try { return localStorage.getItem(k); } catch { return null; } },
  set(k: string, v: string) { try { localStorage.setItem(k, v); } catch { /* storage unavailable */ } },
  del(k: string) { try { localStorage.removeItem(k); } catch { /* ignore */ } },
};

/** CSV with UTF-8 BOM so Excel opens Thai text correctly */
export function toCSV(rows: (string | number | null | undefined)[][]): string {
  return "\uFEFF" + rows.map((r) => r.map((v) => {
    const s = v == null ? "" : String(v);
    return /[",\r\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  }).join(",")).join("\r\n");
}
export function downloadText(name: string, text: string) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([text], { type: "text/csv;charset=utf-8" }));
  a.download = name;
  document.body.appendChild(a);
  a.click();
  setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 1500);
}
export const num2 = (n: unknown) => (Math.round(Number(n || 0) * 100) / 100).toFixed(2);
