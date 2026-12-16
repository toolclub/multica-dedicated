import type { StorageAdapter } from "../types/storage";

/** SSR-safe localStorage. Works in both Next.js (SSR) and Electron (always client). */
export const defaultStorage: StorageAdapter = {
  getItem: (k) =>
    typeof window !== "undefined" ? localStorage.getItem(k) : null,
  setItem: (k, v) => {
    if (typeof window !== "undefined") localStorage.setItem(k, v);
  },
  removeItem: (k) => {
    if (typeof window !== "undefined") localStorage.removeItem(k);
  },
  // seeyon: notify independently scoped workflow drafts about other tabs.
  subscribe: (listener) => {
    if (typeof window === "undefined") return () => {};
    const handle = (event: StorageEvent) => { if (event.storageArea === localStorage && event.key) listener(event.key); };
    window.addEventListener("storage", handle);
    return () => window.removeEventListener("storage", handle);
  },
  keys: () => {
    if (typeof window === "undefined") return [];
    return Array.from({ length: localStorage.length }, (_, index) => localStorage.key(index))
      .filter((key): key is string => key !== null);
  },
};
