import { Activity, Cpu, Gauge, Settings, Terminal } from "lucide-react";
import type { ProviderSummary } from "../../../types/hub";
import { useI18n } from "../../../i18n";
import { Badge, statusTone } from "../../../components/Badge";
import { formatBytes, formatNumber } from "../../../lib/format";

const CAPABILITY_LABELS: Record<string, string> = {
  openai_chat: "OpenAI Chat",
  openai_responses: "Responses",
  anthropic_messages: "Anthropic",
  systemone: "SystemOne",
  oauth_device_flow: "OAuth",
};

function readNumber(summary: Record<string, unknown> | undefined, key: string): number {
  const val = summary?.[key];
  return typeof val === "number" && Number.isFinite(val) ? val : 0;
}

function readBoolean(summary: Record<string, unknown> | undefined, key: string): boolean {
  return summary?.[key] === true;
}

export function OpenCodeOverviewCard({
  status,
  onNavigate,
}: {
  status: ProviderSummary;
  onNavigate: (tab: string) => void;
}) {
  const { t, locale } = useI18n();
  const proxiesHealthy = readNumber(status.summary, "proxies_healthy");
  const proxiesTotal = readNumber(status.summary, "proxies_total");
  const keysCount = readNumber(status.summary, "keys_count");
  const anonymousOn = readBoolean(status.summary, "anonymous");
  const capabilities = status.capabilities ?? [];

  const proxyToneClass =
    proxiesTotal === 0
      ? "text-[var(--text-2)]"
      : proxiesHealthy === proxiesTotal
        ? "text-[var(--ok)] font-medium"
        : proxiesHealthy > 0
          ? "text-[var(--warn)] font-medium"
          : "text-[var(--bad)] font-medium";

  const quickLinks = [
    { tab: "overview", label: t("oc.nav.overview"), icon: Activity },
    { tab: "quotas", label: t("oc.nav.quotas"), icon: Gauge },
    { tab: "diagnostics", label: t("oc.nav.diagnostics"), icon: Terminal },
    { tab: "config", label: t("oc.nav.config"), icon: Settings },
  ] as const;

  return (
    <div className="panel-surface flex flex-col justify-between gap-2 p-3">
      <div className="flex flex-col gap-2">
        <div className="flex items-start justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <Cpu className="h-4 w-4 text-[var(--text-2)] shrink-0" strokeWidth={1.75} />
            <h3 className="text-sm font-semibold text-[var(--text-1)] truncate">{status.name}</h3>
            <span className="font-mono text-xs text-[var(--text-3)] shrink-0">/{status.id}/v1</span>
          </div>
          <Badge tone={statusTone(status.status)}>{t(`status.${status.status}`)}</Badge>
        </div>

        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-2)] tabular-nums">
          <span>
            {t("common.model")}:{" "}
            <strong className="font-semibold text-[var(--text-1)]">
              {formatNumber(status.models_count, locale)}
            </strong>
          </span>
          <span className={proxyToneClass}>
            {t("hub.overview.proxiesSummary", proxiesHealthy, proxiesTotal)}
          </span>
          <span>
            {t("oc.overview.col.key")}:{" "}
            <strong className="font-semibold text-[var(--text-1)]">
              {formatNumber(keysCount, locale)}
            </strong>
          </span>
          <span>
            {t("hub.overview.maxBody")}:{" "}
            <strong className="font-semibold text-[var(--text-1)]">
              {formatBytes(status.max_body_bytes)}
            </strong>
          </span>
          <Badge tone={anonymousOn ? "ok" : "neutral"}>
            {anonymousOn
              ? t("hub.overview.anonymousOn")
              : `${t("oc.quotas.channel.anonymous")}: ${t("oc.common.off")}`}
          </Badge>
        </div>

        {capabilities.length > 0 && (
          <div className="flex flex-wrap items-center gap-1" aria-label={t("hub.overview.capabilities")}>
            {capabilities.map((cap) => (
              <span
                key={cap}
                className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--text-2)]"
              >
                {CAPABILITY_LABELS[cap] ?? cap}
              </span>
            ))}
          </div>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-1.5 border-t border-[var(--border-1)] pt-2">
        {quickLinks.map(({ tab, label, icon: Icon }) => (
          <button
            key={tab}
            type="button"
            onClick={() => onNavigate(tab)}
            className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] hover:border-[var(--accent-border)] transition-colors"
          >
            <Icon className="h-3 w-3 text-[var(--text-2)]" strokeWidth={1.75} />
            <span>{label}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
