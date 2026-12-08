import type { ReactNode } from "react";

export type BadgeTone = "neutral" | "ok" | "warn" | "bad" | "accent";

const TONE_CLASS: Record<BadgeTone, string> = {
  neutral: "bg-[var(--bg-subtle)] text-[var(--text-2)] border-[var(--border-1)]",
  ok: "bg-[var(--ok-bg)] text-[var(--ok)] border-transparent",
  warn: "bg-[var(--warn-bg)] text-[var(--warn)] border-transparent",
  bad: "bg-[var(--bad-bg)] text-[var(--bad)] border-transparent",
  accent: "bg-[var(--accent-soft)] text-[var(--accent-text)] border-[var(--accent-border)]",
};

export function Badge({
  tone = "neutral",
  children,
  className = "",
}: {
  tone?: BadgeTone;
  children: ReactNode;
  className?: string;
}) {
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-[var(--r-sm)] border px-2 py-0.5 text-xs font-medium leading-tight whitespace-nowrap ${TONE_CLASS[tone]} ${className}`}
    >
      {children}
    </span>
  );
}

export function statusTone(status: string): BadgeTone {
  switch (status) {
    case "ok":
    case "active":
    case "healthy":
    case "available":
      return "ok";
    case "degraded":
    case "pending":
    case "cooling":
    case "stale":
      return "warn";
    case "error":
    case "expired":
    case "bad":
    case "unavailable":
      return "bad";
    default:
      return "neutral";
  }
}
