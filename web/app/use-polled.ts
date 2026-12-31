"use client";

import { useEffect, useState } from "react";

export const REFRESH_MS = 2000;

// usePolled fetches url now and again every REFRESH_MS. data is null until
// the first answer. After a failed request it keeps the last answer and sets
// failed, until a request works again.
export function usePolled<T>(url: string): { data: T | null; failed: boolean } {
  const [data, setData] = useState<T | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let stopped = false;

    async function load() {
      try {
        const res = await fetch(url, { cache: "no-store" });
        if (!res.ok) throw new Error(`status ${res.status}`);
        const body: T = await res.json();
        if (stopped) return;
        setData(body);
        setFailed(false);
      } catch {
        // Keep showing the last answer; the next tick tries again.
        if (!stopped) setFailed(true);
      }
    }

    load();
    const timer = setInterval(load, REFRESH_MS);
    return () => {
      stopped = true;
      clearInterval(timer);
    };
  }, [url]);

  return { data, failed };
}
