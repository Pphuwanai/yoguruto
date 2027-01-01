import type { LeaveKind } from "./types";

/** day-off kinds: [kind, full label, short label for grid cells] */
export const LEAVE_KINDS: [LeaveKind, string, string][] = [
  ["weekly", "หยุดประจำสัปดาห์", "หยุด"], ["sick", "ลาป่วย", "ป่วย"], ["vacation", "ลาพักร้อน", "พักร้อน"], ["other", "ลาอื่นๆ", "ลา"],
];
const kindOf = (k: string) => LEAVE_KINDS.find((x) => x[0] === k) || LEAVE_KINDS[0];
type L = { kind: LeaveKind; note: string | null };
/** "ลาป่วย", or the reason for "other" (e.g. "ลา: งานบวช") */
export const leaveLabel = (l: L) => (l.kind === "other" ? `ลา: ${l.note || ""}` : kindOf(l.kind)[1] + (l.note ? ` · ${l.note}` : ""));
export const leaveShort = (l: L) => kindOf(l.kind)[2];
