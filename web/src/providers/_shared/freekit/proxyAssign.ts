import type { FreeMirrorProviderId, ProxyAssignMode, SharedProxyProfile } from "./types";

export interface ProxyAssignAccountItem {
  providerId: FreeMirrorProviderId;
  accountId: string;
  accountName: string;
  currentProxyId: string;
  currentProxyName: string;
}

export interface ProxyAssignPreviewOptions {
  mode: ProxyAssignMode;
  targetProxyId?: string;
  onlyUnassigned?: boolean;
  skipUnhealthy?: boolean;
  geminiPoolHasProxies?: boolean;
}

export type ProxyAssignSkipReason =
  | "already_assigned"
  | "already_unassigned"
  | "no_proxy_left"
  | "unchanged";

export interface ProxyAssignPreviewItem {
  providerId: FreeMirrorProviderId;
  accountId: string;
  accountName: string;
  oldProxyId: string;
  oldProxyLabel: string;
  newProxyId: string;
  newProxyLabel: string;
  status: "planned" | "skipped";
  reason?: ProxyAssignSkipReason;
}

export interface GeminiProxyOverloadWarning {
  proxyId: string;
  proxyName: string;
  geminiCountAfter: number;
}

export interface ProxyAssignPreviewResult {
  mode: ProxyAssignMode;
  items: ProxyAssignPreviewItem[];
  plannedCount: number;
  skippedCount: number;
  deduplicatedCount: number;
  proxyLoadsAfter: Record<string, number>;
  geminiOverloadWarnings: GeminiProxyOverloadWarning[];
}

export const GEMINI_ACCOUNTS_PER_IP_WARNING_THRESHOLD = 3;

export function isProxyProfileUnhealthy(px: SharedProxyProfile): boolean {
  return Boolean(px.trashed) || !px.enabled || px.paused || (px.consecutive_failures ?? 0) >= 2;
}

export function formatUnassignedLabel(
  providerId: FreeMirrorProviderId,
  geminiPoolHasProxies: boolean,
  lang: "vi" | "en" = "vi",
): string {
  if (providerId === "gemini" && geminiPoolHasProxies) {
    return lang === "vi" ? "Tự động chọn (pool)" : "Auto-pick (pool)";
  }
  return "Direct";
}

function decrementLoad(loads: Record<string, number>, proxyId: string): void {
  if (!proxyId) return;
  const cur = loads[proxyId];
  if (typeof cur === "number" && cur > 0) {
    loads[proxyId] = cur - 1;
  }
}

function deduplicateAccounts(
  accounts: readonly ProxyAssignAccountItem[],
): { items: ProxyAssignAccountItem[]; deduplicatedCount: number } {
  const seen = new Set<string>();
  const out: ProxyAssignAccountItem[] = [];
  let deduplicatedCount = 0;

  for (const raw of accounts) {
    const accountId = raw.accountId.trim();
    if (!accountId) continue;
    const key = `${raw.providerId}\0${accountId}`;
    if (seen.has(key)) {
      deduplicatedCount++;
      continue;
    }
    seen.add(key);
    out.push({
      providerId: raw.providerId,
      accountId,
      accountName: raw.accountName.trim() || accountId,
      currentProxyId: raw.currentProxyId.trim(),
      currentProxyName: raw.currentProxyName.trim(),
    });
  }

  return { items: out, deduplicatedCount };
}

/**
 * Pure client-side preview planner mirroring internal/hub.PlanProxyAssignments.
 */
export function planProxyAssignmentPreview(
  accounts: readonly ProxyAssignAccountItem[],
  candidateProxies: readonly SharedProxyProfile[],
  options: ProxyAssignPreviewOptions,
  lang: "vi" | "en" = "vi",
): ProxyAssignPreviewResult {
  const mode = options.mode;
  const onlyUnassigned = options.onlyUnassigned ?? true;
  const skipUnhealthy = options.skipUnhealthy ?? true;
  const geminiPoolHasProxies = options.geminiPoolHasProxies ?? false;

  const { items: dedupAccounts, deduplicatedCount } = deduplicateAccounts(accounts);

  const proxyLoadsAfter: Record<string, number> = {};
  const geminiLoadsAfter: Record<string, number> = {};
  const proxyNameById = new Map<string, string>();
  const eligible: SharedProxyProfile[] = [];
  const seenProxy = new Set<string>();

  for (const px of candidateProxies) {
    const id = px.id.trim();
    if (!id || seenProxy.has(id)) continue;
    seenProxy.add(id);
    const load = Math.max(0, Number(px.assigned_count ?? 0) || 0);
    proxyLoadsAfter[id] = load;
    geminiLoadsAfter[id] = Math.max(0, Number(px.assigned_by_provider?.["gemini"] ?? 0) || 0);
    proxyNameById.set(id, px.name || px.masked_url || px.url || id);
    if (px.trashed) {
      continue;
    }
    if (skipUnhealthy && isProxyProfileUnhealthy(px)) {
      continue;
    }
    eligible.push(px);
  }

  let singleProxy: SharedProxyProfile | undefined;
  if (mode === "single") {
    const wanted = (options.targetProxyId ?? "").trim();
    if (wanted) {
      singleProxy = eligible.find((p) => p.id === wanted);
    } else if (eligible.length === 1) {
      singleProxy = eligible[0];
    }
  }

  // In one_to_one mode, prefer empty proxies (assigned_count == 0) first,
  // then ascending load while keeping input order stable for ties.
  const oneToOneQueue =
    mode === "one_to_one"
      ? [...eligible].sort((a, b) => {
          const loadA = Math.max(0, Number(a.assigned_count ?? 0) || 0);
          const loadB = Math.max(0, Number(b.assigned_count ?? 0) || 0);
          const emptyA = loadA === 0 ? 0 : 1;
          const emptyB = loadB === 0 ? 0 : 1;
          if (emptyA !== emptyB) return emptyA - emptyB;
          return loadA - loadB;
        })
      : [];
  let oneToOneCursor = 0;

  const previewItems: ProxyAssignPreviewItem[] = [];
  let plannedCount = 0;
  let skippedCount = 0;

  for (const acc of dedupAccounts) {
    const oldLabel =
      acc.currentProxyId !== ""
        ? acc.currentProxyName || proxyNameById.get(acc.currentProxyId) || acc.currentProxyId
        : formatUnassignedLabel(acc.providerId, geminiPoolHasProxies, lang);

    if (mode === "unassign") {
      // Unassign mode MUST ignore onlyUnassigned.
      if (acc.currentProxyId === "") {
        skippedCount++;
        previewItems.push({
          providerId: acc.providerId,
          accountId: acc.accountId,
          accountName: acc.accountName,
          oldProxyId: "",
          oldProxyLabel: oldLabel,
          newProxyId: "",
          newProxyLabel: formatUnassignedLabel(acc.providerId, geminiPoolHasProxies, lang),
          status: "skipped",
          reason: "already_unassigned",
        });
      } else {
        plannedCount++;
        decrementLoad(proxyLoadsAfter, acc.currentProxyId);
        if (acc.providerId === "gemini") {
          decrementLoad(geminiLoadsAfter, acc.currentProxyId);
        }
        previewItems.push({
          providerId: acc.providerId,
          accountId: acc.accountId,
          accountName: acc.accountName,
          oldProxyId: acc.currentProxyId,
          oldProxyLabel: oldLabel,
          newProxyId: "",
          newProxyLabel: formatUnassignedLabel(acc.providerId, geminiPoolHasProxies, lang),
          status: "planned",
        });
      }
      continue;
    }

    if (onlyUnassigned && acc.currentProxyId !== "") {
      skippedCount++;
      previewItems.push({
        providerId: acc.providerId,
        accountId: acc.accountId,
        accountName: acc.accountName,
        oldProxyId: acc.currentProxyId,
        oldProxyLabel: oldLabel,
        newProxyId: acc.currentProxyId,
        newProxyLabel: oldLabel,
        status: "skipped",
        reason: "already_assigned",
      });
      continue;
    }

    let chosen: SharedProxyProfile | undefined;
    if (mode === "single") {
      chosen = singleProxy;
    } else if (mode === "one_to_one") {
      if (oneToOneCursor < oneToOneQueue.length) {
        chosen = oneToOneQueue[oneToOneCursor];
        oneToOneCursor++;
      }
    } else if (mode === "balanced" && eligible.length > 0) {
      const first = eligible[0];
      if (first) {
        let best = first;
        let bestLoad = proxyLoadsAfter[best.id] ?? 0;
        for (let i = 1; i < eligible.length; i++) {
          const candidate = eligible[i];
          if (!candidate) continue;
          const candidateLoad = proxyLoadsAfter[candidate.id] ?? 0;
          if (candidateLoad < bestLoad) {
            best = candidate;
            bestLoad = candidateLoad;
          }
        }
        chosen = best;
      }
    }

    if (!chosen) {
      skippedCount++;
      previewItems.push({
        providerId: acc.providerId,
        accountId: acc.accountId,
        accountName: acc.accountName,
        oldProxyId: acc.currentProxyId,
        oldProxyLabel: oldLabel,
        newProxyId: acc.currentProxyId,
        newProxyLabel: oldLabel,
        status: "skipped",
        reason: "no_proxy_left",
      });
      continue;
    }

    const chosenLabel = chosen.name || chosen.masked_url || chosen.url || chosen.id;
    if (acc.currentProxyId === chosen.id) {
      skippedCount++;
      previewItems.push({
        providerId: acc.providerId,
        accountId: acc.accountId,
        accountName: acc.accountName,
        oldProxyId: acc.currentProxyId,
        oldProxyLabel: oldLabel,
        newProxyId: chosen.id,
        newProxyLabel: chosenLabel,
        status: "skipped",
        reason: "unchanged",
      });
      continue;
    }

    plannedCount++;
    decrementLoad(proxyLoadsAfter, acc.currentProxyId);
    proxyLoadsAfter[chosen.id] = (proxyLoadsAfter[chosen.id] ?? 0) + 1;
    if (acc.providerId === "gemini") {
      decrementLoad(geminiLoadsAfter, acc.currentProxyId);
      geminiLoadsAfter[chosen.id] = (geminiLoadsAfter[chosen.id] ?? 0) + 1;
    }

    previewItems.push({
      providerId: acc.providerId,
      accountId: acc.accountId,
      accountName: acc.accountName,
      oldProxyId: acc.currentProxyId,
      oldProxyLabel: oldLabel,
      newProxyId: chosen.id,
      newProxyLabel: chosenLabel,
      status: "planned",
    });
  }

  const touchedGeminiProxies = new Set<string>();
  for (const item of previewItems) {
    if (item.status === "planned" && item.providerId === "gemini" && item.newProxyId) {
      touchedGeminiProxies.add(item.newProxyId);
    }
  }
  const geminiOverloadWarnings: GeminiProxyOverloadWarning[] = [];
  for (const pxId of touchedGeminiProxies) {
    const countAfter = geminiLoadsAfter[pxId] ?? 0;
    if (countAfter > GEMINI_ACCOUNTS_PER_IP_WARNING_THRESHOLD) {
      geminiOverloadWarnings.push({
        proxyId: pxId,
        proxyName: proxyNameById.get(pxId) ?? pxId,
        geminiCountAfter: countAfter,
      });
    }
  }

  return {
    mode,
    items: previewItems,
    plannedCount,
    skippedCount,
    deduplicatedCount,
    proxyLoadsAfter,
    geminiOverloadWarnings,
  };
}
