import { Activity, MessageSquare, Settings2, Users } from "lucide-react";
import { GeminiMark } from "../../../components/BrandMark";
import {
  ProviderOverviewCard,
  type OverviewFlag,
  type OverviewMetric,
} from "../../../components/ProviderOverviewCard";
import { useI18n } from "../../../i18n";
import { formatNumber, formatPercent } from "../../../lib/format";
import type { ProviderSummary } from "../../../types/hub";

function readNum(summary: Record<string, unknown> | undefined, key: string): number | null {
  const val = summary?.[key];
  return typeof val === "number" && Number.isFinite(val) ? val : null;
}

export function GeminiOverviewCard({
  status,
  onNavigate,
}: {
  status: ProviderSummary;
  onNavigate: (tab: string) => void;
}) {
  const { t, locale } = useI18n();
  const data = status.summary;

  const accountsHealthy =
    readNum(data, "accounts_healthy") ??
    readNum(data, "accounts_enabled") ??
    readNum(data, "accounts_active");
  const accountsTotal = readNum(data, "accounts_total");
  const totalRequests = readNum(data, "requests_24h") ?? readNum(data, "total_requests");
  const successRate = readNum(data, "success_rate");
  const proxiesHealthy = readNum(data, "proxies_healthy");
  const proxiesTotal = readNum(data, "proxies_total");
  const accountsDead = readNum(data, "accounts_dead");
  const hasTraffic = totalRequests !== null && totalRequests > 0;

  const metrics: OverviewMetric[] = [
    {
      id: "accounts",
      label: t("gemini.card.accountsMetric"),
      value:
        accountsHealthy !== null && accountsTotal !== null
          ? `${formatNumber(accountsHealthy, locale)}/${formatNumber(accountsTotal, locale)}`
          : "—",
      tone:
        accountsTotal === 0
          ? undefined
          : accountsHealthy === 0
            ? "bad"
            : accountsHealthy !== null && accountsTotal !== null && accountsHealthy < accountsTotal
              ? "warn"
              : "ok",
    },
    {
      id: "requests",
      label: t("gemini.card.requestsMetric"),
      value: totalRequests !== null ? formatNumber(totalRequests, locale) : "—",
    },
    {
      id: "success",
      label: t("gemini.card.successMetric"),
      // No traffic yet means "unknown", not "0% failing": Stats24h returns 0 for
      // both the request count and the rate, so gate on the request count.
      value:
        hasTraffic && successRate !== null
          ? formatPercent(successRate, successRate <= 1)
          : "—",
      tone:
        !hasTraffic || successRate === null
          ? undefined
          : (successRate <= 1 ? successRate * 100 : successRate) >= 95
            ? "ok"
            : (successRate <= 1 ? successRate * 100 : successRate) >= 75
              ? "warn"
              : "bad",
    },
  ];

  const flags: OverviewFlag[] = [];
  if (proxiesTotal !== null && proxiesTotal > 0 && proxiesHealthy !== null) {
    flags.push({
      id: "proxies",
      label: `Proxies ${proxiesHealthy}/${proxiesTotal}`,
      tone: proxiesHealthy === 0 ? "bad" : proxiesHealthy < proxiesTotal ? "warn" : "ok",
    });
  }
  if (accountsDead !== null && accountsDead > 0) {
    flags.push({
      id: "dead",
      label: `${accountsDead} ${t("gemini.accounts.healthDead").toLowerCase()}`,
      tone: "bad",
    });
  }
  const mirrorOn = Boolean(data?.mirror_enabled) || Boolean(status.mirror_enabled);
  if (status.has_mirror && mirrorOn) {
    flags.push({
      id: "mirror",
      label: t("hub.overview.mirrorOn"),
      tone: "accent",
      detail: status.mirror_listen || undefined,
    });
  }

  return (
    <ProviderOverviewCard
      status={status}
      mark={GeminiMark}
      metrics={metrics}
      flags={flags}
      capabilities={[
        t("gemini.card.cap.openai_chat"),
        t("gemini.card.cap.openai_responses"),
        t("gemini.card.cap.anthropic_messages"),
        t("gemini.card.cap.gemini_v1beta"),
        t("gemini.card.cap.videos"),
        t("gemini.card.cap.mcp"),
      ]}
      links={[
        { id: "overview", label: t("gemini.card.linkOverview"), icon: Activity },
        { id: "accounts", label: t("gemini.card.linkAccounts"), icon: Users },
        { id: "chat", label: t("gemini.card.linkChat"), icon: MessageSquare },
        { id: "config", label: t("gemini.card.linkConfig"), icon: Settings2 },
      ]}
      onNavigate={onNavigate}
    />
  );
}
