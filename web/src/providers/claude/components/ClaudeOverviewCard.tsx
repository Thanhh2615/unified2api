import { BarChart3, Globe, ScrollText, Users } from "lucide-react";
import type { ProviderSummary } from "../../../types/hub";
import { useI18n } from "../../../i18n";
import { formatBytes, formatNumber } from "../../../lib/format";
import { ClaudeMark } from "../../../components/BrandMark";
import {
  ProviderOverviewCard,
  type OverviewFlag,
  type OverviewLink,
  type OverviewMetric,
} from "../../../components/ProviderOverviewCard";

function readSummaryNumber(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function readSummaryBoolean(summary: Record<string, unknown> | undefined, key: string): boolean | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "boolean" ? value : null;
}

const CAPABILITY_I18N_KEYS: Record<string, string> = {
  openai_chat: "claude.card.cap.openai_chat",
  openai_responses: "claude.card.cap.openai_responses",
  anthropic_messages: "claude.card.cap.anthropic_messages",
  mirror: "claude.card.cap.mirror",
};

export function ClaudeOverviewCard({
  status,
  onNavigate,
}: {
  status: ProviderSummary;
  onNavigate: (tab: string) => void;
}) {
  const { t, locale } = useI18n();
  const accountsActive = readSummaryNumber(status.summary, "accounts_active");
  const accountsTotal = readSummaryNumber(status.summary, "accounts_total");
  const mirrorEnabled =
    readSummaryBoolean(status.summary, "mirror_enabled") ?? Boolean(status.mirror_enabled);

  const metrics: OverviewMetric[] = [];
  if (accountsActive !== null && accountsTotal !== null) {
    metrics.push({
      id: "accounts",
      label: t("hub.overview.metricAccounts"),
      value: `${formatNumber(accountsActive, locale)}/${formatNumber(accountsTotal, locale)}`,
      tone: accountsActive > 0 ? "ok" : accountsTotal > 0 ? "warn" : undefined,
    });
  }
  metrics.push(
    {
      id: "models",
      label: t("common.model"),
      value: formatNumber(status.models_count, locale),
    },
    {
      id: "maxBody",
      label: t("hub.overview.maxBody"),
      value: formatBytes(status.max_body_bytes),
    },
  );

  const flags: OverviewFlag[] = [];
  if (status.has_mirror) {
    flags.push({
      id: "mirror",
      label: mirrorEnabled ? t("hub.overview.mirrorOn") : t("claude.card.mirrorOff"),
      tone: mirrorEnabled ? "accent" : "neutral",
      detail: mirrorEnabled && status.mirror_listen ? status.mirror_listen : undefined,
    });
  }

  const capabilities = (status.capabilities ?? []).map((cap) => {
    const labelKey = CAPABILITY_I18N_KEYS[cap];
    return labelKey ? t(labelKey) : cap;
  });

  const links: OverviewLink[] = [
    { id: "overview", label: t("hub.overview.quickOverview"), icon: BarChart3 },
    { id: "accounts", label: t("claude.nav.accounts"), icon: Users },
    { id: "mirror", label: t("claude.nav.mirror"), icon: Globe },
    { id: "logs", label: t("claude.nav.logs"), icon: ScrollText },
  ];

  return (
    <ProviderOverviewCard
      status={status}
      mark={ClaudeMark}
      metrics={metrics}
      flags={flags}
      capabilities={capabilities}
      links={links}
      onNavigate={onNavigate}
    />
  );
}
