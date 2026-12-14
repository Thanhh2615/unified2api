import { BarChart3, Boxes, Settings, Users } from "lucide-react";
import type { ProviderSummary } from "../../../types/hub";
import { useI18n } from "../../../i18n";
import { formatBytes, formatNumber } from "../../../lib/format";
import { CommandCodeMark } from "../../../components/BrandMark";
import {
  ProviderOverviewCard,
  type OverviewFlag,
  type OverviewLink,
  type OverviewMetric,
} from "../../../components/ProviderOverviewCard";
import { CMDCODE_CAPABILITY_KEYS } from "../helpers";

function readSummaryNumber(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

export function CmdCodeOverviewCard({
  status,
  onNavigate,
}: {
  status: ProviderSummary;
  onNavigate: (tab: string) => void;
}) {
  const { t, locale } = useI18n();
  const accountsActive = readSummaryNumber(status.summary, "accounts_active");
  const accountsTotal = readSummaryNumber(status.summary, "accounts_total");
  const modelsAvailable = readSummaryNumber(status.summary, "models_available");
  const modelsLoaded = readSummaryNumber(status.summary, "models_loaded");
  const requestsTotal = readSummaryNumber(status.summary, "requests_total");
  const quotasExceeded = readSummaryNumber(status.summary, "quotas_exceeded");

  const metrics: OverviewMetric[] = [];
  if (accountsActive !== null && accountsTotal !== null) {
    metrics.push({
      id: "accounts",
      label: t("hub.overview.metricAccounts"),
      value: `${formatNumber(accountsActive, locale)}/${formatNumber(accountsTotal, locale)}`,
      tone: accountsActive > 0 ? "ok" : accountsTotal > 0 ? "warn" : undefined,
    });
  }
  metrics.push({
    id: "models",
    label: t("common.model"),
    value:
      modelsAvailable !== null && modelsLoaded !== null
        ? `${formatNumber(modelsAvailable, locale)}/${formatNumber(modelsLoaded, locale)}`
        : formatNumber(status.models_count, locale),
  });
  if (requestsTotal !== null) {
    metrics.push({
      id: "requests",
      label: t("hub.overview.metricRequests"),
      value: formatNumber(requestsTotal, locale),
    });
  }
  metrics.push({
    id: "maxBody",
    label: t("hub.overview.maxBody"),
    value: formatBytes(status.max_body_bytes),
  });

  const flags: OverviewFlag[] = [];
  if (quotasExceeded !== null && quotasExceeded > 0) {
    flags.push({
      id: "quotas",
      label: t("cc.card.quotasExceeded", formatNumber(quotasExceeded, locale)),
      tone: "warn",
    });
  }

  const capabilities = (status.capabilities ?? []).map((cap) => {
    const labelKey = CMDCODE_CAPABILITY_KEYS[cap];
    return labelKey ? t(labelKey) : cap;
  });

  const links: OverviewLink[] = [
    { id: "overview", label: t("hub.overview.quickOverview"), icon: BarChart3 },
    { id: "accounts", label: t("cc.nav.accounts"), icon: Users },
    { id: "models", label: t("cc.nav.models"), icon: Boxes },
    { id: "config", label: t("cc.card.linkConfig"), icon: Settings },
  ];

  return (
    <ProviderOverviewCard
      status={status}
      mark={CommandCodeMark}
      metrics={metrics}
      flags={flags}
      capabilities={capabilities}
      links={links}
      onNavigate={onNavigate}
    />
  );
}
