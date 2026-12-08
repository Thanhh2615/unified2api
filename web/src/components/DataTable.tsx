import type { ReactNode } from "react";

export interface ColumnDef<T> {
  key: string;
  header: ReactNode;
  align?: "left" | "right";
  className?: string;
  render: (row: T, index: number) => ReactNode;
}

export function DataTable<T>({
  rows,
  columns,
  rowKey,
  emptyText = "—",
  onRowClick,
  rowClassName,
  maxHeightClass,
  fillHeight = false,
}: {
  rows: readonly T[];
  columns: readonly ColumnDef<T>[];
  rowKey: (row: T, index: number) => string | number;
  emptyText?: string;
  onRowClick?: (row: T) => void;
  rowClassName?: (row: T, index: number) => string;
  maxHeightClass?: string;
  fillHeight?: boolean;
}) {
  const isScrollContainer = fillHeight || Boolean(maxHeightClass);
  const wrapperClass = fillHeight
    ? `flex-1 min-h-0 overflow-auto ${maxHeightClass ?? ""}`.trim()
    : maxHeightClass
      ? `overflow-auto ${maxHeightClass}`
      : "overflow-x-auto";

  return (
    <div className={wrapperClass}>
      <table className="w-full border-collapse text-left text-xs">
        <thead className={isScrollContainer ? "sticky top-0 z-10 bg-[var(--surface-2)]" : undefined}>
          <tr className="border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-3)]">
            {columns.map((col) => (
              <th
                key={col.key}
                className={`px-2.5 py-1.5 font-medium whitespace-nowrap ${
                  col.align === "right" ? "text-right" : "text-left"
                } ${col.className ?? ""}`}
              >
                {col.header}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="divide-y divide-[var(--border-1)]">
          {rows.length === 0 ? (
            <tr>
              <td colSpan={columns.length} className="px-2.5 py-4 text-center text-xs text-[var(--text-3)]">
                {emptyText}
              </td>
            </tr>
          ) : (
            rows.map((row, index) => {
              const extraClass = rowClassName ? rowClassName(row, index) : "";
              return (
                <tr
                  key={rowKey(row, index)}
                  onClick={onRowClick ? () => onRowClick(row) : undefined}
                  className={`${
                    onRowClick ? "cursor-pointer" : ""
                  } hover:bg-[var(--surface-2)] transition-colors duration-150 ${extraClass}`}
                >
                  {columns.map((col) => (
                    <td
                      key={col.key}
                      className={`px-2.5 py-1.5 align-middle ${
                        col.align === "right" ? "text-right tabular-nums" : "text-left"
                      } ${col.className ?? ""}`}
                    >
                      {col.render(row, index)}
                    </td>
                  ))}
                </tr>
              );
            })
          )}
        </tbody>
      </table>
    </div>
  );
}
