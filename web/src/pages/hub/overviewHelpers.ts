import { isFreeMirrorProviderId } from "../../lib/routing";
import type { ProviderSummary } from "../../types/hub";

export type HubAttentionSeverity = "bad" | "warn";

export type HubAttentionReason =
  | "error"
  | "degraded"
  | "quotas_exceeded"
  | "accounts_dead"
  | "keys_cooling";

export interface HubAttentionTarget {
  section: string;
  tab: string;
  query?: Record<string, string | undefined>;
}

export interface HubAttentionItem {
  providerId: string;
  providerName: string;
  severity: HubAttentionSeverity;
  reasonKey: HubAttentionReason;
  count?: number;
  target: HubAttentionTarget;
}

function readSummaryCount(summary: Record<string, unknown> | undefined, key: string): number {
  if (!summary) return 0;
  const val = summary[key];
  return typeof val === "number" && Number.isFinite(val) && val > 0 ? Math.trunc(val) : 0;
}

function resolveAttentionTarget(providerId: string, reason: HubAttentionReason): HubAttentionTarget {
  if (isFreeMirrorProviderId(providerId)) {
    if (reason === "keys_cooling") {
      return { section: "free", tab: "pool" };
    }
    return { section: "free", tab: "keys", query: { provider: providerId } };
  }
  if (providerId === "cmdcode" || providerId === "codebuddy" || providerId === "chatgpt") {
    return { section: providerId, tab: "accounts" };
  }
  if (providerId === "opencode") {
    return { section: "opencode", tab: reason === "error" ? "diagnostics" : "quotas" };
  }
  return { section: providerId, tab: "overview" };
}

/**
 * Derive actionable operational attention items from HubOverviewResponse.providers.
 * Deliberately excludes disabled providers, ranks error before degraded before
 * active-provider sub-health warnings (exhausted quota, dead accounts, cooling keys).
 */
export function deriveHubAttentionItems(
  providers: readonly ProviderSummary[],
): HubAttentionItem[] {
  const items: Array<HubAttentionItem & { priority: number }> = [];

  for (const p of providers) {
    if (!p.enabled || p.status === "disabled") continue;

    if (p.status === "error") {
      items.push({
        priority: 0,
        providerId: p.id,
        providerName: p.name,
        severity: "bad",
        reasonKey: "error",
        target: resolveAttentionTarget(p.id, "error"),
      });
      continue;
    }

    if (p.status === "degraded") {
      items.push({
        priority: 1,
        providerId: p.id,
        providerName: p.name,
        severity: "warn",
        reasonKey: "degraded",
        target: resolveAttentionTarget(p.id, "degraded"),
      });
      continue;
    }

    const deadCount = readSummaryCount(p.summary, "accounts_dead");
    if (deadCount > 0) {
      items.push({
        priority: 2,
        providerId: p.id,
        providerName: p.name,
        severity: "bad",
        reasonKey: "accounts_dead",
        count: deadCount,
        target: resolveAttentionTarget(p.id, "accounts_dead"),
      });
      continue;
    }

    const quotasExceeded = readSummaryCount(p.summary, "quotas_exceeded");
    if (quotasExceeded > 0) {
      items.push({
        priority: 3,
        providerId: p.id,
        providerName: p.name,
        severity: "warn",
        reasonKey: "quotas_exceeded",
        count: quotasExceeded,
        target: resolveAttentionTarget(p.id, "quotas_exceeded"),
      });
      continue;
    }

    const coolingCount = readSummaryCount(p.summary, "keys_cooling");
    if (coolingCount > 0) {
      items.push({
        priority: 4,
        providerId: p.id,
        providerName: p.name,
        severity: "warn",
        reasonKey: "keys_cooling",
        count: coolingCount,
        target: resolveAttentionTarget(p.id, "keys_cooling"),
      });
    }
  }

  items.sort((a, b) => a.priority - b.priority);
  return items.map(({ priority: _priority, ...rest }) => rest);
}
