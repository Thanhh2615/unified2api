export type SegmentedTone = "primary" | "secondary" | "ok" | "warn" | "bad" | "pending";

const FILL_CLASS: Record<SegmentedTone, string> = {
  primary: "bg-[var(--seg-primary)]",
  secondary: "bg-[var(--seg-secondary)]",
  ok: "bg-[var(--ok)]",
  warn: "bg-[var(--warn)]",
  bad: "bg-[var(--bad)]",
  pending: "bg-[var(--seg-secondary)]/60",
};

/**
 * Clean Editorial discrete segmented block meter: filled crisp 3px blocks paired
 * with dashed-outline empty slots. Replaces generic rounded-full progress bars.
 */
export function SegmentedMeter({
  value,
  max = 100,
  segments = 10,
  tone = "primary",
  size = "sm",
  ariaLabel,
  className = "",
}: {
  value: number;
  max?: number;
  segments?: number;
  tone?: SegmentedTone;
  size?: "xs" | "sm" | "md";
  ariaLabel?: string;
  className?: string;
}) {
  const safeMax = max > 0 ? max : 1;
  const ratio = Math.max(0, Math.min(1, Number.isFinite(value) ? value / safeMax : 0));
  const filledCount = ratio > 0 ? Math.max(1, Math.round(ratio * segments)) : 0;
  const heightClass = size === "md" ? "h-6" : size === "xs" ? "h-2" : "h-3";
  const gapClass = size === "md" ? "gap-1.5" : "gap-1";

  return (
    <div
      role="progressbar"
      aria-label={ariaLabel}
      aria-valuenow={Math.round(ratio * 100)}
      aria-valuemin={0}
      aria-valuemax={100}
      className={`grid w-full ${gapClass} ${className}`}
      style={{ gridTemplateColumns: `repeat(${segments}, minmax(0, 1fr))` }}
    >
      {Array.from({ length: segments }, (_, idx) => {
        const filled = idx < filledCount;
        return (
          <span
            key={idx}
            className={`block ${heightClass} rounded-[var(--r-cell)] transition-colors duration-150 ${
              filled
                ? FILL_CLASS[tone]
                : "border border-dashed border-[var(--border-dash)] bg-transparent"
            }`}
          />
        );
      })}
    </div>
  );
}
