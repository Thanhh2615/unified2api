import { useMemo, useState, type MouseEvent } from "react";

export interface BarDatum {
  label: string;
  value: number;
  secondary?: number;
  hint?: string;
}

function formatAxisTick(value: number): string {
  if (!Number.isFinite(value) || value === 0) return "0";
  const abs = Math.abs(value);
  if (abs >= 1_000_000) return `${(value / 1_000_000).toFixed(1)}M`;
  if (abs >= 1_000) return `${(value / 1_000).toFixed(abs >= 10_000 ? 0 : 1)}K`;
  return String(Math.round(value));
}

export function BarChart({
  data,
  height = 140,
  emptyText = "—",
}: {
  data: readonly BarDatum[];
  height?: number;
  emptyText?: string;
}) {
  const [hoveredIdx, setHoveredIdx] = useState<number | null>(null);
  const width = 600;
  const svgH = Math.max(80, height);
  const padX = 4;
  const padTop = 8;
  const padBottom = 6;
  const innerH = svgH - padTop - padBottom;

  const maxVal = useMemo(() => Math.max(1, ...data.map((d) => d.value)), [data]);

  if (data.length === 0) {
    return (
      <div className="flex h-36 items-center justify-center text-xs text-[var(--text-3)]">
        {emptyText}
      </div>
    );
  }

  const slotW = (width - padX * 2) / data.length;
  const barW = Math.max(2, slotW - 2);
  const hovered = hoveredIdx !== null ? data[hoveredIdx] : undefined;

  return (
    <div className="flex flex-col gap-2">
      <svg
        viewBox={`0 0 ${width} ${svgH}`}
        className="w-full block"
        role="img"
        aria-label="Bar chart"
      >
        {data.map((item, idx) => {
          const ratio = item.value > 0 ? Math.max(0.03, item.value / maxVal) : 0.02;
          const barH = Math.max(2, ratio * innerH);
          const x = padX + idx * slotW;
          const y = padTop + innerH - barH;
          const errH =
            item.secondary && item.value > 0
              ? Math.min(barH, Math.max(2, (item.secondary / maxVal) * innerH))
              : 0;
          const titleText = item.hint ?? `${item.label}: ${item.value}`;
          const isHovered = hoveredIdx === idx;
          return (
            <g
              key={`${item.label}-${idx}`}
              onMouseEnter={() => setHoveredIdx(idx)}
              onMouseLeave={() => setHoveredIdx(null)}
            >
              <title>{titleText}</title>
              <rect
                x={x}
                y={y}
                width={barW}
                height={barH}
                rx={2}
                fill={isHovered ? "var(--chart-bar-hover)" : "var(--chart-bar)"}
                fillOpacity={item.value > 0 ? 1 : 0.28}
              />
              {errH > 0 && (
                <rect
                  x={x}
                  y={padTop + innerH - errH}
                  width={barW}
                  height={errH}
                  rx={1}
                  fill="var(--bad)"
                />
              )}
            </g>
          );
        })}
      </svg>
      <div className="flex items-center justify-between gap-2 text-xs text-[var(--text-3)] font-mono tabular-nums">
        <span>{data[0]?.label ?? ""}</span>
        {hovered && (
          <span className="truncate text-[var(--text-2)]">
            {hovered.hint ?? `${hovered.label}: ${hovered.value}`}
          </span>
        )}
        <span>{data[data.length - 1]?.label ?? ""}</span>
      </div>
    </div>
  );
}

export interface TrendSeries {
  name: string;
  color: string;
  values: readonly number[];
  dashed?: boolean;
  axis?: "left" | "right";
  fill?: boolean;
}

export function TrendChart({
  labels,
  series,
  height = 172,
  emptyText = "—",
  interactive = true,
}: {
  labels: readonly string[];
  series: readonly TrendSeries[];
  height?: number;
  emptyText?: string;
  interactive?: boolean;
}) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const hasRightAxis = useMemo(() => series.some((s) => s.axis === "right"), [series]);

  const width = 780;
  const svgH = Math.max(120, height);
  const padLeft = 46;
  const padRight = hasRightAxis ? 42 : 16;
  const padTop = 10;
  const padBottom = 22;
  const innerW = width - padLeft - padRight;
  const innerH = svgH - padTop - padBottom;

  const { leftMax, rightMax } = useMemo(() => {
    let lMax = 1;
    let rMax = 1;
    for (const s of series) {
      const targetRight = s.axis === "right";
      for (const v of s.values) {
        if (targetRight) {
          if (v > rMax) rMax = v;
        } else if (v > lMax) {
          lMax = v;
        }
      }
    }
    return { leftMax: lMax, rightMax: rMax };
  }, [series]);

  const xTickIndices = useMemo(() => {
    const n = labels.length;
    if (n === 0) return [];
    if (n <= 7) return Array.from({ length: n }, (_, i) => i);
    const steps = 6;
    const indices = new Set<number>();
    for (let i = 0; i <= steps; i++) {
      indices.add(Math.round((i / steps) * (n - 1)));
    }
    return [...indices];
  }, [labels.length]);

  if (labels.length === 0) {
    return (
      <div className="flex h-36 items-center justify-center text-xs text-[var(--text-3)]">
        {emptyText}
      </div>
    );
  }

  const getX = (idx: number) =>
    labels.length === 1 ? padLeft + innerW / 2 : padLeft + (idx / (labels.length - 1)) * innerW;

  const getY = (val: number, axis?: "left" | "right") => {
    const maxAxis = axis === "right" ? rightMax : leftMax;
    const clamped = Math.max(0, val) / maxAxis;
    return padTop + innerH - clamped * innerH;
  };

  const handleMouseMove = (e: MouseEvent<SVGSVGElement>) => {
    if (!interactive || labels.length === 0) return;
    const rect = e.currentTarget.getBoundingClientRect();
    if (rect.width <= 0) return;
    const ctm = e.currentTarget.getScreenCTM?.();
    const svgX =
      ctm && ctm.a > 0
        ? (e.clientX - ctm.e) / ctm.a
        : ((e.clientX - rect.left) / rect.width) * width;
    if (svgX < padLeft - 8 || svgX > width - padRight + 8) {
      setHoverIdx(null);
      return;
    }
    if (labels.length === 1) {
      setHoverIdx(0);
      return;
    }
    const ratio = Math.min(1, Math.max(0, (svgX - padLeft) / innerW));
    setHoverIdx(Math.round(ratio * (labels.length - 1)));
  };

  const yFractions = [0, 0.33, 0.67, 1];
  const activeIdx = interactive ? hoverIdx : null;
  const activeX = activeIdx !== null ? getX(activeIdx) : 0;
  const tooltipOnLeft = activeIdx !== null && activeX > width * 0.62;
  const tooltipW = 168;
  const tooltipH = 22 + series.length * 16;
  const tooltipX = tooltipOnLeft
    ? Math.max(padLeft, activeX - tooltipW - 10)
    : Math.min(width - padRight - tooltipW, activeX + 10);

  return (
    <div className="flex flex-col gap-1.5">
      <svg
        viewBox={`0 0 ${width} ${svgH}`}
        className="w-full max-h-[188px] block select-none overflow-visible"
        onMouseMove={handleMouseMove}
        onMouseLeave={() => setHoverIdx(null)}
        role="img"
        aria-label="Trend line chart"
      >
        {yFractions.map((frac) => {
          const y = padTop + innerH * (1 - frac);
          return (
            <g key={frac}>
              <line
                x1={padLeft}
                x2={width - padRight}
                y1={y}
                y2={y}
                stroke="var(--border-1)"
                strokeDasharray={frac === 0 ? undefined : "3 3"}
              />
              <text
                x={padLeft - 6}
                y={y + 3}
                textAnchor="end"
                fontSize={10}
                fill="var(--text-3)"
              >
                {formatAxisTick(leftMax * frac)}
              </text>
              {hasRightAxis && (
                <text
                  x={width - padRight + 6}
                  y={y + 3}
                  textAnchor="start"
                  fontSize={10}
                  fill="var(--text-3)"
                >
                  {formatAxisTick(rightMax * frac)}
                </text>
              )}
            </g>
          );
        })}

        {xTickIndices.map((idx) => {
          const x = getX(idx);
          return (
            <text
              key={idx}
              x={x}
              y={svgH - 6}
              textAnchor={idx === 0 ? "start" : idx === labels.length - 1 ? "end" : "middle"}
              fontSize={10}
              fill="var(--text-3)"
            >
              {labels[idx]}
            </text>
          );
        })}

        {series.map((s) => {
          const pts = labels.map((_, idx) => `${getX(idx).toFixed(1)},${getY(s.values[idx] ?? 0, s.axis).toFixed(1)}`);
          const areaPts = s.fill && labels.length > 1
            ? `${getX(0).toFixed(1)},${(padTop + innerH).toFixed(1)} ${pts.join(" ")} ${getX(labels.length - 1).toFixed(1)},${(padTop + innerH).toFixed(1)}`
            : "";
          return (
            <g key={s.name}>
              {areaPts && <polygon points={areaPts} fill={s.color} fillOpacity={0.11} />}
              <polyline
                fill="none"
                stroke={s.color}
                strokeWidth={2}
                strokeLinejoin="round"
                strokeLinecap="round"
                strokeDasharray={s.dashed ? "5 4" : undefined}
                points={pts.join(" ")}
              />
            </g>
          );
        })}

        {activeIdx !== null && (
          <g>
            <line
              x1={activeX}
              x2={activeX}
              y1={padTop}
              y2={padTop + innerH}
              stroke="var(--border-2)"
              strokeDasharray="3 3"
            />
            {series.map((s) => {
              const cy = getY(s.values[activeIdx] ?? 0, s.axis);
              return (
                <circle
                  key={s.name}
                  cx={activeX}
                  cy={cy}
                  r={3.5}
                  fill={s.color}
                  stroke="var(--surface)"
                  strokeWidth={1.5}
                />
              );
            })}
            <g transform={`translate(${tooltipX.toFixed(1)}, ${padTop})`}>
              <rect
                width={tooltipW}
                height={tooltipH}
                rx={6}
                fill="var(--surface)"
                stroke="var(--border-2)"
              />
              <text x={8} y={14} fontSize={10} fontWeight={600} fill="var(--text-1)">
                {labels[activeIdx]}
              </text>
              {series.map((s, sIdx) => {
                const rowY = 30 + sIdx * 16;
                const val = s.values[activeIdx] ?? 0;
                return (
                  <g key={s.name}>
                    <rect x={9} y={rowY - 6} width={6} height={6} rx={1.5} fill={s.color} />
                    <text x={20} y={rowY} fontSize={10} fill="var(--text-2)">
                      {s.name}
                    </text>
                    <text x={tooltipW - 8} y={rowY} textAnchor="end" fontSize={10} fontWeight={600} fill="var(--text-1)">
                      {formatAxisTick(val)}
                    </text>
                  </g>
                );
              })}
            </g>
          </g>
        )}
      </svg>

      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--text-2)]">
        <div className="flex flex-wrap items-center gap-3">
          {series.map((s) => (
            <span key={s.name} className="inline-flex items-center gap-1.5">
              <svg width="14" height="8" viewBox="0 0 14 8" aria-hidden="true">
                {s.dashed ? (
                  <line
                    x1="0"
                    y1="4"
                    x2="14"
                    y2="4"
                    stroke={s.color}
                    strokeWidth="2"
                    strokeDasharray="3 2"
                  />
                ) : (
                  <rect x="3" y="1" width="8" height="6" rx="1.5" fill={s.color} />
                )}
              </svg>
              <span>{s.name}</span>
            </span>
          ))}
        </div>
        <span className="font-mono text-xs text-[var(--text-3)] tabular-nums">
          {labels[0] ?? ""} → {labels[labels.length - 1] ?? ""}
        </span>
      </div>
    </div>
  );
}

export function HeatmapChart({
  countsByDate,
  days = 180,
  title,
  totalUnit = "requests",
  lessLabel = "Less",
  moreLabel = "More",
  weekdayLabels = ["Mon", "Wed", "Fri"],
}: {
  countsByDate: ReadonlyMap<string, number>;
  days?: number;
  title?: string;
  totalUnit?: string;
  lessLabel?: string;
  moreLabel?: string;
  weekdayLabels?: [string, string, string];
}) {
  const { cells, weekMonths, totalCount, maxCount } = useMemo(() => {
    const start = new Date();
    start.setHours(0, 0, 0, 0);
    start.setDate(start.getDate() - (days - 1));
    const pad = (start.getDay() + 6) % 7;

    const out: Array<{ date: string; count: number; level: number; pad?: boolean; monthLabel?: string }> = [];
    for (let i = 0; i < pad; i++) {
      out.push({ date: `pad-${i}`, count: 0, level: 0, pad: true });
    }

    let max = 1;
    let total = 0;
    const raw: Array<{ date: string; count: number; dayOfMonth: number; month: string }> = [];
    for (let i = 0; i < days; i++) {
      const d = new Date(start);
      d.setDate(d.getDate() + i);
      const iso = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
      const count = countsByDate.get(iso) ?? 0;
      if (count > max) max = count;
      total += count;
      raw.push({
        date: iso,
        count,
        dayOfMonth: d.getDate(),
        month: d.toLocaleDateString("en-US", { month: "short" }),
      });
    }

    for (const item of raw) {
      const level = item.count === 0 ? 0 : Math.min(4, Math.max(1, Math.ceil((item.count / max) * 4)));
      out.push({
        date: item.date,
        count: item.count,
        level,
        monthLabel: item.dayOfMonth <= 7 ? item.month : undefined,
      });
    }

    const totalWeeks = Math.ceil(out.length / 7);
    const months: Array<{ weekIdx: number; label: string }> = [];
    let lastMonth = "";
    for (let w = 0; w < totalWeeks; w++) {
      let label = "";
      for (let r = 0; r < 7; r++) {
        const cell = out[w * 7 + r];
        if (cell && !cell.pad && cell.monthLabel && cell.monthLabel !== lastMonth) {
          label = cell.monthLabel;
          lastMonth = cell.monthLabel;
          break;
        }
      }
      months.push({ weekIdx: w, label });
    }

    return { cells: out, weekMonths: months, totalCount: total, maxCount: max };
  }, [countsByDate, days]);

  return (
    <div className="flex flex-col gap-2">
      {title && (
        <div className="flex items-center justify-between gap-2 text-xs text-[var(--text-2)]">
          <span className="font-medium">{title}</span>
          <span className="font-mono tabular-nums text-[var(--text-3)]">
            {totalCount.toLocaleString()} {totalUnit}
          </span>
        </div>
      )}

      <div className="overflow-x-auto pb-1">
        <div className="inline-flex items-end gap-2 w-max">
          <div className="grid grid-rows-7 gap-[3px] text-[10px] leading-3 text-[var(--text-3)] select-none">
            <span className="h-3 leading-3">{weekdayLabels[0]}</span>
            <span className="h-3" />
            <span className="h-3 leading-3">{weekdayLabels[1]}</span>
            <span className="h-3" />
            <span className="h-3 leading-3">{weekdayLabels[2]}</span>
            <span className="h-3" />
            <span className="h-3" />
          </div>

          <div className="flex flex-col gap-1">
            <div className="inline-grid w-max grid-flow-col gap-[3px] text-[10px] leading-3 text-[var(--text-3)] select-none">
              {weekMonths.map((wm) => (
                <span key={wm.weekIdx} className="w-3 overflow-visible whitespace-nowrap">
                  {wm.label}
                </span>
              ))}
            </div>

            <div
              className="inline-grid w-max grid-flow-col grid-rows-7 gap-[3px]"
              title={`${totalCount} ${totalUnit} (peak ${maxCount}/day)`}
            >
              {cells.map((c) =>
                c.pad ? (
                  <span key={c.date} className="h-3 w-3" />
                ) : (
                  <span
                    key={c.date}
                    data-level={c.level}
                    title={`${c.date}: ${c.count}`}
                    aria-label={`${c.date}: ${c.count}`}
                    className="heatmap-cell h-3 w-3 rounded-[2px] border border-[var(--border-1)]"
                  />
                ),
              )}
            </div>
          </div>
        </div>
      </div>

      <div className="flex items-center justify-between gap-2 text-xs text-[var(--text-3)]">
        <span className="font-mono tabular-nums">
          {!title ? `${totalCount.toLocaleString()} ${totalUnit}` : ""}
        </span>
        <div className="inline-flex items-center gap-1.5">
          <span>{lessLabel}</span>
          {[0, 1, 2, 3, 4].map((lvl) => (
            <span
              key={lvl}
              data-level={lvl}
              className="heatmap-cell inline-block h-3 w-3 rounded-[2px] border border-[var(--border-1)]"
            />
          ))}
          <span>{moreLabel}</span>
        </div>
      </div>
    </div>
  );
}

export function StackedBar({
  segments,
}: {
  segments: readonly { key: string; label?: string; value: number; color: string }[];
}) {
  const positive = useMemo(() => segments.filter((s) => s.value > 0), [segments]);
  const total = useMemo(() => positive.reduce((sum, s) => sum + s.value, 0), [positive]);

  if (total <= 0) {
    return (
      <svg
        viewBox="0 0 1000 10"
        className="w-full h-2.5 rounded-[var(--r-cell)] overflow-hidden bg-[var(--bg-subtle)] block"
        role="img"
        aria-label="Empty distribution"
      >
        <rect x="0" y="0" width="1000" height="10" fill="var(--bg-subtle)" />
      </svg>
    );
  }

  let cursor = 0;
  return (
    <svg
      viewBox="0 0 1000 10"
      className="w-full h-2.5 rounded-[var(--r-cell)] overflow-hidden bg-[var(--bg-subtle)] block"
      role="img"
      aria-label="Stacked breakdown bar"
    >
      {positive.map((seg, idx) => {
        const w =
          idx === positive.length - 1
            ? Math.max(0, 1000 - cursor)
            : Math.round((seg.value / total) * 1000);
        const x = cursor;
        cursor += w;
        return (
          <rect key={seg.key} x={x} y={0} width={w} height={10} fill={seg.color}>
            <title>{`${seg.label ?? seg.key}: ${seg.value}`}</title>
          </rect>
        );
      })}
    </svg>
  );
}

export interface MiniBarItem {
  key: string;
  label: string;
  value: number;
  secondary?: number;
  detail: string;
  isPeak?: boolean;
}

export function MiniBarChart({
  items,
  emptyText = "—",
  hoverHint,
  height = 60,
}: {
  items: readonly MiniBarItem[];
  emptyText?: string;
  hoverHint?: string;
  height?: number;
}) {
  const [activeKey, setActiveKey] = useState<string | null>(null);
  const width = 1200;
  const svgH = Math.max(44, height);
  const padX = 2;
  const padTop = 4;
  const padBottom = 2;
  const innerH = svgH - padTop - padBottom;

  const maxVal = useMemo(() => Math.max(1, ...items.map((item) => item.value)), [items]);

  if (items.length === 0) {
    return (
      <div className="flex h-16 items-center justify-center text-xs text-[var(--text-3)]">
        {emptyText}
      </div>
    );
  }

  const slotW = (width - padX * 2) / items.length;
  const barW = Math.max(3, slotW - 3);
  const activeItem = activeKey ? items.find((i) => i.key === activeKey) : undefined;

  return (
    <div className="flex flex-col gap-1">
      <svg
        viewBox={`0 0 ${width} ${svgH}`}
        preserveAspectRatio="none"
        className="w-full h-14 block"
        onMouseLeave={() => setActiveKey(null)}
        role="img"
        aria-label="Mini bar chart"
      >
        {items.map((item, idx) => {
          const ratio = item.value > 0 ? Math.max(0.04, item.value / maxVal) : 0.03;
          const barH = Math.max(2, ratio * innerH);
          const x = padX + idx * slotW;
          const y = padTop + innerH - barH;
          const errH =
            item.secondary && item.value > 0
              ? Math.min(barH, Math.max(2, (item.secondary / maxVal) * innerH))
              : 0;
          const highlighted = activeKey === item.key || item.isPeak;
          return (
            <g
              key={item.key}
              tabIndex={0}
              role="img"
              aria-label={item.detail}
              onMouseEnter={() => setActiveKey(item.key)}
              onFocus={() => setActiveKey(item.key)}
              onBlur={() => setActiveKey(null)}
              className="cursor-pointer outline-none"
            >
              <title>{item.detail}</title>
              <rect
                x={x}
                y={y}
                width={barW}
                height={barH}
                rx={2}
                fill={highlighted ? "var(--accent)" : "var(--chart-bar)"}
                fillOpacity={item.value > 0 ? 1 : 0.3}
              />
              {errH > 0 && (
                <rect
                  x={x}
                  y={padTop + innerH - errH}
                  width={barW}
                  height={errH}
                  rx={1}
                  fill="var(--bad)"
                />
              )}
            </g>
          );
        })}
      </svg>

      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--text-3)] font-mono tabular-nums">
        <span>{items[0]?.label ?? ""}</span>
        <span className="truncate text-[var(--text-2)]">
          {activeItem?.detail ?? hoverHint ?? ""}
        </span>
        <span>{items[items.length - 1]?.label ?? ""}</span>
      </div>
    </div>
  );
}

export interface HatchedBarColumn {
  key: string;
  label: string;
  primary: number;
  secondary?: number;
  primaryTag?: string;
  secondaryTag?: string;
  hint?: string;
  highlight?: boolean;
}

/**
 * Clean Editorial diagonal-hatched stacked bar chart with obsidian callout tags
 * on highlighted/hovered columns and square legend chips (zero status dots).
 */
export function HatchedBarChart({
  columns,
  primaryLabel,
  secondaryLabel,
  summaryText,
  emptyText = "—",
  heightClass = "h-[192px]",
}: {
  columns: readonly HatchedBarColumn[];
  primaryLabel: string;
  secondaryLabel?: string;
  summaryText?: string;
  emptyText?: string;
  heightClass?: string;
}) {
  const [hoveredKey, setHoveredKey] = useState<string | null>(null);

  const maxTotal = useMemo(
    () => Math.max(1, ...columns.map((c) => Math.max(0, c.primary) + Math.max(0, c.secondary ?? 0))),
    [columns],
  );

  if (columns.length === 0) {
    return (
      <div className="flex h-40 items-center justify-center text-xs text-[var(--text-3)]">
        {emptyText}
      </div>
    );
  }

  const activeCol = hoveredKey ? columns.find((c) => c.key === hoveredKey) : undefined;

  return (
    <div className="flex flex-col gap-3">
      <div
        className={`grid gap-2.5 items-end ${heightClass}`}
        style={{ gridTemplateColumns: `repeat(${columns.length}, minmax(0, 1fr))` }}
      >
        {columns.map((col) => {
          const pVal = Math.max(0, col.primary);
          const sVal = Math.max(0, col.secondary ?? 0);
          const pPct = pVal > 0 ? Math.max(10, Math.round((pVal / maxTotal) * 100)) : 0;
          const sPct = sVal > 0 ? Math.max(10, Math.round((sVal / maxTotal) * 100)) : 0;
          const totalPct = pPct + sPct;
          const scale = totalPct > 96 ? 96 / totalPct : 1;
          const pFinal = Math.round(pPct * scale);
          const sFinal = Math.round(sPct * scale);
          const showCallout = hoveredKey === col.key || (hoveredKey === null && col.highlight);

          return (
            <div
              key={col.key}
              className="h-full flex flex-col justify-end gap-1.5 min-w-0"
              onMouseEnter={() => setHoveredKey(col.key)}
              onMouseLeave={() => setHoveredKey(null)}
              title={col.hint}
            >
              <div className="flex-1 rounded-[var(--r-md)] hatched-track flex flex-col justify-end overflow-hidden p-1 gap-1 border border-[var(--border-1)]">
                {sFinal > 0 && (
                  <div
                    className="w-full rounded-[var(--r-sm)] flex items-center justify-center transition-opacity duration-150"
                    style={{
                      height: `${sFinal}%`,
                      backgroundColor: "var(--chart-bar-secondary)",
                    }}
                  >
                    {showCallout && col.secondaryTag && sFinal >= 18 && (
                      <span className="rounded-[var(--r-sm)] border border-[var(--btn-blue-border)] bg-[var(--btn-blue-bg)] px-1.5 py-0.5 font-mono text-[10px] font-medium text-[var(--btn-blue-text)] tabular-nums leading-none">
                        {col.secondaryTag}
                      </span>
                    )}
                  </div>
                )}
                {pFinal > 0 && (
                  <div
                    className="w-full rounded-[var(--r-sm)] flex items-center justify-center transition-opacity duration-150"
                    style={{
                      height: `${pFinal}%`,
                      backgroundColor: "var(--chart-bar)",
                    }}
                  >
                    {showCallout && col.primaryTag && pFinal >= 18 && (
                      <span className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface-3)] px-1.5 py-0.5 font-mono text-[10px] font-medium text-[var(--text-1)] tabular-nums leading-none">
                        {col.primaryTag}
                      </span>
                    )}
                  </div>
                )}
              </div>
              <div
                className={`truncate text-center font-mono text-[11px] tabular-nums ${
                  showCallout ? "font-semibold text-[var(--text-1)]" : "text-[var(--text-3)]"
                }`}
              >
                {col.label}
              </div>
            </div>
          );
        })}
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-1)] pt-2.5 text-xs">
        <div className="flex flex-wrap items-center gap-4">
          <span className="inline-flex items-center gap-2 text-[var(--text-2)]">
            <span
              className="inline-block h-2.5 w-2.5 rounded-[var(--r-cell)]"
              style={{ backgroundColor: "var(--chart-bar)" }}
              aria-hidden="true"
            />
            <span>{primaryLabel}</span>
          </span>
          {secondaryLabel && (
            <span className="inline-flex items-center gap-2 text-[var(--text-2)]">
              <span
                className="inline-block h-2.5 w-2.5 rounded-[var(--r-cell)]"
                style={{ backgroundColor: "var(--chart-bar-secondary)" }}
                aria-hidden="true"
              />
              <span>{secondaryLabel}</span>
            </span>
          )}
        </div>
        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums truncate">
          {activeCol?.hint ?? summaryText ?? ""}
        </span>
      </div>
    </div>
  );
}
