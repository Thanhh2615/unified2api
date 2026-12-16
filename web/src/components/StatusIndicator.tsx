import type { ReactNode } from "react";

export type StatusTone = "ok" | "warn" | "bad" | "neutral" | "ink";

const BAR_BG: Record<StatusTone, string> = {
  ok: "bg-[var(--ok-dot)]",
  warn: "bg-[var(--warn-dot)]",
  bad: "bg-[var(--bad-dot)]",
  neutral: "bg-[var(--border-2)]",
  ink: "bg-[var(--accent-text)]",
};

const TAG_CLASS: Record<StatusTone, string> = {
  ok: "bg-[var(--ok-bg)] text-[var(--ok-text)] border-[var(--ok-border)]",
  warn: "bg-[var(--warn-bg)] text-[var(--warn-text)] border-[var(--warn-border)]",
  bad: "bg-[var(--bad-bg)] text-[var(--bad-text)] border-[var(--bad-border)]",
  neutral: "bg-[var(--surface-2)] text-[var(--text-2)] border-[var(--border-2)]",
  ink: "bg-[var(--btn-blue-bg)] text-[var(--btn-blue-text)] border-[var(--btn-blue-border)]",
};

/**
 * Crisp 3px vertical architectural status tick — replaces circular status dots
 * across nav items, cards, toolbars, and popovers.
 */
export function StatusBar({
  tone = "neutral",
  size = "sm",
  className = "",
}: {
  tone?: StatusTone;
  size?: "xs" | "sm" | "md" | "lg";
  className?: string;
}) {
  const heightClass =
    size === "xs"
      ? "h-2.5 w-[2.5px]"
      : size === "md"
        ? "h-5 w-[3px]"
        : size === "lg"
          ? "h-8 w-[3px]"
          : "h-3.5 w-[3px]";

  return (
    <span
      aria-hidden="true"
      className={`inline-block shrink-0 rounded-[2px] ${heightClass} ${BAR_BG[tone]} ${className}`}
    />
  );
}

/**
 * Sharp 4px monospace status tag (READY, COOLING, ERROR, OFF, LIVE, PAIRED).
 */
export function StatusTag({
  tone = "neutral",
  children,
  className = "",
}: {
  tone?: StatusTone;
  children: ReactNode;
  className?: string;
}) {
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-[var(--r-sm)] border px-1.5 py-0.5 font-mono text-[10.5px] font-medium leading-none tracking-[0.02em] whitespace-nowrap tabular-nums ${TAG_CLASS[tone]} ${className}`}
    >
      {children}
    </span>
  );
}

/**
 * Compact 3- or 4-cell vertical capacity micro-bar replacing circular green dots
 * in sidebar rows and provider quick-jump lists.
 */
export function MiniHealthCells({
  active,
  total,
  tone = "ok",
  cells = 3,
  title,
}: {
  active: number;
  total: number;
  tone?: Exclude<StatusTone, "ink">;
  cells?: number;
  title?: string;
}) {
  const ratio = total > 0 ? Math.max(0, Math.min(1, active / total)) : 0;
  const filled = total > 0 && active > 0 ? Math.max(1, Math.round(ratio * cells)) : 0;
  const fillClass = BAR_BG[tone];

  return (
    <span
      className="inline-flex shrink-0 items-center gap-0.5"
      title={title}
      aria-hidden="true"
    >
      {Array.from({ length: cells }, (_, idx) => (
        <span
          key={idx}
          className={`inline-block h-2.5 w-1 rounded-[2px] ${
            idx < filled
              ? fillClass
              : "border border-dashed border-[var(--border-dash)] bg-transparent"
          }`}
        />
      ))}
    </span>
  );
}
