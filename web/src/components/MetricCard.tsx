import type { ReactNode } from "react";

export function MetricCard({
  label,
  value,
  sub,
  tone = "default",
  icon,
  title,
}: {
  label: string;
  value: string | number;
  sub?: string;
  tone?: "default" | "ok" | "warn" | "bad" | "accent";
  icon?: ReactNode;
  title?: string;
}) {
  const valueToneClass =
    tone === "ok"
      ? "text-[var(--ok)]"
      : tone === "warn"
        ? "text-[var(--warn)]"
        : tone === "bad"
          ? "text-[var(--bad)]"
          : tone === "accent"
            ? "text-[var(--accent-text)]"
            : "text-[var(--text-1)]";

  return (
    <div className="panel-surface flex flex-col justify-between gap-1 px-3 py-2.5" title={title}>
      <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-[var(--text-3)]">
        <span className="truncate">{label}</span>
        {icon && <span className="text-[var(--text-3)] shrink-0">{icon}</span>}
      </div>
      <div className={`text-[19px] font-semibold tracking-tight leading-tight tabular-nums ${valueToneClass}`}>
        {value}
      </div>
      {sub && <div className="text-[11px] text-[var(--text-2)] truncate tabular-nums">{sub}</div>}
    </div>
  );
}
