import { BarChart3, Boxes, KeyRound, Settings } from "lucide-react";
import { CodeBuddyMark } from "../../../components/BrandMark";
import {
  ProviderOverviewCard,
  type OverviewFlag,
  type OverviewLink,
  type OverviewMetric,
} from "../../../components/ProviderOverviewCard";
import { useI18n } from "../../../i18n";
import { formatCompact, formatNumber } from "../../../lib/format";
import type { ProviderSummary } from "../../../types/hub";

function readNum(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const val = summary[key];
  return typeof val === "number" && Number.isFinite(val) ? val : null;
}

const CAP_KEY_MAP: Record<string, string> = {
  openai_chat: "codebuddy.card.capChat",
  openai_responses: "codebuddy.card.capResponses",
  anthropic_messages: "codebuddy.card.capMessages",
  web_tools: "codebuddy.card.capWebTools",
  oauth: "codebuddy.card.capOAuth",
};

export function CodeBuddyOverviewCard({
  status,
  onNavigate,
}: {
  status: ProviderSummary;
  onNavigate: (tab: string) => void;
}) {
  const { t, locale } = useI18n();

  const total = readNum(status.summary, "accounts_total") ?? 0;
  const active = readNum(status.summary, "accounts_active") ?? 0;
  const rateLimited = readNum(status.summary, "accounts_rate_limited") ?? 0;
  const intlCount = readNum(status.summary, "accounts_intl") ?? 0;
  const cnCount = readNum(status.summary, "accounts_cn") ?? 0;
  const requestsTotal = readNum(status.summary, "requests_total") ?? 0;

  const metrics: OverviewMetric[] = [
    {
      id: "accounts",
      label: t("codebuddy.overview.metricAccounts"),
      value: `${formatNumber(active, locale)}/${formatNumber(total, locale)}`,
      tone: active > 0 ? "ok" : total > 0 ? "warn" : undefined,
    },
    {
      id: "models",
      label: t("common.model"),
      value: formatNumber(status.models_count, locale),
    },
    {
      id: "requests",
      label: t("codebuddy.overview.metricRequests"),
      value: formatCompact(requestsTotal, locale),
    },
  ];

  const flags: OverviewFlag[] = [];
  if (intlCount > 0 || cnCount > 0) {
    flags.push({
      id: "regions",
      label: t("codebuddy.card.regionsFlag", intlCount, cnCount),
      tone: "neutral",
    });
  }
  if (rateLimited > 0) {
    flags.push({
      id: "rate_limited",
      label: `${formatNumber(rateLimited, locale)} ${t("codebuddy.accounts.status.cooldown")}`,
      tone: "warn",
    });
  }

  const capabilities = (status.capabilities ?? []).map((cap) => {
    const key = CAP_KEY_MAP[cap];
    return key ? t(key) : cap;
  });

  const links: OverviewLink[] = [
    { id: "overview", label: t("codebuddy.nav.overview"), icon: BarChart3 },
    { id: "accounts", label: t("codebuddy.nav.accounts"), icon: KeyRound },
    { id: "models", label: t("codebuddy.nav.models"), icon: Boxes },
    { id: "config", label: t("codebuddy.card.linkConfig"), icon: Settings },
  ];

  return (
    <ProviderOverviewCard
      status={status}
      mark={CodeBuddyMark}
      metrics={metrics}
      flags={flags}
      capabilities={capabilities}
      links={links}
      onNavigate={onNavigate}
    />
  );
}
