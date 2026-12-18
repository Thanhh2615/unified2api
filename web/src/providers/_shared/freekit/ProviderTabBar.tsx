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
import { isWebMirrorProviderId } from "../../../lib/routing";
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
    case "restricted":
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
    case "restricted":
      return "freekit.status.restricted";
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

export interface ProviderTabItem<T extends string = string> {
  readonly id: T;
  readonly label: string;
  readonly title?: string;
  readonly mark: MarkComponent;
  readonly hasWebMirror?: boolean;
  readonly count?: number;
  readonly status?: string;
}

type ProviderTabBarDefaultProps = {
  value: ProviderTabSelection;
  onChange: (next: ProviderTabSelection) => void;
  includeAll?: boolean;
  disabled?: boolean;
  providers?: readonly FreeMirrorProviderId[];
  items?: undefined;
  counts?: Partial<Record<ProviderTabSelection, number>>;
  statuses?: Partial<Record<FreeMirrorProviderId, string>>;
  trailing?: ReactNode;
  className?: string;
};

type ProviderTabBarCustomProps<T extends string> = {
  value: T;
  onChange: (next: T) => void;
  includeAll?: boolean;
  disabled?: boolean;
  providers?: undefined;
  items: readonly ProviderTabItem<T>[];
  counts?: Partial<Record<string, number>>;
  statuses?: Partial<Record<string, string>>;
  trailing?: ReactNode;
  className?: string;
};

export function ProviderTabBar(props: ProviderTabBarDefaultProps): ReactNode;
export function ProviderTabBar<T extends string>(props: ProviderTabBarCustomProps<T>): ReactNode;
export function ProviderTabBar<T extends string = ProviderTabSelection>({
  value,
  onChange,
  includeAll = false,
  disabled = false,
  providers,
  items,
  counts,
  statuses,
  trailing,
  className = "",
}: ProviderTabBarDefaultProps | ProviderTabBarCustomProps<T>) {
  const { t, locale } = useFreeKitI18n();
  const visibleProviders = providers
    ? FREE_MIRROR_PROVIDERS.filter((meta) => providers.includes(meta.id))
    : FREE_MIRROR_PROVIDERS;

  const resolvedItems: readonly ProviderTabItem<string>[] =
    items ??
    visibleProviders.map((meta) => ({
      id: meta.id,
      label: meta.shortName,
      title: meta.name,
      mark: getProviderMark(meta.id),
      hasWebMirror: isWebMirrorProviderId(meta.id),
      count: counts?.[meta.id],
      status: statuses?.[meta.id],
    }));

  const emitChange = (next: string) => {
    (onChange as (v: string) => void)(next);
  };

  const tabItems = (
    <>
      {includeAll && (
        <button
          type="button"
          role="tab"
          disabled={disabled}
          aria-selected={value === "all"}
          onClick={() => emitChange("all")}
          className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[var(--r-md)] px-2.5 text-xs whitespace-nowrap transition-colors disabled:opacity-50 ${
            value === "all" ? "seg-tab-active font-semibold" : "seg-tab"
          }`}
        >
          <span>{t("freekit.common.allProviders")}</span>
          {counts?.all !== undefined && (
            <span
              className={`font-mono text-[11px] tabular-nums ${
                value === "all" ? "text-[var(--text-2)]" : "text-[var(--text-3)]"
              }`}
            >
              {formatNumber(counts.all, locale)}
            </span>
          )}
        </button>
      )}

      {resolvedItems.map((item) => {
        const Mark = item.mark;
        const active = value === item.id;
        const count = item.count ?? (counts as Partial<Record<string, number>> | undefined)?.[item.id];
        const status = item.status ?? (statuses as Partial<Record<string, string>> | undefined)?.[item.id];
        const statusLabel = status ? t(getFreeKitStatusKey(status)) : undefined;
        const baseTitle = item.title ?? item.label;
        return (
          <button
            key={item.id}
            type="button"
            role="tab"
            disabled={disabled}
            aria-selected={active}
            title={statusLabel ? `${baseTitle} · ${statusLabel}` : baseTitle}
            onClick={() => emitChange(item.id)}
            className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[var(--r-md)] px-2.5 text-xs whitespace-nowrap transition-colors disabled:opacity-50 ${
              active ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            {status !== undefined && (
              <StatusBar tone={toStatusBarTone(status)} size="xs" />
            )}
            <Mark className="h-4 w-4 shrink-0" strokeWidth={1.5} />
            <span>{item.label}</span>
            {item.hasWebMirror && (
              <span
                className={`rounded-[var(--r-sm)] border px-1 py-0 font-mono text-[9.5px] leading-tight ${
                  active
                    ? "border-[var(--btn-blue-border)] bg-[var(--btn-blue-bg)] text-[var(--btn-blue-text)]"
                    : "border-[var(--border-2)] bg-[var(--surface-2)] text-[var(--text-3)]"
                }`}
              >
                WEB
              </span>
            )}
            {count !== undefined && (
              <span
                className={`font-mono text-[11px] tabular-nums ${
                  active ? "text-[var(--text-2)]" : "text-[var(--text-3)]"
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
        className={`shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-lg)] border border-[var(--border-2)] bg-[var(--surface)] p-1.5 ${className}`}
      >
        <div
          role="tablist"
          aria-label={t("common.provider")}
          className="seg-track flex min-w-0 items-center gap-1 overflow-x-auto rounded-[var(--r-md)] p-1"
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
      className={`seg-track shrink-0 flex items-center gap-1 rounded-[var(--r-lg)] p-1 overflow-x-auto ${className}`}
    >
      {tabItems}
    </div>
  );
}
