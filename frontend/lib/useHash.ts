import { useSyncExternalStore } from "react";
const sub = (f: () => void) => { window.addEventListener("hashchange", f); return () => window.removeEventListener("hashchange", f); };
export const useHash = () => useSyncExternalStore(sub, () => window.location.hash, () => "");
