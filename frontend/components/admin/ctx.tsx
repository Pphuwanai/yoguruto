"use client";
import { createContext, useCallback, useContext, useState } from "react";
import { UnauthorizedError, errText } from "@/lib/api";
import type { AdminStatus, Branch, Employee, Settings } from "@/lib/types";
import { toast, type ConfirmFn } from "@/lib/ui";

export interface Ctx {
  email: string;
  status: AdminStatus;
  settings: Settings;
  branches: Branch[];
  employees: Employee[];
  today: string;
  refreshStatus: () => Promise<AdminStatus>;
  loadBase: () => Promise<void>;
  setEmployees: (e: Employee[]) => void;
  confirm: ConfirmFn;
  nav: { day: string | null; week: string | null; month: string | null; openEmp: number | null };
  setNav: (p: Partial<Ctx["nav"]>) => void;
  logout: () => void;
}
export const AdminCtx = createContext<Ctx | null>(null);
export const useAdmin = () => {
  const c = useContext(AdminCtx);
  if (!c) throw new Error("AdminCtx missing");
  return c;
};

export const empName = (e?: { name: string; nickname?: string | null } | null) => (e ? (e.nickname ? `${e.name} (${e.nickname})` : e.name) : "");
export const TYPE: Record<string, string> = { part_time: "Part-time", full_time: "ประจำ" };

/** Runs an async action, disables buttons while busy, toasts errors. Resolves to undefined on failure. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const run = useCallback(async <T,>(fn: () => Promise<T>): Promise<T | undefined> => {
    setBusy(true);
    try { return await fn(); }
    catch (e) { if (!(e instanceof UnauthorizedError)) toast(errText(e), 5000); return undefined; }
    finally { setBusy(false); }
  }, []);
  return { busy, run };
}

export { LEAVE_KINDS, leaveLabel, leaveShort } from "@/lib/leave";
