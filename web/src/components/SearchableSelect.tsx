import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import { createPortal } from "react-dom";
import { ChevronDown, Search, X } from "lucide-react";

export interface SelectOption {
  value: string;
  label: string;
  group?: string;
  meta?: string;
}

export interface TriggerRect {
  left: number;
  right: number;
  top: number;
  bottom: number;
  width: number;
  height: number;
}

export interface PopoverRect {
  left: number;
  top: number;
  width: number;
  maxHeight: number;
  openAbove: boolean;
}

export function computePopoverRect(
  trigger: TriggerRect,
  opts: {
    viewportWidth: number;
    viewportHeight: number;
    preferredWidth: number;
    maxMenuHeight?: number;
    margin?: number;
    gap?: number;
  },
): PopoverRect {
  const margin = opts.margin ?? 12;
  const gap = opts.gap ?? 4;
  const maxMenuHeight = opts.maxMenuHeight ?? 340;
  const availableWidth = Math.max(0, opts.viewportWidth - margin * 2);
  const width = Math.min(Math.max(trigger.width, opts.preferredWidth), availableWidth);

  const maxLeft = Math.max(margin, opts.viewportWidth - width - margin);
  const left = Math.max(margin, Math.min(trigger.left, maxLeft));

  const spaceBelow = opts.viewportHeight - trigger.bottom - margin - gap;
  const spaceAbove = trigger.top - margin - gap;
  const openAbove = spaceBelow < 180 && spaceAbove > spaceBelow;
  const viewportSpace = Math.max(0, opts.viewportHeight - margin * 2);
  const usableVertical = Math.min(maxMenuHeight, viewportSpace, Math.max(140, openAbove ? spaceAbove : spaceBelow));
  const candidateTop = openAbove ? trigger.top - gap - usableVertical : trigger.bottom + gap;
  const top = Math.max(margin, Math.min(candidateTop, opts.viewportHeight - margin - usableVertical));

  return {
    left,
    top,
    width: Math.round(width),
    maxHeight: Math.round(usableVertical),
    openAbove,
  };
}

export function SearchableSelect({
  value,
  options,
  onChange,
  placeholder = "Select…",
  searchPlaceholder = "Filter…",
  ariaLabel,
  className = "",
  variant = "default",
}: {
  value: string;
  options: readonly SelectOption[];
  onChange: (next: string) => void;
  placeholder?: string;
  searchPlaceholder?: string;
  ariaLabel?: string;
  className?: string;
  variant?: "default" | "model";
}) {
  const isModelVariant = variant === "model";
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const [triggerTooltipOpen, setTriggerTooltipOpen] = useState(false);
  const [popoverRect, setPopoverRect] = useState<PopoverRect | null>(null);
  const listboxId = useId();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);
  const optionRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const selected = useMemo(() => options.find((opt) => opt.value === value), [options, value]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter(
      (opt) =>
        opt.label.toLowerCase().includes(q) ||
        opt.value.toLowerCase().includes(q) ||
        (opt.group?.toLowerCase().includes(q) ?? false),
    );
  }, [options, query]);

  const closeMenu = (restoreFocus: boolean) => {
    setOpen(false);
    setQuery("");
    if (restoreFocus) {
      window.requestAnimationFrame(() => triggerRef.current?.focus());
    }
  };

  const updatePopoverPosition = useCallback(() => {
    if (!isModelVariant || !triggerRef.current || typeof window === "undefined") return;
    const rect = triggerRef.current.getBoundingClientRect();
    setPopoverRect(
      computePopoverRect(
        {
          left: rect.left,
          right: rect.right,
          top: rect.top,
          bottom: rect.bottom,
          width: rect.width,
          height: rect.height,
        },
        {
          viewportWidth: window.innerWidth,
          viewportHeight: window.innerHeight,
          preferredWidth: 408,
          maxMenuHeight: 360,
        },
      ),
    );
  }, [isModelVariant]);

  useEffect(() => {
    if (!open) return;
    if (isModelVariant) {
      updatePopoverPosition();
    }
    const onDown = (e: MouseEvent) => {
      if (!(e.target instanceof Node)) return;
      if (containerRef.current?.contains(e.target)) return;
      if (menuRef.current?.contains(e.target)) return;
      setOpen(false);
      setQuery("");
    };
    const onViewportChange = () => updatePopoverPosition();
    window.addEventListener("mousedown", onDown);
    if (isModelVariant) {
      window.addEventListener("resize", onViewportChange);
      window.addEventListener("scroll", onViewportChange, true);
    }
    return () => {
      window.removeEventListener("mousedown", onDown);
      if (isModelVariant) {
        window.removeEventListener("resize", onViewportChange);
        window.removeEventListener("scroll", onViewportChange, true);
      }
    };
  }, [isModelVariant, open, updatePopoverPosition]);

  useEffect(() => {
    if (!open) return;
    const idx = filtered.findIndex((opt) => opt.value === value);
    setActiveIndex(idx >= 0 ? idx : 0);
  }, [open, query, filtered, value]);

  useEffect(() => {
    if (!open || filtered.length === 0) return;
    const clamped = Math.max(0, Math.min(activeIndex, filtered.length - 1));
    optionRefs.current[clamped]?.scrollIntoView({ block: "nearest" });
  }, [open, activeIndex, filtered.length]);

  const selectOption = (optValue: string) => {
    onChange(optValue);
    closeMenu(true);
  };

  const handleInputKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      closeMenu(true);
      return;
    }
    if (filtered.length === 0) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActiveIndex((prev) => (prev + 1) % filtered.length);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActiveIndex((prev) => (prev - 1 + filtered.length) % filtered.length);
    } else if (e.key === "Home") {
      e.preventDefault();
      setActiveIndex(0);
    } else if (e.key === "End") {
      e.preventDefault();
      setActiveIndex(filtered.length - 1);
    } else if (e.key === "Enter") {
      e.preventDefault();
      const chosen = filtered[Math.max(0, Math.min(activeIndex, filtered.length - 1))];
      if (chosen) selectOption(chosen.value);
    }
  };

  const handleTriggerKeyDown = (e: ReactKeyboardEvent<HTMLButtonElement>) => {
    if (!open && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
      e.preventDefault();
      setOpen(true);
    } else if (e.key === "Escape") {
      setTriggerTooltipOpen(false);
    }
  };

  const clampedActive =
    filtered.length > 0 ? Math.max(0, Math.min(activeIndex, filtered.length - 1)) : -1;
  const activeOption = clampedActive >= 0 ? filtered[clampedActive] : undefined;
  const activeDescendantId = clampedActive >= 0 ? `${listboxId}-opt-${clampedActive}` : undefined;

  const menuContent = (
    <div
      ref={menuRef}
      style={
        isModelVariant && popoverRect
          ? {
              position: "fixed",
              left: `${popoverRect.left}px`,
              top: `${popoverRect.top}px`,
              width: `${popoverRect.width}px`,
              maxHeight: `${popoverRect.maxHeight}px`,
            }
          : undefined
      }
      className={
        isModelVariant
          ? "panel-surface z-[80] flex flex-col overflow-hidden border-[var(--border-2)] shadow-[var(--shadow-md)]"
          : "panel-surface absolute left-0 right-0 z-40 mt-1 overflow-hidden shadow-[var(--shadow-md)]"
      }
    >
      <div className="shrink-0 flex items-center gap-2 border-b border-[var(--border-1)] px-2.5 py-2">
        <Search className="h-3.5 w-3.5 text-[var(--text-3)] shrink-0" strokeWidth={1.75} />
        <input
          type="text"
          autoFocus
          role="combobox"
          aria-expanded={true}
          aria-controls={listboxId}
          aria-activedescendant={activeDescendantId}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={handleInputKeyDown}
          placeholder={searchPlaceholder}
          className="w-full bg-transparent text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)]"
        />
        {query && (
          <button
            type="button"
            onClick={() => setQuery("")}
            className="text-[var(--text-3)] hover:text-[var(--text-1)]"
            aria-label="Clear search"
          >
            <X className="h-3.5 w-3.5" strokeWidth={1.75} />
          </button>
        )}
      </div>

      <div
        id={listboxId}
        role="listbox"
        className={isModelVariant ? "flex-1 min-h-0 overflow-y-auto py-1" : "max-h-64 overflow-y-auto py-1"}
      >
        {filtered.length === 0 ? (
          <div className="px-3 py-2 text-xs text-[var(--text-3)]">—</div>
        ) : (
          filtered.map((opt, idx) => {
            const isSelected = opt.value === value;
            const isActive = idx === clampedActive;
            const optionTooltip = opt.group ? `${opt.label} (${opt.group})` : opt.label;
            return (
              <button
                key={`${opt.value}-${opt.group ?? ""}-${idx}`}
                id={`${listboxId}-opt-${idx}`}
                ref={(el) => {
                  optionRefs.current[idx] = el;
                }}
                type="button"
                role="option"
                aria-selected={isSelected}
                title={optionTooltip}
                onMouseEnter={() => setActiveIndex(idx)}
                onClick={() => selectOption(opt.value)}
                className={`flex w-full items-center justify-between gap-2.5 px-3 py-1.5 text-left text-xs transition-colors ${
                  isSelected
                    ? "bg-[var(--accent-soft)] text-[var(--accent-text)] font-medium"
                    : isActive
                      ? "bg-[var(--surface-2)] text-[var(--text-1)]"
                      : "text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                }`}
              >
                <span className="min-w-0 truncate font-mono">{opt.label}</span>
                <span className="flex items-center gap-1.5 shrink-0 text-[11px] text-[var(--text-3)]">
                  {opt.group && (
                    <span className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--bg-subtle)] px-1.5 py-0.5 font-mono text-[10.5px]">
                      {opt.group}
                    </span>
                  )}
                  {opt.meta && <span>{opt.meta}</span>}
                </span>
              </button>
            );
          })
        )}
      </div>

      {isModelVariant && activeOption && (
        <div
          role="status"
          aria-live="polite"
          className="shrink-0 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-1.5 flex items-start justify-between gap-2 text-[11px]"
        >
          <span className="font-mono text-[var(--text-1)] break-all leading-snug">
            {activeOption.value}
          </span>
          {activeOption.group && (
            <span className="shrink-0 font-mono text-[10.5px] text-[var(--text-3)]">
              {activeOption.group}
            </span>
          )}
        </div>
      )}
    </div>
  );

  return (
    <div ref={containerRef} className={`relative ${className}`}>
      <button
        ref={triggerRef}
        type="button"
        aria-label={ariaLabel}
        aria-expanded={open}
        aria-haspopup="listbox"
        aria-controls={open ? listboxId : undefined}
        title={selected ? (selected.group ? `${selected.value} (${selected.group})` : selected.value) : undefined}
        onClick={() => setOpen((v) => !v)}
        onKeyDown={handleTriggerKeyDown}
        onMouseEnter={() => {
          if (isModelVariant && selected) setTriggerTooltipOpen(true);
        }}
        onMouseLeave={() => setTriggerTooltipOpen(false)}
        onFocus={() => {
          if (isModelVariant && selected) setTriggerTooltipOpen(true);
        }}
        onBlur={() => setTriggerTooltipOpen(false)}
        className="flex w-full items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-left text-xs text-[var(--text-1)] hover:border-[var(--accent-border)]"
      >
        <span className="truncate font-mono text-xs">
          {selected ? selected.label : <span className="text-[var(--text-3)] font-sans">{placeholder}</span>}
        </span>
        <ChevronDown className="h-3.5 w-3.5 text-[var(--text-3)] shrink-0" strokeWidth={1.75} />
      </button>

      {isModelVariant && !open && triggerTooltipOpen && selected && selected.value.length > 22 && (
        <div
          role="tooltip"
          className="pointer-events-none absolute left-0 top-full z-50 mt-1 max-w-[380px] rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-3)] px-2.5 py-1 font-mono text-[11px] text-[var(--text-1)] break-all shadow-[var(--shadow-sm)]"
        >
          {selected.value}
          {selected.group ? ` · ${selected.group}` : ""}
        </div>
      )}

      {open &&
        (isModelVariant && typeof document !== "undefined"
          ? createPortal(menuContent, document.body)
          : menuContent)}
    </div>
  );
}
