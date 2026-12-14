import type { ReactNode } from "react";
import { Badge, statusTone, type BadgeTone } from "../../../components/Badge";
import { StatusBar, type StatusTone } from "../../../components/StatusIndicator";
import {
  ChatGPTMark,
  ClaudeMark,
  CloudflareMark,
  CodeBuddyMark,
  GeminiMark,
  NvidiaMark,
  OpenRouterMark,
} from "../../../components/BrandMark";
import { formatNumber } from "../../../lib/format";
import { FREE_MIRROR_PROVIDERS } from "./helpers";
import { useFreeKitI18n } from "./i18n";
import type { FreeMirrorProviderId, MarkComponent } from "./types";

const MARK_BY_PROVIDER: Record<FreeMirrorProviderId, MarkComponent> = {
  claude: ClaudeMark,
  openrouter: OpenRouterMark,
  cloudflare: CloudflareMark,
  "nvidia-nim": NvidiaMark,
  gemini: GeminiMark,
  codebuddy: CodeBuddyMark,
  chatgpt: ChatGPTMark,
};

export function getProviderMark(id: FreeMirrorProviderId): MarkComponent {
  return MARK_BY_PROVIDER[id] ?? OpenRouterMark;
}

// MENTOR: single source of truth for the backend key/account status vocabulary
// (`internal/freekit/pool.go` emits ok|cooldown|capped|auth_error|circuit_open|disabled).
export function freekitStatusTone(status: string | undefined): BadgeTone {
  switch (status) {
    case "ok":
    case "healthy":
    case "active":
    case "available":
      return "ok";
    case "cooldown":
    case "cooling":
    case "rate_limited":
    case "capped":
    case "degraded":
    case "pending":
    case "stale":
    case "warn":
      return "warn";
    case "auth_error":
    case "circuit_open":
    case "invalid":
    case "error":
    case "expired":
    case "bad":
    case "unavailable":
      return "bad";
    case "disabled":
      return "neutral";
    default:
      return statusTone(status ?? "");
  }
}

export function getFreeKitStatusKey(status: string | undefined): string {
  switch (status) {
    case "ok":
      return "freekit.status.ok";
    case "healthy":
    case "active":
    case "available":
      return "freekit.status.healthy";
    case "cooldown":
    case "cooling":
    case "rate_limited":
      return "freekit.status.cooling";
    case "capped":
      return "freekit.status.capped";
    case "degraded":
      return "freekit.status.degraded";
    // MENTOR: `warn`/`bad` are the synthesized roll-up values the overview pages
    // derive for a provider tab, not backend statuses, so they need a label too.
    case "warn":
      return "freekit.status.degraded";
    case "bad":
      return "freekit.status.error";
    case "auth_error":
      return "freekit.status.auth_error";
    case "circuit_open":
      return "freekit.status.circuit_open";
    case "disabled":
      return "freekit.status.disabled";
    case "error":
      return "freekit.status.error";
    case "invalid":
    case "expired":
      return "freekit.status.invalid";
    default:
      return "common.unknown";
  }
}

export { Badge };

function toStatusBarTone(status: string | undefined): Exclude<StatusTone, "ink"> {
  switch (freekitStatusTone(status)) {
    case "ok":
      return "ok";
    case "warn":
      return "warn";
    case "bad":
      return "bad";
    default:
      return "neutral";
  }
}

export type ProviderTabSelection = "all" | FreeMirrorProviderId;

export function ProviderTabBar({
  value,
  onChange,
  includeAll = false,
  disabled = false,
  providers,
  counts,
  statuses,
  trailing,
  className = "",
}: {
  value: ProviderTabSelection;
  onChange: (next: ProviderTabSelection) => void;
  includeAll?: boolean;
  disabled?: boolean;
  providers?: readonly FreeMirrorProviderId[];
  counts?: Partial<Record<ProviderTabSelection, number>>;
  statuses?: Partial<Record<FreeMirrorProviderId, string>>;
  trailing?: ReactNode;
  className?: string;
}) {
  const { t, locale } = useFreeKitI18n();
  const visibleProviders = providers
    ? FREE_MIRROR_PROVIDERS.filter((meta) => providers.includes(meta.id))
    : FREE_MIRROR_PROVIDERS;

  const tabItems = (
    <>
      {includeAll && (
        <button
          type="button"
          role="tab"
          disabled={disabled}
          aria-selected={value === "all"}
          onClick={() => onChange("all")}
          className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[var(--r-md)] border px-2.5 text-xs font-medium whitespace-nowrap transition-colors disabled:opacity-50 ${
            value === "all"
              ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
              : "border-transparent text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
          }`}
        >
          <span>{t("freekit.common.allProviders")}</span>
          {counts?.all !== undefined && (
            <span
              className={`font-mono text-[11px] tabular-nums ${
                value === "all" ? "opacity-80" : "text-[var(--text-3)]"
              }`}
            >
              {formatNumber(counts.all, locale)}
            </span>
          )}
        </button>
      )}

      {visibleProviders.map((meta) => {
        const Mark = getProviderMark(meta.id);
        const active = value === meta.id;
        const count = counts?.[meta.id];
        const status = statuses?.[meta.id];
        const statusLabel = status ? t(getFreeKitStatusKey(status)) : undefined;
        const hasWebMirror = meta.id === "claude" || meta.id === "gemini";
        return (
          <button
            key={meta.id}
            type="button"
            role="tab"
            disabled={disabled}
            aria-selected={active}
            title={statusLabel ? `${meta.name} · ${statusLabel}` : meta.name}
            onClick={() => onChange(meta.id)}
            className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[var(--r-md)] border px-2.5 text-xs font-medium whitespace-nowrap transition-colors disabled:opacity-50 ${
              active
                ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                : "border-transparent text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
            }`}
          >
            {status !== undefined && (
              <StatusBar tone={active ? "ink" : toStatusBarTone(status)} size="xs" />
            )}
            <Mark className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
            <span>{meta.shortName}</span>
            {hasWebMirror && (
              <span
                className={`rounded-[var(--r-sm)] border px-1 py-0 font-mono text-[9.5px] leading-tight ${
                  active
                    ? "border-current/30 text-current opacity-85"
                    : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-3)]"
                }`}
              >
                WEB
              </span>
            )}
            {count !== undefined && (
              <span
                className={`font-mono text-[11px] tabular-nums ${
                  active ? "opacity-80" : "text-[var(--text-3)]"
                }`}
              >
                {formatNumber(count, locale)}
              </span>
            )}
          </button>
        );
      })}
    </>
  );

  if (trailing) {
    return (
      <div
        className={`shrink-0 flex flex-wrap items-center justify-between gap-1.5 rounded-[var(--r-lg)] border border-[var(--border-1)] bg-[var(--surface)] p-1 ${className}`}
      >
        <div
          role="tablist"
          aria-label={t("common.provider")}
          className="flex min-w-0 items-center gap-1 overflow-x-auto"
        >
          {tabItems}
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">{trailing}</div>
      </div>
    );
  }

  return (
    <div
      role="tablist"
      aria-label={t("common.provider")}
      className={`shrink-0 flex items-center gap-1 rounded-[var(--r-lg)] border border-[var(--border-1)] bg-[var(--surface)] p-1 overflow-x-auto ${className}`}
    >
      {tabItems}
    </div>
  );
}
