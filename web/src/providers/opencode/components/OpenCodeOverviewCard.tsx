import { BarChart3, Boxes, Gauge, Settings } from "lucide-react";
import type { ProviderSummary } from "../../../types/hub";
import { useI18n } from "../../../i18n";
import { OpenCodeMark } from "../../../components/BrandMark";
import {
  ProviderOverviewCard,
  type OverviewFlag,
  type OverviewLink,
  type OverviewMetric,
} from "../../../components/ProviderOverviewCard";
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

  const proxyTone =
    proxiesTotal === 0
      ? undefined
      : proxiesHealthy === proxiesTotal
        ? "ok"
        : proxiesHealthy > 0
          ? "warn"
          : "bad";

  const metrics: OverviewMetric[] = [
    {
      id: "models",
      label: t("common.model"),
      value: formatNumber(status.models_count, locale),
    },
    {
      id: "proxies",
      label: t("hub.overview.metricProxies"),
      value: `${formatNumber(proxiesHealthy, locale)}/${formatNumber(proxiesTotal, locale)}`,
      tone: proxyTone,
    },
    {
      id: "keys",
      label: t("hub.overview.metricKeys"),
      value: formatNumber(keysCount, locale),
    },
    {
      id: "maxBody",
      label: t("hub.overview.maxBody"),
      value: formatBytes(status.max_body_bytes),
    },
  ];

  const flags: OverviewFlag[] = [
    {
      id: "anonymous",
      label: anonymousOn
        ? t("hub.overview.anonymousOn")
        : `${t("oc.quotas.channel.anonymous")}: ${t("oc.common.off")}`,
      tone: anonymousOn ? "ok" : "neutral",
    },
  ];

  const capabilities = (status.capabilities ?? []).map((cap) => CAPABILITY_LABELS[cap] ?? cap);

  const links: OverviewLink[] = [
    { id: "overview", label: t("hub.overview.quickOverview"), icon: BarChart3 },
    { id: "models", label: t("oc.nav.models"), icon: Boxes },
    { id: "quotas", label: t("oc.card.linkQuotas"), icon: Gauge },
    { id: "config", label: t("oc.card.linkConfig"), icon: Settings },
  ];

  return (
    <ProviderOverviewCard
      status={status}
      mark={OpenCodeMark}
      metrics={metrics}
      flags={flags}
      capabilities={capabilities}
      links={links}
      onNavigate={onNavigate}
    />
  );
}
