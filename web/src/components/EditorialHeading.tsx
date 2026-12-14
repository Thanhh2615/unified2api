import type { ReactNode } from "react";

export function EditorialHeading({
  prefix,
  title,
  subtitle,
  leading,
  badge,
  actions,
  className = "",
}: {
  prefix?: string;
  title: string;
  subtitle?: ReactNode;
  leading?: ReactNode;
  badge?: ReactNode;
  actions?: ReactNode;
  className?: string;
}) {
  return (
    <div className={`flex flex-wrap items-center justify-between gap-2.5 ${className}`}>
      <div className="flex min-w-0 flex-wrap items-center gap-2.5">
        {leading}
        <div className="min-w-0">
          <h1 className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[20px] leading-tight tracking-[-0.02em] text-[var(--text-1)]">
            {prefix ? <span className="font-normal text-[var(--text-2)]">{prefix}</span> : null}
            <span className="font-semibold text-[var(--text-1)]">{title}</span>
            {badge}
          </h1>
          {subtitle ? <div className="mt-0.5 text-xs text-[var(--text-2)]">{subtitle}</div> : null}
        </div>
      </div>
      {actions ? <div className="flex flex-wrap items-center gap-1.5">{actions}</div> : null}
    </div>
  );
}
