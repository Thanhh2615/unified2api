import { useEffect, useState } from "react";

/**
 * Keep UI clocks synchronized on a steady interval and wake up immediately
 * after the next scheduled deadline (such as a quota reset timestamp).
 */
export function useNowMs(
  intervalMs = 30_000,
  nextEvent?: number | null | ((nowMs: number) => number | null),
): number {
  const [nowMs, setNowMs] = useState(() => Date.now());
  const nextEventAtMs = typeof nextEvent === "function" ? nextEvent(nowMs) : nextEvent;

  useEffect(() => {
    const sync = () => {
      if (typeof document === "undefined" || !document.hidden) {
        setNowMs(Date.now());
      }
    };

    const intervalTimer = globalThis.setInterval(sync, intervalMs);
    let eventTimer: ReturnType<typeof setTimeout> | undefined;
    if (typeof nextEventAtMs === "number" && Number.isFinite(nextEventAtMs)) {
      const delayMs = nextEventAtMs - Date.now();
      if (delayMs > -5_000 && delayMs <= 24 * 60 * 60 * 1000) {
        eventTimer = globalThis.setTimeout(sync, Math.max(50, delayMs + 50));
      }
    }

    const onVisibility = () => {
      if (typeof document !== "undefined" && !document.hidden) {
        setNowMs(Date.now());
      }
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibility);
    }

    return () => {
      globalThis.clearInterval(intervalTimer);
      if (eventTimer !== undefined) {
        globalThis.clearTimeout(eventTimer);
      }
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibility);
      }
    };
  }, [intervalMs, nextEventAtMs]);

  return nowMs;
}
