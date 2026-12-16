import type { ReactNode } from "react";

export type BadgeTone = "neutral" | "ok" | "warn" | "bad" | "accent" | "ink";

const TONE_CLASS: Record<BadgeTone, string> = {
  neutral: "bg-[var(--surface-2)] text-[var(--text-2)] border-[var(--border-2)]",
  ok: "bg-[var(--ok-bg)] text-[var(--ok-text)] border-[var(--ok-border)]",
  warn: "bg-[var(--warn-bg)] text-[var(--warn-text)] border-[var(--warn-border)]",
  bad: "bg-[var(--bad-bg)] text-[var(--bad-text)] border-[var(--bad-border)]",
  accent: "bg-[var(--accent-soft)] text-[var(--accent-text)] border-[var(--accent-border)]",
  ink: "bg-[var(--btn-primary-bg)] text-[var(--btn-primary-text)] border-[var(--btn-primary-border)]",
};

const DOT_CLASS: Partial<Record<BadgeTone, string>> = {
  ok: "bg-[var(--ok-dot)]",
  warn: "bg-[var(--warn-dot)]",
  bad: "bg-[var(--bad-dot)]",
  accent: "bg-[var(--accent-text)]",
};

export function Badge({
  tone = "neutral",
  dot,
  children,
  className = "",
}: {
  tone?: BadgeTone;
  dot?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const dotBg = DOT_CLASS[tone];
  const showDot = (dot ?? (tone === "ok" || tone === "warn" || tone === "bad")) && Boolean(dotBg);

  return (
    <span
      className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium leading-tight whitespace-nowrap tabular-nums ${TONE_CLASS[tone]} ${className}`}
    >
      {showDot && <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotBg}`} />}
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
    case "cooldown":
    case "rate_limited":
    case "stale":
      return "warn";
    case "error":
    case "auth_error":
    case "expired":
    case "bad":
    case "unavailable":
      return "bad";
    default:
      return "neutral";
  }
}
