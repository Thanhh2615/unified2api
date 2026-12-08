import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { ChevronDown, Search, X } from "lucide-react";

export interface SelectOption {
  value: string;
  label: string;
  group?: string;
  meta?: string;
}

export function SearchableSelect({
  value,
  options,
  onChange,
  placeholder = "Select…",
  searchPlaceholder = "Filter…",
  ariaLabel,
  className = "",
}: {
  value: string;
  options: readonly SelectOption[];
  onChange: (next: string) => void;
  placeholder?: string;
  searchPlaceholder?: string;
  ariaLabel?: string;
  className?: string;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const listboxId = useId();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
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

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (containerRef.current && e.target instanceof Node && !containerRef.current.contains(e.target)) {
        setOpen(false);
        setQuery("");
      }
    };
    window.addEventListener("mousedown", onDown);
    return () => {
      window.removeEventListener("mousedown", onDown);
    };
  }, [open]);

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
    }
  };

  const clampedActive =
    filtered.length > 0 ? Math.max(0, Math.min(activeIndex, filtered.length - 1)) : -1;
  const activeDescendantId = clampedActive >= 0 ? `${listboxId}-opt-${clampedActive}` : undefined;

  return (
    <div ref={containerRef} className={`relative ${className}`}>
      <button
        ref={triggerRef}
        type="button"
        aria-label={ariaLabel}
        aria-expanded={open}
        aria-haspopup="listbox"
        aria-controls={open ? listboxId : undefined}
        onClick={() => setOpen((v) => !v)}
        onKeyDown={handleTriggerKeyDown}
        className="flex w-full items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-left text-[13px] text-[var(--text-1)] hover:border-[var(--accent-border)]"
      >
        <span className="truncate font-mono text-[13px]">
          {selected ? selected.label : <span className="text-[var(--text-3)] font-sans">{placeholder}</span>}
        </span>
        <ChevronDown className="h-3.5 w-3.5 text-[var(--text-3)] shrink-0" strokeWidth={1.75} />
      </button>
      {open && (
        <div className="panel-surface absolute left-0 right-0 z-40 mt-1 overflow-hidden shadow-[var(--shadow-md)]">
          <div className="flex items-center gap-2 border-b border-[var(--border-1)] px-2.5 py-2">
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
              className="w-full bg-transparent text-[13px] text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)]"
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
          <div id={listboxId} role="listbox" className="max-h-64 overflow-y-auto py-1">
            {filtered.length === 0 ? (
              <div className="px-3 py-2 text-xs text-[var(--text-3)]">—</div>
            ) : (
              filtered.map((opt, idx) => {
                const isSelected = opt.value === value;
                const isActive = idx === clampedActive;
                return (
                  <button
                    key={opt.value}
                    id={`${listboxId}-opt-${idx}`}
                    ref={(el) => {
                      optionRefs.current[idx] = el;
                    }}
                    type="button"
                    role="option"
                    aria-selected={isSelected}
                    onMouseEnter={() => setActiveIndex(idx)}
                    onClick={() => selectOption(opt.value)}
                    className={`flex w-full items-center justify-between gap-2 px-3 py-1.5 text-left text-[13px] transition-colors ${
                      isSelected
                        ? "bg-[var(--accent-soft)] text-[var(--accent-text)] font-medium"
                        : isActive
                          ? "bg-[var(--surface-2)] text-[var(--text-1)]"
                          : "text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <span className="truncate font-mono">{opt.label}</span>
                    <span className="flex items-center gap-1.5 shrink-0 text-[11px] text-[var(--text-3)]">
                      {opt.group && (
                        <span className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[11px]">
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
        </div>
      )}
    </div>
  );
}
