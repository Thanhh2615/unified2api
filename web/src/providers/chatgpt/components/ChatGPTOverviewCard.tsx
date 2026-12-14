import { BarChart3, Boxes, KeyRound, Settings } from "lucide-react";
import { ChatGPTMark } from "../../../components/BrandMark";
import {
  ProviderOverviewCard,
  type OverviewFlag,
  type OverviewLink,
  type OverviewMetric,
} from "../../../components/ProviderOverviewCard";
import { useI18n } from "../../../i18n";
import { formatCompact, formatNumber } from "../../../lib/format";
import { formatChatGPTPlanLabel } from "../helpers";
import type { ProviderSummary } from "../../../types/hub";

function readNum(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const val = summary[key];
  return typeof val === "number" && Number.isFinite(val) ? val : null;
}

const CAP_KEY_MAP: Record<string, string> = {
  openai_chat: "chatgpt.card.capChat",
  openai_responses: "chatgpt.card.capResponses",
  anthropic_messages: "chatgpt.card.capMessages",
  oauth: "chatgpt.card.capOAuth",
};

export function ChatGPTOverviewCard({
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
  const requestsTotal = readNum(status.summary, "requests_total") ?? 0;
  const rawPlans = status.summary?.["plans"];
  const plansObj =
    rawPlans && typeof rawPlans === "object" && !Array.isArray(rawPlans)
      ? (rawPlans as Record<string, unknown>)
      : null;

  const metrics: OverviewMetric[] = [
    {
      id: "accounts",
      label: t("chatgpt.overview.activeAccounts"),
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
      label: t("chatgpt.overview.totalRequests"),
      value: formatCompact(requestsTotal, locale),
    },
  ];

  const flags: OverviewFlag[] = [];
  if (plansObj) {
    const parts = Object.entries(plansObj)
      .filter(([, cnt]) => typeof cnt === "number" && cnt > 0)
      .map(([plan, cnt]) => `${formatChatGPTPlanLabel(plan)} ${formatNumber(Number(cnt), locale)}`);
    if (parts.length > 0) {
      flags.push({
        id: "plans",
        label: parts.join(" · "),
        tone: "neutral",
      });
    }
  }
  if (rateLimited > 0) {
    flags.push({
      id: "rate_limited",
      label: `${formatNumber(rateLimited, locale)} ${t("chatgpt.accounts.filterCooling")}`,
      tone: "warn",
    });
  }

  const capabilities = (status.capabilities ?? []).map((cap) => {
    const key = CAP_KEY_MAP[cap];
    return key ? t(key) : cap;
  });

  const links: OverviewLink[] = [
    { id: "overview", label: t("chatgpt.nav.overview"), icon: BarChart3 },
    { id: "accounts", label: t("chatgpt.nav.accounts"), icon: KeyRound },
    { id: "models", label: t("chatgpt.nav.models"), icon: Boxes },
    { id: "config", label: t("chatgpt.card.linkConfig"), icon: Settings },
  ];

  return (
    <ProviderOverviewCard
      status={status}
      mark={ChatGPTMark}
      metrics={metrics}
      flags={flags}
      capabilities={capabilities}
      links={links}
      onNavigate={onNavigate}
    />
  );
}
