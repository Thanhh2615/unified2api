import type { ReactNode } from "react";
import { X } from "lucide-react";
import { useFreeKitI18n } from "./i18n";

export interface BulkActionBarProps {
  selectedCount: number;
  onClear: () => void;
  children: ReactNode;
}

export function BulkActionBar({ selectedCount, onClear, children }: BulkActionBarProps) {
  const { t } = useFreeKitI18n();
  if (selectedCount <= 0) return null;

  return (
    <div
      role="region"
      aria-label={t("freekit.bulk.selectedCount", selectedCount)}
      className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--btn-blue-border)] bg-[var(--accent-soft)] px-3.5 py-2 text-xs"
    >
      <div className="flex items-center gap-2 min-w-0">
        <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-[var(--r-sm)] bg-[var(--accent)] px-1.5 font-mono text-[11px] font-semibold text-[var(--btn-accent-text)] tabular-nums">
          {selectedCount}
        </span>
        <span className="font-medium text-[var(--text-1)] truncate">
          {t("freekit.bulk.selectedCount", selectedCount)}
        </span>
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        {children}
        <button
          type="button"
          onClick={onClear}
          className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
        >
          <X className="h-3.5 w-3.5" strokeWidth={1.5} />
          <span>{t("freekit.bulk.clear")}</span>
        </button>
      </div>
    </div>
  );
}
