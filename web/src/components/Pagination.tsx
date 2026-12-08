import { ChevronLeft, ChevronRight } from "lucide-react";

export type PaginationItem = number | "ellipsis";

export function buildPaginationItems(currentPage: number, totalPages: number): PaginationItem[] {
  const safeTotal = Math.max(1, totalPages);
  const safePage = Math.min(Math.max(1, currentPage), safeTotal);

  if (safeTotal <= 7) {
    return Array.from({ length: safeTotal }, (_, i) => i + 1);
  }
  if (safePage <= 4) {
    return [1, 2, 3, 4, 5, "ellipsis", safeTotal];
  }
  if (safePage >= safeTotal - 3) {
    return [1, "ellipsis", safeTotal - 4, safeTotal - 3, safeTotal - 2, safeTotal - 1, safeTotal];
  }
  return [1, "ellipsis", safePage - 1, safePage, safePage + 1, "ellipsis", safeTotal];
}

export interface PaginationProps {
  page: number;
  total: number;
  pageSize: number;
  onPageChange: (nextPage: number) => void;
  pageSizeOptions?: readonly number[];
  onPageSizeChange?: (nextPageSize: number) => void;
  labelInfo?: string;
  prevLabel: string;
  nextLabel: string;
  perPageLabel?: string;
}

export function Pagination({
  page,
  total,
  pageSize,
  onPageChange,
  pageSizeOptions,
  onPageSizeChange,
  labelInfo,
  prevLabel,
  nextLabel,
  perPageLabel,
}: PaginationProps) {
  const safeSize = Math.max(1, pageSize);
  const totalPages = Math.max(1, Math.ceil(Math.max(0, total) / safeSize));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const items = buildPaginationItems(safePage, totalPages);

  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="text-xs text-[var(--text-3)] tabular-nums">
        {labelInfo ?? ""}
      </div>

      <nav className="flex flex-wrap items-center gap-1" aria-label="Pagination">
        <button
          type="button"
          disabled={safePage <= 1}
          onClick={() => onPageChange(safePage - 1)}
          className="inline-flex h-8 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-45"
        >
          <ChevronLeft className="h-3.5 w-3.5" strokeWidth={1.75} />
          <span>{prevLabel}</span>
        </button>

        {items.map((item, idx) =>
          item === "ellipsis" ? (
            <span
              key={`ellipsis-${idx}`}
              className="px-1.5 text-xs text-[var(--text-3)] select-none"
            >
              …
            </span>
          ) : (
            <button
              key={item}
              type="button"
              aria-current={item === safePage ? "page" : undefined}
              onClick={() => onPageChange(item)}
              className={`inline-flex h-8 min-w-8 items-center justify-center rounded-[var(--r-md)] border px-2 text-xs font-medium tabular-nums transition-colors ${
                item === safePage
                  ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)] font-semibold"
                  : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {item}
            </button>
          ),
        )}

        <button
          type="button"
          disabled={safePage >= totalPages}
          onClick={() => onPageChange(safePage + 1)}
          className="inline-flex h-8 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-45"
        >
          <span>{nextLabel}</span>
          <ChevronRight className="h-3.5 w-3.5" strokeWidth={1.75} />
        </button>
      </nav>

      {pageSizeOptions && pageSizeOptions.length > 0 && onPageSizeChange ? (
        <label className="inline-flex items-center gap-2 text-xs text-[var(--text-3)]">
          {perPageLabel && <span>{perPageLabel}</span>}
          <select
            value={safeSize}
            onChange={(e) => onPageSizeChange(Number(e.target.value))}
            aria-label={perPageLabel ?? "Per page"}
            className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-xs font-medium text-[var(--text-1)] tabular-nums"
          >
            {pageSizeOptions.map((opt) => (
              <option key={opt} value={opt}>
                {opt}
              </option>
            ))}
          </select>
        </label>
      ) : null}
    </div>
  );
}
