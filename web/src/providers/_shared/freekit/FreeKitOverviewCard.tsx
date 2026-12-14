import { BarChart3, Boxes, KeyRound, Settings } from "lucide-react";
import {
  ProviderOverviewCard,
  type OverviewFlag,
  type OverviewLink,
  type OverviewMetric,
} from "../../../components/ProviderOverviewCard";
import { formatBytes, formatNumber } from "../../../lib/format";
import type { ProviderSummary } from "../../../types/hub";
import { useFreeKitI18n } from "./i18n";
import type { FreeKitProviderSpec } from "./types";

function readNum(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const val = summary[key];
  return typeof val === "number" && Number.isFinite(val) ? val : null;
}

const CAP_KEY_MAP: Record<string, string> = {
  openai_chat: "freekit.card.cap.openai_chat",
  openai_responses: "freekit.card.cap.openai_responses",
  anthropic_messages: "freekit.card.cap.anthropic_messages",
  gemini_v1beta: "freekit.card.cap.gemini_v1beta",
};

export function FreeKitOverviewCard({
  spec,
  status,
  onNavigate,
}: {
  spec: FreeKitProviderSpec;
  status: ProviderSummary;
  onNavigate: (tab: string) => void;
}) {
  const { t, locale } = useFreeKitI18n();
  const keysActive = readNum(status.summary, "keys_active") ?? readNum(status.summary, "keys_enabled");
  const keysTotal = readNum(status.summary, "keys_total");
  const keysCooling = readNum(status.summary, "keys_cooling");
  const dailyUsed = readNum(status.summary, "daily_used");
  const dailyLimit = readNum(status.summary, "daily_limit");

  const metrics: OverviewMetric[] = [];
  if (keysActive !== null && keysTotal !== null) {
    metrics.push({
      id: "keys",
      label: t("freekit.card.keys"),
      value: `${formatNumber(keysActive, locale)}/${formatNumber(keysTotal, locale)}`,
      tone: keysActive > 0 ? "ok" : keysTotal > 0 ? "warn" : undefined,
    });
  }
  metrics.push({
    id: "models",
    label: t("common.model"),
    value: formatNumber(status.models_count, locale),
  });
  if (dailyUsed !== null && dailyLimit !== null && dailyLimit > 0) {
    metrics.push({
      id: "daily",
      label: t("freekit.card.dailyUsed"),
      value: `${formatNumber(dailyUsed, locale)}/${formatNumber(dailyLimit, locale)}`,
      tone: dailyUsed >= dailyLimit ? "bad" : dailyUsed / dailyLimit >= 0.8 ? "warn" : undefined,
    });
  } else {
    metrics.push({
      id: "maxBody",
      label: t("hub.overview.maxBody"),
      value: formatBytes(status.max_body_bytes),
    });
  }
  metrics.push({
    id: "rate",
    label: t("freekit.card.rateLimit"),
    value: spec.rateLimitSummary,
  });

  const flags: OverviewFlag[] = [];
  if (keysCooling !== null && keysCooling > 0) {
    flags.push({
      id: "cooling",
      label: `${formatNumber(keysCooling, locale)} ${t("freekit.status.cooling").toLowerCase()}`,
      tone: "warn",
    });
  }

  const capabilities = (status.capabilities ?? []).map((cap) => {
    const k = CAP_KEY_MAP[cap];
    return k ? t(k) : cap;
  });

  const links: OverviewLink[] = [
    { id: "overview", label: t("freekit.card.linkOverview"), icon: BarChart3 },
    { id: "keys", label: t("freekit.card.linkKeys"), icon: KeyRound },
    { id: "models", label: t("freekit.card.linkModels"), icon: Boxes },
    { id: "config", label: t("freekit.card.linkConfig"), icon: Settings },
  ];

  return (
    <ProviderOverviewCard
      status={status}
      mark={spec.icon}
      metrics={metrics}
      flags={flags}
      capabilities={capabilities}
      links={links}
      onNavigate={onNavigate}
    />
  );
}
