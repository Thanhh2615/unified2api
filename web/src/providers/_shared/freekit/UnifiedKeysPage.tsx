import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  CalendarCheck2,
  Check,
  ChevronDown,
  ChevronRight,
  ChevronsDownUp,
  ChevronsUpDown,
  Copy,
  Download,
  ExternalLink,
  Gauge,
  KeyRound,
  Link2,
  Plug,
  Plus,
  RefreshCw,
  ScanSearch,
  Search,
  Shield,
  Trash2,
  Unlink,
  Upload,
} from "lucide-react";
import { Badge } from "../../../components/Badge";
import { getProviderBrandTileClass } from "../../../components/BrandMark";
import { StatusBar } from "../../../components/StatusIndicator";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import {
  copyText,
  formatNumber,
  formatPercent,
  formatShortDate,
  isMaskedProxyUrl,
  normalizeProxyMatchUrl,
} from "../../../lib/format";
import { isFreeMirrorProviderId, isWebMirrorProviderId } from "../../../lib/routing";
import { isReauthRequiredError, useSecurityPolicy } from "../../../lib/securityPolicy";
import { claudeApi } from "../../claude/api";
import { formatClaudePlan } from "../../claude/helpers";
import type { ClaudeAccount } from "../../claude/types";
import {
  checkGeminiCookie,
  deleteGeminiCookie,
  listGeminiCookies,
  listGeminiProxies,
  rotateGeminiCookie,
  updateGeminiCookie,
} from "../../gemini/api";
import type { GeminiCookieAccount, GeminiProxyItem } from "../../gemini/types";
import { codebuddyApi } from "../../codebuddy/api";
import type { CodeBuddyAccount, CodeBuddyRegion } from "../../codebuddy/types";
import { summarizeCodeBuddyQuota } from "../../codebuddy/helpers";
import { CodeBuddyAccountModals } from "../../codebuddy/components/CodeBuddyAccountModals";
import { CodeBuddyAppealModal } from "../../codebuddy/components/CodeBuddyAppealModal";
import { chatgptApi } from "../../chatgpt/api";
import type { ChatGPTAccount } from "../../chatgpt/types";
import { formatChatGPTPlanLabel } from "../../chatgpt/helpers";
import { ChatGPTAccountModals } from "../../chatgpt/components/ChatGPTAccountModals";
import { createFreeKitApi, hubBridgeApi, hubPoolApi } from "./api";
import { BrowserBridgeModal, type BridgeModalTab } from "./BrowserBridgeModal";
import { BulkActionBar } from "./BulkActionBar";
import { CloudflareDetectModal } from "./CloudflareDetectModal";
import { GeminiAccountImportModal } from "./GeminiAccountImportModal";
import {
  FREE_MIRROR_PROVIDERS,
  FREE_PROVIDER_IDS,
  formatCooldownCountdown,
  formatPortalHost,
  getFreeProviderMeta,
  isFreeProviderId,
  isPerAccountProxyProviderId,
  navigateFreeRoute,
  useActiveFreeProvider,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { ImportKeysModal } from "./ImportKeysModal";
import { KeyDetailPane, type GeminiAccountPatch, type UnifiedKeyItem } from "./KeyDetailPane";
import {
  formatClaudeQuotaWindow,
  isClaudeAccountCooling,
  isGeminiAccountCooling,
} from "./overviewMetrics";
import { OAuthPKCEModal } from "./OAuthPKCEModal";
import { ProxyAssignModal, accountSelectionKey } from "./ProxyAssignModal";
import type { ProxyAssignAccountItem } from "./proxyAssign";
import {
  freekitStatusTone,
  getFreeKitStatusKey,
  getProviderMark,
  ProviderTabBar,
  type ProviderTabSelection,
} from "./ProviderTabBar";
import type {
  FreeKitKeyPatch,
  FreeKitKeyTestResult,
  FreeKitKeyView,
  FreeMirrorProviderId,
  FreeProviderId,
  ProxyAssignMode,
  SharedProxyProfile,
} from "./types";

function formatFreeKeyUsage(k: FreeKitKeyView, locale: string): string {
  if (k.daily_used !== undefined && k.daily_limit !== undefined && k.daily_limit > 0) {
    return `${formatNumber(k.daily_used, locale)} / ${formatNumber(k.daily_limit, locale)}`;
  }
  if (k.rpm_used !== undefined && k.rpm_limit !== undefined && k.rpm_limit > 0) {
    return `${formatNumber(k.rpm_used, locale)} / ${formatNumber(k.rpm_limit, locale)} RPM`;
  }
  if (k.active_slots !== undefined && k.max_concurrency !== undefined && k.max_concurrency > 0) {
    return `${formatNumber(k.active_slots, locale)} / ${formatNumber(k.max_concurrency, locale)} slots`;
  }
  if (k.tier_info) return k.tier_info;
  return `${formatNumber(k.requests ?? 0, locale)} req`;
}

type KeysStatusFilter = "all" | "healthy" | "attention" | "error";

function isOpaqueHexHash(raw: string): boolean {
  const s = raw.trim();
  return s.length >= 16 && /^[a-f0-9-]+$/i.test(s);
}

function classifyItemFilterBucket(status: string): Exclude<KeysStatusFilter, "all"> {
  const s = status.toLowerCase();
  if (s === "ok" || s === "active" || s === "healthy") return "healthy";
  if (s === "capped" || s === "cooling" || s === "cooldown" || s === "rate_limited" || s === "degraded") {
    return "attention";
  }
  return "error";
}

function buildClaudeKeyItem(
  acc: ClaudeAccount,
  nowMs: number,
  locale: string,
  t: (k: string, ...args: Array<string | number>) => string,
): UnifiedKeyItem {
  const w5h = acc.usage?.windows?.["5h"];
  const w7d = acc.usage?.windows?.["7d"];
  const q5h = formatClaudeQuotaWindow(w5h, nowMs);
  const q7d = formatClaudeQuotaWindow(w7d, nowMs);
  const usageText =
    q5h.hasData || q7d.hasData
      ? `5h ${q5h.displayUtilization !== null ? formatPercent(q5h.displayUtilization) : "—"} · 7d ${q7d.displayUtilization !== null ? formatPercent(q7d.displayUtilization) : "—"}`
      : t("claude.accounts.modelsCount", formatNumber((acc.models ?? []).length, locale));
  const capped = q5h.isCapped || q7d.isCapped;
  const cooling = isClaudeAccountCooling(acc, nowMs);
  const resetCandidates = [w5h?.resets_at, w7d?.resets_at].filter(
    (v): v is number => typeof v === "number" && Number.isFinite(v) && v > 0,
  );
  const futureResetSec = resetCandidates.filter((sec) => sec * 1000 > nowMs).sort((a, b) => a - b)[0];
  const primaryResetSec = futureResetSec ?? resetCandidates[0];
  const resetTs = futureResetSec ? new Date(futureResetSec * 1000).toISOString() : undefined;
  const resetLabel = primaryResetSec ? formatShortDate(primaryResetSec, locale) : undefined;
  const baseStatus =
    acc.status === "expired"
      ? "invalid"
      : acc.status === "disabled" || acc.status === "invalid"
        ? acc.status
        : capped
          ? "capped"
          : cooling
            ? "cooling"
            : acc.status === "active"
              ? "ok"
              : acc.status || "unknown";
  return {
    uid: `claude:${acc.email}`,
    providerId: "claude",
    id: acc.email,
    name: acc.email,
    masked: acc.org_uuid ? `${acc.org_uuid.slice(0, 12)}…` : "sessionKey",
    group: formatClaudePlan(acc.subscription_plan),
    status: baseStatus,
    usageText,
    usageCritical: capped,
    resetLabel,
    cooldownUntil: resetTs,
    claudeAccount: acc,
  };
}

function buildGeminiKeyItem(acc: GeminiCookieAccount, nowMs: number, locale: string): UnifiedKeyItem {
  const cooling = isGeminiAccountCooling(acc, nowMs);
  const geminiCooldownIso =
    typeof acc.cooldown_until === "number" && Number.isFinite(acc.cooldown_until) && acc.cooldown_until > 0
      ? new Date(acc.cooldown_until < 1e12 ? acc.cooldown_until * 1000 : acc.cooldown_until).toISOString()
      : undefined;
  return {
    uid: `gemini:${acc.id}`,
    providerId: "gemini",
    id: String(acc.id),
    name: acc.label,
    masked: acc.sapisid_tail ? `…${acc.sapisid_tail}` : "web session",
    group: "Web Cookie",
    status:
      acc.status === "disabled"
        ? "disabled"
        : acc.health === "dead"
          ? "error"
          : cooling
            ? "cooling"
            : acc.health === "ok"
              ? "ok"
              : "pending",
    usageText: `${formatNumber(acc.cookie_count, locale)} cookies`,
    cooldownUntil: geminiCooldownIso,
    geminiAccount: acc,
  };
}

function buildCodeBuddyKeyItem(acc: CodeBuddyAccount, locale: string): UnifiedKeyItem {
  const quota = summarizeCodeBuddyQuota(acc.quota);
  const usageText = quota.hasData
    ? quota.total > 0
      ? `${formatNumber(quota.remaining, locale)}/${formatNumber(quota.total, locale)}`
      : `${quota.pct}%`
    : `${formatNumber(acc.total_requests, locale)} req`;
  const resetLabel =
    acc.expires_at && acc.expires_at > 0 ? formatShortDate(acc.expires_at, locale) : undefined;
  return {
    uid: `codebuddy:${acc.id}`,
    providerId: "codebuddy",
    id: acc.id,
    name: acc.name || acc.email || acc.id,
    masked: acc.credential_masked,
    group: `${acc.region === "cn" ? "CN" : "INTL"}${acc.quota?.plan ? ` · ${acc.quota.plan}` : ""}`,
    status: !acc.enabled ? "disabled" : acc.status === "active" ? "ok" : acc.status || "unknown",
    usageText,
    resetLabel,
    cooldownUntil: acc.cooldown_until,
    codebuddyAccount: acc,
  };
}

function buildChatGPTKeyItem(acc: ChatGPTAccount, locale: string): UnifiedKeyItem {
  const st = acc.status.toLowerCase();
  const resetLabel =
    acc.expires_at && acc.expires_at > 0 ? formatShortDate(acc.expires_at, locale) : undefined;
  return {
    uid: `chatgpt:${acc.id}`,
    providerId: "chatgpt",
    id: acc.id,
    name: acc.email || acc.name || acc.id,
    masked: acc.token_masked,
    group: formatChatGPTPlanLabel(acc.plan),
    status: !acc.enabled ? "disabled" : st === "active" ? "ok" : st,
    usageText: `${formatNumber(acc.total_requests, locale)} req`,
    resetLabel,
    chatgptAccount: acc,
  };
}

function buildFreeKeyItem(providerId: FreeMirrorProviderId, k: FreeKitKeyView, locale: string): UnifiedKeyItem {
  const meta = getFreeProviderMeta(providerId);
  const rawGroup = (k.quota_group ?? "").trim();
  const cleanGroup =
    rawGroup && !isOpaqueHexHash(rawGroup)
      ? rawGroup
      : k.tier_info?.trim() || meta.shortName;
  return {
    uid: `${providerId}:${k.id}`,
    providerId,
    id: k.id,
    name: k.name || k.id,
    masked: k.masked_key,
    group: cleanGroup,
    status: !k.enabled ? "disabled" : k.status || "ok",
    usageText: formatFreeKeyUsage(k, locale),
    cooldownUntil: k.cooldown_until,
    cooldownSec: k.cooldown_remaining_sec,
    freeKey: k,
  };
}

export function UnifiedKeysPage({
  initialProvider,
  onNavigate,
}: {
  initialProvider?: string;
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
}) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();

  const [activeProvider, setActiveProvider] = useActiveFreeProvider(initialProvider);
  const [tabSelection, setTabSelection] = useState<ProviderTabSelection>(() =>
    initialProvider && isFreeMirrorProviderId(initialProvider)
      ? (initialProvider as FreeMirrorProviderId)
      : "all",
  );

  useEffect(() => {
    if (initialProvider && isFreeMirrorProviderId(initialProvider)) {
      const pid = initialProvider as FreeMirrorProviderId;
      setTabSelection(pid);
      setActiveProvider(pid);
    }
    if (typeof window !== "undefined") {
      const hashQuery = window.location.hash.split("?")[1] ?? "";
      const params = new URLSearchParams(hashQuery);
      if (params.get("oauth") === "1" && (initialProvider === "openrouter" || params.get("provider") === "openrouter")) {
        setTabSelection("openrouter");
        setActiveProvider("openrouter");
        setOauthOpen(true);
      }
      if (params.get("oauth") === "1" && (initialProvider === "codebuddy" || params.get("provider") === "codebuddy")) {
        setTabSelection("codebuddy");
        setActiveProvider("codebuddy");
        setCbOauthOpen(true);
      }
    }
  }, [initialProvider, setActiveProvider]);

  const [keysByProvider, setKeysByProvider] = useState<Partial<Record<string, FreeKitKeyView[]>>>({});
  const [claudeAccounts, setClaudeAccounts] = useState<ClaudeAccount[]>([]);
  const [geminiAccounts, setGeminiAccounts] = useState<GeminiCookieAccount[]>([]);
  const [geminiProxies, setGeminiProxies] = useState<GeminiProxyItem[]>([]);
  const [codebuddyAccounts, setCodebuddyAccounts] = useState<CodeBuddyAccount[]>([]);
  const [appealCodeBuddyTarget, setAppealCodeBuddyTarget] = useState<CodeBuddyAccount | null>(null);
  const [chatgptAccounts, setChatgptAccounts] = useState<ChatGPTAccount[]>([]);
  const [proxies, setProxies] = useState<SharedProxyProfile[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<KeysStatusFilter>("all");
  const [collapsedProviders, setCollapsedProviders] = useState<Record<string, boolean>>({});
  const [selectedUid, setSelectedUid] = useState("");
  const [nowMs, setNowMs] = useState(() => Date.now());

  const [busyAction, setBusyAction] = useState("");
  const [testingAll, setTestingAll] = useState(false);
  const [testResults, setTestResults] = useState<Record<string, FreeKitKeyTestResult>>({});

  const [importOpen, setImportOpen] = useState(false);
  const [geminiImportOpen, setGeminiImportOpen] = useState(false);
  const [oauthOpen, setOauthOpen] = useState(false);
  const [cfDetectOpen, setCfDetectOpen] = useState(false);
  const [cbOauthOpen, setCbOauthOpen] = useState(false);
  const [cbAddOpen, setCbAddOpen] = useState(false);
  const [cbImportOpen, setCbImportOpen] = useState(false);
  const [cgOauthOpen, setCgOauthOpen] = useState(false);
  const [cgImportOpen, setCgImportOpen] = useState(false);
  const [cgSourcesOpen, setCgSourcesOpen] = useState(false);
  const [bridgePaired, setBridgePaired] = useState(false);
  const [bridgeModal, setBridgeModal] = useState<{ open: boolean; tab: BridgeModalTab }>({
    open: false,
    tab: "extension",
  });
  const [revealTarget, setRevealTarget] = useState<UnifiedKeyItem | null>(null);
  const [revealing, setRevealing] = useState(false);
  const [revealedSecret, setRevealedSecret] = useState<{ label: string; secret: string } | null>(null);
  const [exportOpen, setExportOpen] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<UnifiedKeyItem | null>(null);
  const [deleteInvalidOpen, setDeleteInvalidOpen] = useState(false);
  const [selection, setSelection] = useState<{ tab: ProviderTabSelection; uids: string[] }>({
    tab: tabSelection,
    uids: [],
  });
  const checkedUids = selection.tab === tabSelection ? selection.uids : [];
  const setCheckedUids = (update: string[] | ((previous: string[]) => string[])) => {
    setSelection((previous) => {
      const current = previous.tab === tabSelection ? previous.uids : [];
      return { tab: tabSelection, uids: typeof update === "function" ? update(current) : update };
    });
  };
  const [bulkAssignModal, setBulkAssignModal] = useState<{
    open: boolean;
    initialMode: ProxyAssignMode;
  }>({ open: false, initialMode: "one_to_one" });

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setLoadError("");
      try {
        const results = await Promise.allSettled([
          claudeApi.listAccounts(),
          listGeminiCookies(),
          listGeminiProxies(),
          codebuddyApi.listAccounts(signal),
          chatgptApi.listAccounts(),
          hubPoolApi.getProxies(signal),
          hubBridgeApi.getStatus(signal),
          ...FREE_PROVIDER_IDS.map((pid) => createFreeKitApi(pid).listKeys(signal)),
        ]);

        if (signal?.aborted) return;

        const [
          claudeRes,
          geminiRes,
          geminiProxiesRes,
          codebuddyRes,
          chatgptRes,
          proxiesRes,
          bridgeRes,
          ...freeResults
        ] = results;
        const sources = [
          "Claude", "Gemini", "Gemini proxies", "CodeBuddy", "ChatGPT", "Proxies", "Bridge", ...FREE_PROVIDER_IDS,
        ];
        const errors = results.flatMap((result, index) => {
          if (result.status === "fulfilled") return [];
          const reason: unknown = result.reason;
          return [`${sources[index] ?? t("status.error")}: ${reason instanceof Error ? reason.message : t("status.error")}`];
        });
        if (errors.length) setLoadError(errors.join("; "));

        if (claudeRes.status === "fulfilled") {
          setClaudeAccounts(claudeRes.value.accounts ?? []);
        }
        if (geminiRes.status === "fulfilled") {
          setGeminiAccounts(geminiRes.value.items ?? []);
        }
        if (geminiProxiesRes.status === "fulfilled") {
          setGeminiProxies(geminiProxiesRes.value.items ?? []);
        }
        if (codebuddyRes.status === "fulfilled") {
          setCodebuddyAccounts(codebuddyRes.value.accounts ?? []);
        }
        if (chatgptRes.status === "fulfilled") {
          setChatgptAccounts(chatgptRes.value.accounts ?? []);
        }
        if (proxiesRes.status === "fulfilled") {
          setProxies(proxiesRes.value);
        }
        if (bridgeRes.status === "fulfilled") {
          setBridgePaired(Boolean(bridgeRes.value.paired));
        }

        const nextKeys: Partial<Record<string, FreeKitKeyView[]>> = {};
        FREE_PROVIDER_IDS.forEach((pid, idx) => {
          const item = freeResults[idx];
          if (item && item.status === "fulfilled") {
            nextKeys[pid] = item.value;
          }
        });
        setKeysByProvider((previous) => ({ ...previous, ...nextKeys }));
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        pushToast(msg, "bad");
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [pushToast, t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  // Refresh key list when returning from the Extension Popup or a portal tab.
  useEffect(() => {
    let lastFocusRefresh = Date.now();
    const onFocus = () => {
      if (Date.now() - lastFocusRefresh < 3000) return;
      lastFocusRefresh = Date.now();
      void load();
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [load]);

  useEffect(() => {
    const timer = window.setInterval(() => {
      if (!document.hidden) setNowMs(Date.now());
    }, 1000);
    return () => window.clearInterval(timer);
  }, []);

  const handleCloseOAuthPkce = useCallback(() => setOauthOpen(false), []);
  const handleCloseBridgeModal = useCallback(
    () => setBridgeModal((prev) => ({ ...prev, open: false })),
    [],
  );
  const handleCloseCbOAuth = useCallback(() => setCbOauthOpen(false), []);
  const handleCloseCbAdd = useCallback(() => setCbAddOpen(false), []);
  const handleCloseCbImport = useCallback(() => setCbImportOpen(false), []);
  const handleCloseCgOAuth = useCallback(() => setCgOauthOpen(false), []);
  const handleCloseCgImport = useCallback(() => setCgImportOpen(false), []);
  const handleCloseCgSources = useCallback(() => setCgSourcesOpen(false), []);
  const handleReloadAfterModal = useCallback(async () => {
    await load();
  }, [load]);

  const allItems = useMemo<UnifiedKeyItem[]>(() => {
    const list: UnifiedKeyItem[] = [];
    for (const acc of claudeAccounts) {
      list.push(buildClaudeKeyItem(acc, nowMs, locale, t));
    }
    for (const acc of geminiAccounts) {
      list.push(buildGeminiKeyItem(acc, nowMs, locale));
    }
    for (const acc of codebuddyAccounts) {
      list.push(buildCodeBuddyKeyItem(acc, locale));
    }
    for (const acc of chatgptAccounts) {
      list.push(buildChatGPTKeyItem(acc, locale));
    }
    for (const pid of FREE_PROVIDER_IDS) {
      for (const k of keysByProvider[pid] ?? []) {
        list.push(buildFreeKeyItem(pid, k, locale));
      }
    }
    return list;
  }, [chatgptAccounts, claudeAccounts, codebuddyAccounts, geminiAccounts, keysByProvider, locale, nowMs, t]);

  const counts = useMemo<Partial<Record<ProviderTabSelection, number>>>(() => {
    const out: Partial<Record<ProviderTabSelection, number>> = {
      all: allItems.length,
      claude: claudeAccounts.length,
      gemini: geminiAccounts.length,
      codebuddy: codebuddyAccounts.length,
      chatgpt: chatgptAccounts.length,
    };
    for (const pid of FREE_PROVIDER_IDS) {
      out[pid] = (keysByProvider[pid] ?? []).length;
    }
    return out;
  }, [
    allItems.length,
    chatgptAccounts.length,
    claudeAccounts.length,
    codebuddyAccounts.length,
    geminiAccounts.length,
    keysByProvider,
  ]);

  const statuses = useMemo<Partial<Record<FreeMirrorProviderId, string>>>(() => {
    const derive = (items: readonly UnifiedKeyItem[]): string => {
      if (items.length === 0) return "disabled";
      if (items.every((i) => freekitStatusTone(i.status) === "neutral")) return "disabled";
      if (items.some((i) => freekitStatusTone(i.status) === "ok")) return "ok";
      if (items.some((i) => freekitStatusTone(i.status) === "warn")) return "warn";
      return "bad";
    };
    return {
      claude: derive(allItems.filter((i) => i.providerId === "claude")),
      gemini: derive(allItems.filter((i) => i.providerId === "gemini")),
      codebuddy: derive(allItems.filter((i) => i.providerId === "codebuddy")),
      chatgpt: derive(allItems.filter((i) => i.providerId === "chatgpt")),
      openrouter: derive(allItems.filter((i) => i.providerId === "openrouter")),
      cloudflare: derive(allItems.filter((i) => i.providerId === "cloudflare")),
      "nvidia-nim": derive(allItems.filter((i) => i.providerId === "nvidia-nim")),
    };
  }, [allItems]);

  const tabScopedItems = useMemo(
    () => (tabSelection === "all" ? allItems : allItems.filter((item) => item.providerId === tabSelection)),
    [allItems, tabSelection],
  );

  const statusCounts = useMemo(() => {
    let healthy = 0;
    let attention = 0;
    let error = 0;
    for (const item of tabScopedItems) {
      const bucket = classifyItemFilterBucket(item.status);
      if (bucket === "healthy") healthy += 1;
      else if (bucket === "attention") attention += 1;
      else error += 1;
    }
    return { all: tabScopedItems.length, healthy, attention, error };
  }, [tabScopedItems]);

  const filteredItems = useMemo(() => {
    const q = search.trim().toLowerCase();
    return tabScopedItems.filter((item) => {
      if (statusFilter !== "all" && classifyItemFilterBucket(item.status) !== statusFilter) {
        return false;
      }
      if (!q) return true;
      return (
        item.name.toLowerCase().includes(q) ||
        item.masked.toLowerCase().includes(q) ||
        item.group.toLowerCase().includes(q) ||
        item.providerId.toLowerCase().includes(q)
      );
    });
  }, [search, statusFilter, tabScopedItems]);

  const groupedByProvider = useMemo(() => {
    if (tabSelection !== "all") return [];
    const byPid = new Map<FreeMirrorProviderId, UnifiedKeyItem[]>();
    for (const item of filteredItems) {
      const arr = byPid.get(item.providerId) ?? [];
      arr.push(item);
      byPid.set(item.providerId, arr);
    }
    return FREE_MIRROR_PROVIDERS.map((meta) => ({
      meta,
      items: byPid.get(meta.id) ?? [],
    })).filter((g) => g.items.length > 0);
  }, [filteredItems, tabSelection]);

  const allGroupsCollapsed =
    groupedByProvider.length > 0 &&
    groupedByProvider.every((g) => Boolean(collapsedProviders[g.meta.id]));

  const toggleProviderGroup = (pid: FreeMirrorProviderId) => {
    setCollapsedProviders((prev) => ({ ...prev, [pid]: !prev[pid] }));
  };

  const toggleAllProviderGroups = () => {
    if (allGroupsCollapsed) {
      setCollapsedProviders({});
      return;
    }
    const next: Record<string, boolean> = {};
    for (const g of groupedByProvider) {
      next[g.meta.id] = true;
    }
    setCollapsedProviders(next);
  };

  const selectedItem = useMemo(() => {
    if (filteredItems.length === 0) return null;
    return filteredItems.find((i) => i.uid === selectedUid) ?? filteredItems[0] ?? null;
  }, [filteredItems, selectedUid]);

  const checkedUidSet = useMemo(() => new Set(checkedUids), [checkedUids]);
  const allFilteredChecked =
    filteredItems.length > 0 && filteredItems.every((item) => checkedUidSet.has(item.uid));

  const toggleRowCheck = (uid: string) => {
    setCheckedUids((prev) =>
      prev.includes(uid) ? prev.filter((id) => id !== uid) : [...prev, uid],
    );
  };

  const toggleCheckAllFiltered = () => {
    if (allFilteredChecked) {
      const visible = new Set(filteredItems.map((i) => i.uid));
      setCheckedUids((prev) => prev.filter((id) => !visible.has(id)));
    } else {
      const next = new Set(checkedUids);
      for (const item of filteredItems) {
        next.add(item.uid);
      }
      setCheckedUids(Array.from(next));
    }
  };

  const assignableAccounts = useMemo<ProxyAssignAccountItem[]>(() => {
    const proxyNameById = new Map<string, string>();
    const proxyByUrl = new Map<string, SharedProxyProfile>();
    for (const px of proxies) {
      proxyNameById.set(px.id, px.name || px.masked_url || px.url);
      for (const candidate of [px.masked_url, px.url]) {
        const norm = candidate ? normalizeProxyMatchUrl(candidate) : "";
        if (norm && !proxyByUrl.has(norm)) {
          proxyByUrl.set(norm, px);
        }
      }
    }
    const geminiProxyById = new Map<number, GeminiProxyItem>();
    for (const gp of geminiProxies) {
      geminiProxyById.set(gp.id, gp);
    }

    return allItems
      .filter((item) => isPerAccountProxyProviderId(item.providerId))
      .map((item) => {
        if (item.providerId === "claude" && item.claudeAccount) {
          const pid = (item.claudeAccount.proxy_id ?? "").trim();
          return {
            providerId: "claude",
            accountId: item.id,
            accountName: item.name,
            currentProxyId: pid,
            currentProxyName: pid ? (proxyNameById.get(pid) ?? pid) : "",
          };
        }
        if (item.providerId === "gemini" && item.geminiAccount) {
          let curId = "";
          let curName = "";
          const gpid = item.geminiAccount.proxy_id ?? 0;
          if (gpid > 0) {
            const gp = geminiProxyById.get(gpid);
            const matched = gp ? proxyByUrl.get(normalizeProxyMatchUrl(gp.url)) : undefined;
            if (matched) {
              curId = matched.id;
              curName = matched.name || matched.masked_url || matched.url;
            } else {
              curId = "gemini-local";
              curName = item.geminiAccount.proxy_name || gp?.name || `#${gpid}`;
            }
          }
          return {
            providerId: "gemini",
            accountId: item.id,
            accountName: item.name,
            currentProxyId: curId,
            currentProxyName: curName,
          };
        }
        if (item.providerId === "chatgpt" && item.chatgptAccount) {
          let curId = "";
          let curName = "";
          const rawProxy = (item.chatgptAccount.proxy ?? "").trim();
          if (rawProxy) {
            const matched = proxyByUrl.get(normalizeProxyMatchUrl(rawProxy));
            if (matched) {
              curId = matched.id;
              curName = matched.name || matched.masked_url || matched.url;
            } else {
              curId = "chatgpt-local";
              curName = rawProxy;
            }
          }
          return {
            providerId: "chatgpt",
            accountId: item.id,
            accountName: item.name,
            currentProxyId: curId,
            currentProxyName: curName,
          };
        }
        if (item.providerId === "codebuddy" && item.codebuddyAccount) {
          let curId = "";
          let curName = "";
          const rawProxy = (item.codebuddyAccount.proxy ?? "").trim();
          if (rawProxy) {
            const matched = proxyByUrl.get(normalizeProxyMatchUrl(rawProxy));
            if (matched) {
              curId = matched.id;
              curName = matched.name || matched.masked_url || matched.url;
            } else {
              curId = "codebuddy-local";
              curName = rawProxy;
            }
          }
          return {
            providerId: "codebuddy",
            accountId: item.id,
            accountName: item.name,
            currentProxyId: curId,
            currentProxyName: curName,
          };
        }
        const pid = (item.freeKey?.proxy_id ?? "").trim();
        return {
          providerId: item.providerId,
          accountId: item.id,
          accountName: item.name,
          currentProxyId: pid,
          currentProxyName: pid ? (proxyNameById.get(pid) ?? pid) : "",
        };
      });
  }, [allItems, proxies, geminiProxies]);

  const proxyNameByUid = useMemo(() => {
    const map = new Map<string, string>();
    for (const acc of assignableAccounts) {
      if (acc.currentProxyName) {
        map.set(`${acc.providerId}:${acc.accountId}`, acc.currentProxyName);
      }
    }
    return map;
  }, [assignableAccounts]);

  const checkedAccountKeys = useMemo(
    () =>
      allItems
        .filter((item) => checkedUidSet.has(item.uid) && isPerAccountProxyProviderId(item.providerId))
        .map((item) => accountSelectionKey(item.providerId, item.id)),
    [allItems, checkedUidSet],
  );

  const handleTabChange = (next: ProviderTabSelection) => {
    if (next !== tabSelection) setSelection({ tab: next, uids: [] });
    setTabSelection(next);
    if (next !== "all") {
      setActiveProvider(next);
    }
  };

  const focusProvider: FreeMirrorProviderId =
    tabSelection === "all" ? activeProvider : tabSelection;
  const focusMeta = getFreeProviderMeta(focusProvider);

  const handleTestAll = async () => {
    setTestingAll(true);
    try {
      const tasks: Array<Promise<{ total: number; healthy: number }>> = [];
      const targetPids: FreeProviderId[] =
        tabSelection === "all"
          ? [...FREE_PROVIDER_IDS]
          : isFreeProviderId(tabSelection)
            ? [tabSelection]
            : [];
      for (const pid of targetPids) {
        tasks.push(createFreeKitApi(pid).testAllKeys());
      }
      if (tabSelection === "chatgpt" || (tabSelection === "all" && chatgptAccounts.length > 0)) {
        tasks.push(chatgptApi.testAllAccounts());
      }
      if (tabSelection === "codebuddy" || (tabSelection === "all" && codebuddyAccounts.length > 0)) {
        tasks.push(codebuddyApi.testAllAccounts());
      }
      if (tabSelection === "claude" || (tabSelection === "all" && claudeAccounts.length > 0)) {
        tasks.push(
          (async () => {
            const settled = await Promise.allSettled(
              claudeAccounts.map((acc) => claudeApi.refreshAccount(acc.email)),
            );
            const healthy = settled.filter((r) => r.status === "fulfilled").length;
            return { total: claudeAccounts.length, healthy };
          })(),
        );
      }
      if (tabSelection === "gemini" || (tabSelection === "all" && geminiAccounts.length > 0)) {
        const enabledGemini = geminiAccounts.filter((acc) => acc.status !== "disabled");
        if (enabledGemini.length > 0) {
          tasks.push(
            (async () => {
              const settled = await Promise.allSettled(
                enabledGemini.map((acc) => checkGeminiCookie(acc.id)),
              );
              const healthy = settled.filter((r) => r.status === "fulfilled" && r.value.ok).length;
              return { total: enabledGemini.length, healthy };
            })(),
          );
        }
      }

      let totalTested = 0;
      let totalHealthy = 0;
      const results = await Promise.allSettled(tasks);
      for (const r of results) {
        if (r.status === "fulfilled") {
          totalTested += r.value.total ?? 0;
          totalHealthy += r.value.healthy ?? 0;
        }
      }
      await load();
      const failure = results.find((result) => result.status === "rejected");
      if (failure?.status === "rejected") throw failure.reason;
      pushToast(t("freekit.keys.testAllDone", totalTested, totalHealthy), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setTestingAll(false);
    }
  };

  const handleRefreshAllCodeBuddyQuotas = async () => {
    setBusyAction("quota-all");
    try {
      const res = await codebuddyApi.refreshAllQuotas();
      pushToast(t("freekit.keys.quotaRefreshAllDone", (res.accounts ?? []).length), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleCheckinAllCodeBuddy = async () => {
    setBusyAction("checkin-all");
    try {
      const res = await codebuddyApi.checkinAll();
      pushToast(t("freekit.keys.checkinAllDone", (res.accounts ?? []).length), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleDeleteInvalidConfirm = async () => {
    setBusyAction("delete-invalid");
    try {
      if (tabSelection === "claude") {
        const res = await claudeApi.deleteExpired();
        pushToast(t("freekit.keys.claudeDeleteExpiredDone", res.removed), "ok");
      } else if (tabSelection === "gemini") {
        const dead = geminiAccounts.filter((acc) => acc.health === "dead");
        const settled = await Promise.allSettled(dead.map((acc) => deleteGeminiCookie(acc.id)));
        const removed = settled.filter((r) => r.status === "fulfilled").length;
        pushToast(t("freekit.keys.geminiDeleteInvalidDone", removed), "ok");
      } else if (tabSelection === "chatgpt") {
        const res = await chatgptApi.deleteInvalidAccounts();
        pushToast(t("chatgpt.accounts.deleteInvalidDone", res.removed), "ok");
      } else if (tabSelection === "codebuddy") {
        const res = await codebuddyApi.deleteInvalidAccounts();
        pushToast(t("codebuddy.accounts.deleteInvalidDone", res.removed), "ok");
      } else {
        const tasks: Array<Promise<{ removed: number }>> = [];
        const targetPids: FreeProviderId[] =
          tabSelection === "all"
            ? [...FREE_PROVIDER_IDS]
            : isFreeProviderId(tabSelection)
              ? [tabSelection]
              : [];
        for (const pid of targetPids) {
          tasks.push(createFreeKitApi(pid).deleteInvalidKeys());
        }
        if (tabSelection === "all") {
          if (claudeAccounts.length > 0) tasks.push(claudeApi.deleteExpired());
          if (chatgptAccounts.length > 0) tasks.push(chatgptApi.deleteInvalidAccounts());
          if (codebuddyAccounts.length > 0) tasks.push(codebuddyApi.deleteInvalidAccounts());
          const deadGemini = geminiAccounts.filter((acc) => acc.health === "dead");
          if (deadGemini.length > 0) {
            tasks.push(
              (async () => {
                const settled = await Promise.allSettled(deadGemini.map((acc) => deleteGeminiCookie(acc.id)));
                return { removed: settled.filter((r) => r.status === "fulfilled").length };
              })(),
            );
          }
        }
        let removed = 0;
        const results = await Promise.allSettled(tasks);
        for (const r of results) {
          if (r.status === "fulfilled") removed += r.value.removed ?? 0;
        }
        const failure = results.find((result) => result.status === "rejected");
        if (failure?.status === "rejected") {
          await load();
          throw failure.reason;
        }
        pushToast(t("freekit.keys.deleteInvalidDone", removed), "ok");
      }
      setDeleteInvalidOpen(false);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleExportSubmit = async (password: string) => {
    const usedBypass = password === "" && !requireReauthForReveal;
    setExporting(true);
    try {
      if (tabSelection === "chatgpt") {
        const res = await chatgptApi.exportAccounts(password);
        const list = res.accounts ?? [];
        setExportOpen(false);
        const ok = await copyText(JSON.stringify(list, null, 2));
        pushToast(
          ok ? t("freekit.keys.exportCopied", list.length) : t("common.copyFailed"),
          ok ? "ok" : "bad",
        );
        return;
      }
      if (tabSelection === "codebuddy") {
        const res = await codebuddyApi.exportAccounts(password);
        const list = res.accounts ?? [];
        setExportOpen(false);
        const ok = await copyText(JSON.stringify(list, null, 2));
        pushToast(
          ok ? t("freekit.keys.exportCopied", list.length) : t("common.copyFailed"),
          ok ? "ok" : "bad",
        );
        return;
      }

      const lines: string[] = [];
      if (tabSelection === "claude" || tabSelection === "all") {
        if (claudeAccounts.length > 0) {
          const clRes = await claudeApi.exportAccounts(password);
          for (const acc of clRes.accounts ?? []) {
            if (acc.session_key) lines.push(`${acc.email}|${acc.session_key}`);
          }
        }
      }
      if (tabSelection === "all" && chatgptAccounts.length > 0) {
        const cgRes = await chatgptApi.exportAccounts(password);
        for (const acc of cgRes.accounts ?? []) {
          lines.push(JSON.stringify(acc));
        }
      }
      if (tabSelection === "all" && codebuddyAccounts.length > 0) {
        const cbRes = await codebuddyApi.exportAccounts(password);
        for (const acc of cbRes.accounts ?? []) {
          lines.push(JSON.stringify(acc));
        }
      }
      const targetPids: FreeProviderId[] =
        tabSelection === "all"
          ? [...FREE_PROVIDER_IDS]
          : isFreeProviderId(tabSelection)
            ? [tabSelection]
            : [];
      for (const pid of targetPids) {
        if ((keysByProvider[pid] ?? []).length === 0) continue;
        const res = await createFreeKitApi(pid).exportKeys(password);
        for (const item of res.keys ?? []) {
          if (!item.api_key) continue;
          const parts = [item.name || pid];
          if (item.account_id) parts.push(item.account_id);
          parts.push(item.api_key);
          if (item.note) parts.push(item.note);
          lines.push(parts.join("|"));
        }
      }
      setExportOpen(false);
      const ok = await copyText(lines.join("\n"));
      pushToast(
        ok ? t("freekit.keys.exportCopied", lines.length) : t("common.copyFailed"),
        ok ? "ok" : "bad",
      );
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setExportOpen(true);
      }
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setExporting(false);
    }
  };

  const handleRequestExport = () => {
    if (exporting) return;
    if (!requireReauthForReveal) {
      void handleExportSubmit("");
      return;
    }
    setExportOpen(true);
  };

  const handleSavePatch = async (
    providerId: FreeMirrorProviderId,
    keyId: string,
    patch: FreeKitKeyPatch,
  ) => {
    if (!isFreeProviderId(providerId)) return;
    setBusyAction("save");
    try {
      const updated = await createFreeKitApi(providerId).updateKey(keyId, patch);
      setKeysByProvider((prev) => ({
        ...prev,
        [providerId]: (prev[providerId] ?? []).map((k) => (k.id === keyId ? updated : k)),
      }));
      pushToast(t("freekit.keys.detail.updated"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const executeRevealSecret = async (target: UnifiedKeyItem, password: string) => {
    const usedBypass = password === "" && !requireReauthForReveal;
    setRevealing(true);
    try {
      if (target.providerId === "codebuddy") {
        const res = await codebuddyApi.revealAccountSecret(target.id, password);
        const secret = res.api_key || res.access_token || res.refresh_token || "";
        setRevealTarget(null);
        setRevealedSecret({ label: target.name, secret });
        return;
      }
      if (target.providerId === "chatgpt") {
        const res = await chatgptApi.revealAccountSecret(target.id, password);
        const secret = res.access_token || res.refresh_token || "";
        setRevealTarget(null);
        setRevealedSecret({ label: target.name, secret });
        return;
      }
      if (!isFreeProviderId(target.providerId)) return;
      const res = await createFreeKitApi(target.providerId).revealKey(
        target.id,
        password,
      );
      const secret = res.api_key ?? res.key ?? res.secret ?? "";
      setRevealTarget(null);
      setRevealedSecret({ label: target.name, secret });
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setRevealTarget(target);
      }
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setRevealing(false);
    }
  };

  const handleRequestRevealSecret = (item: UnifiedKeyItem) => {
    if (revealing) return;
    if (!requireReauthForReveal) {
      void executeRevealSecret(item, "");
      return;
    }
    setRevealTarget(item);
  };

  const handleRevealSubmit = async (password: string) => {
    if (!revealTarget) return;
    await executeRevealSecret(revealTarget, password);
  };

  const handleTestKey = async (item: UnifiedKeyItem) => {
    setBusyAction("test");
    try {
      if (item.providerId === "codebuddy") {
        const res = await codebuddyApi.testAccount(item.id);
        setTestResults((prev) => ({ ...prev, [item.uid]: { ok: res.ok, latency_ms: res.latency_ms ?? 0, error: res.error } }));
        pushToast(
          res.ok
            ? t("codebuddy.accounts.testOk", res.models ?? 0)
            : t("codebuddy.accounts.testFail", res.error || t("status.error")),
          res.ok ? "ok" : "bad",
        );
        await load();
        return;
      }
      if (item.providerId === "chatgpt") {
        const res = await chatgptApi.testAccount(item.id);
        setTestResults((prev) => ({ ...prev, [item.uid]: { ok: res.ok, latency_ms: 0, error: res.error } }));
        pushToast(
          res.ok
            ? t("chatgpt.accounts.testOk", res.email || item.name)
            : t("chatgpt.accounts.testFail", res.error || t("status.error")),
          res.ok ? "ok" : "bad",
        );
        await load();
        return;
      }
      if (!isFreeProviderId(item.providerId)) return;
      const result = await createFreeKitApi(item.providerId).testKey(item.id);
      setTestResults((prev) => ({ ...prev, [item.uid]: result }));
      await load();
    } catch (err) {
      if (isFreeProviderId(item.providerId)) {
        setTestResults((prev) => ({
          ...prev,
          [item.uid]: {
            ok: false,
            latency_ms: 0,
            error: err instanceof Error ? err.message : t("status.error"),
          },
        }));
      } else {
        pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
      }
    } finally {
      setBusyAction("");
    }
  };

  const handleClearCooldown = async (item: UnifiedKeyItem) => {
    if (!isFreeProviderId(item.providerId)) return;
    setBusyAction("clear");
    try {
      await createFreeKitApi(item.providerId).clearCooldowns({ key_id: item.id });
      pushToast(t("freekit.keys.detail.cooldownCleared"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) return;
    setBusyAction("delete");
    try {
      if (deleteTarget.providerId === "claude") {
        await claudeApi.deleteAccount(deleteTarget.id);
      } else if (deleteTarget.providerId === "gemini") {
        await deleteGeminiCookie(Number(deleteTarget.id));
      } else if (deleteTarget.providerId === "codebuddy") {
        await codebuddyApi.deleteAccount(deleteTarget.id);
      } else if (deleteTarget.providerId === "chatgpt") {
        await chatgptApi.deleteAccount(deleteTarget.id);
      } else if (isFreeProviderId(deleteTarget.providerId)) {
        await createFreeKitApi(deleteTarget.providerId).deleteKey(deleteTarget.id);
      }
      setDeleteTarget(null);
      pushToast(t("freekit.keys.detail.deleted"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleSaveGemini = async (id: number, patch: GeminiAccountPatch) => {
    setBusyAction("save");
    try {
      await updateGeminiCookie(id, patch);
      pushToast(t("freekit.keys.detail.updated"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleCheckGemini = async (acc: GeminiCookieAccount) => {
    setBusyAction("gemini-check");
    try {
      const res = await checkGeminiCookie(acc.id);
      if (res.ok) {
        pushToast(t("gemini.accounts.checkDoneOk", acc.label, res.took_ms), "ok");
      } else {
        pushToast(t("gemini.accounts.checkDoneFail", acc.label, res.detail || "error"), "bad");
      }
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleRotateGemini = async (acc: GeminiCookieAccount) => {
    setBusyAction("gemini-rotate");
    try {
      const res = await rotateGeminiCookie(acc.id);
      if (res.ok) {
        pushToast(t("gemini.accounts.rotateDoneOk", acc.label), "ok");
      } else {
        pushToast(t("gemini.accounts.rotateDoneFail", acc.label, res.detail || "error"), "bad");
      }
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleRefreshClaude = async (email: string) => {
    setBusyAction("refresh");
    try {
      await claudeApi.refreshAccount(email);
      pushToast(t("claude.accounts.refreshDone", email), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleSaveClaudeProxy = async (email: string, proxyId: string) => {
    setBusyAction("save");
    try {
      const res = await claudeApi.updateAccountProxy(email, proxyId);
      setClaudeAccounts((prev) =>
        prev.map((acc) => (acc.email === email ? { ...acc, proxy_id: res.account.proxy_id ?? "" } : acc)),
      );
      pushToast(t("freekit.keys.claudeProxyUpdated"), "ok");
      const refreshedProxies = await hubPoolApi.getProxies();
      setProxies(refreshedProxies);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleSaveCodeBuddy = async (
    id: string,
    patch: { name?: string; region?: CodeBuddyRegion; enabled?: boolean; proxy?: string; proxyPoolId?: string },
  ) => {
    setBusyAction("save");
    try {
      const { proxyPoolId, ...rest } = patch;
      if (rest.proxy && isMaskedProxyUrl(rest.proxy)) throw new Error(t("freekit.keys.maskedProxyInvalid"));
      if (Object.keys(rest).length > 0) {
        await codebuddyApi.updateAccount(id, rest);
      }
      if (proxyPoolId === "__unassign__") {
        const result = await hubPoolApi.assignProxies({
          mode: "unassign",
          targets: [{ provider_id: "codebuddy", account_id: id }],
          only_unassigned: false,
          skip_unhealthy: false,
          dry_run: false,
        });
        if (result.applied_count !== 1) throw new Error(result.items[0]?.reason || "Proxy assignment was not applied");
      } else if (proxyPoolId) {
        const result = await hubPoolApi.assignProxies({
          mode: "single",
          target_proxy_id: proxyPoolId,
          targets: [{ provider_id: "codebuddy", account_id: id }],
          only_unassigned: false,
          skip_unhealthy: false,
          dry_run: false,
        });
        if (result.applied_count !== 1) throw new Error(result.items[0]?.reason || "Proxy assignment was not applied");
      }
      pushToast(t("freekit.keys.detail.updated"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleRefreshCodeBuddy = async (id: string) => {
    setBusyAction("refresh");
    try {
      await codebuddyApi.refreshAccountToken(id);
      pushToast(t("freekit.keys.detail.updated"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleRefreshQuotaCodeBuddy = async (id: string) => {
    setBusyAction("quota");
    try {
      const accName = codebuddyAccounts.find((a) => a.id === id)?.name || id;
      await codebuddyApi.refreshAccountQuota(id);
      pushToast(t("freekit.keys.codebuddyQuotaRefreshed", accName), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleCheckinCodeBuddy = async (id: string) => {
    setBusyAction("checkin");
    try {
      const accName = codebuddyAccounts.find((a) => a.id === id)?.name || id;
      await codebuddyApi.checkinAccount(id);
      pushToast(t("freekit.keys.codebuddyCheckedIn", accName), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleSaveChatGPT = async (
    id: string,
    patch: { name?: string; proxy?: string; proxyPoolId?: string; enabled?: boolean },
  ) => {
    setBusyAction("save");
    try {
      const { proxyPoolId, ...rest } = patch;
      if (rest.proxy && isMaskedProxyUrl(rest.proxy)) throw new Error(t("freekit.keys.maskedProxyInvalid"));
      if (Object.keys(rest).length > 0) {
        await chatgptApi.patchAccount(id, rest);
      }
      if (proxyPoolId === "__unassign__") {
        const result = await hubPoolApi.assignProxies({
          mode: "unassign",
          targets: [{ provider_id: "chatgpt", account_id: id }],
          only_unassigned: false,
          skip_unhealthy: false,
          dry_run: false,
        });
        if (result.applied_count !== 1) throw new Error(result.items[0]?.reason || "Proxy assignment was not applied");
      } else if (proxyPoolId) {
        const result = await hubPoolApi.assignProxies({
          mode: "single",
          target_proxy_id: proxyPoolId,
          targets: [{ provider_id: "chatgpt", account_id: id }],
          only_unassigned: false,
          skip_unhealthy: false,
          dry_run: false,
        });
        if (result.applied_count !== 1) throw new Error(result.items[0]?.reason || "Proxy assignment was not applied");
      }
      pushToast(t("freekit.keys.detail.updated"), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const handleRefreshChatGPT = async (id: string) => {
    setBusyAction("refresh");
    try {
      const res = await chatgptApi.refreshAccount(id);
      const existing = chatgptAccounts.find((a) => a.id === id);
      const label = res.account?.email || res.account?.name || existing?.email || existing?.name || id;
      pushToast(
        res.ok
          ? t("chatgpt.accounts.refreshOk", label)
          : t("chatgpt.accounts.refreshFail", res.error || t("status.error")),
        res.ok ? "ok" : "bad",
      );
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setBusyAction("");
    }
  };

  const jumpWorkspace = (section: "codebuddy" | "chatgpt", tab = "accounts") => {
    navigateFreeRoute(section, tab, undefined, onNavigate);
  };

  const jumpMirror = (pid: FreeMirrorProviderId, email?: string) => {
    if (isWebMirrorProviderId(pid)) {
      navigateFreeRoute(
        "free",
        "mirror",
        { provider: pid, ...(email ? { email } : {}) },
        onNavigate,
      );
      return;
    }
    navigateFreeRoute("hub", "playground", { provider: pid }, onNavigate);
  };

  const jumpLogs = (pid: FreeMirrorProviderId) => {
    navigateFreeRoute("free", "logs", { provider: pid }, onNavigate);
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <ProviderTabBar
        value={tabSelection}
        onChange={handleTabChange}
        includeAll
        counts={counts}
        statuses={statuses}
        trailing={
          <>
            <button
              type="button"
              onClick={() => setBridgeModal({ open: true, tab: "extension" })}
              className={`inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium ${
                bridgePaired ? "btn-soft-emerald" : "btn-secondary"
              }`}
            >
              <StatusBar tone={bridgePaired ? "ok" : "neutral"} size="xs" />
              <Plug className={`h-3.5 w-3.5 ${bridgePaired ? "" : "text-[var(--text-2)]"}`} strokeWidth={1.5} />
              <span className="hidden md:inline">
                {bridgePaired ? t("freekit.bridge.btnPaired") : t("freekit.bridge.btn")}
              </span>
            </button>

            <button
              type="button"
              onClick={() => setBridgeModal({ open: true, tab: "scan" })}
              title={t("freekit.bridge.scanBtn")}
              className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
            >
              <ScanSearch className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
              <span className="hidden lg:inline">{t("freekit.bridge.scanBtn")}</span>
            </button>

            {tabSelection === "openrouter" && (
              <button
                type="button"
                onClick={() => setOauthOpen(true)}
                className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
              >
                <Shield className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                <span>{t("freekit.keys.oauthBtn")}</span>
              </button>
            )}

            {tabSelection === "cloudflare" && (
              <button
                type="button"
                onClick={() => setCfDetectOpen(true)}
                className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
              >
                <Search className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                <span>{t("freekit.keys.cfDetectBtn")}</span>
              </button>
            )}

            {tabSelection !== "all" && (
              <a
                href={focusMeta.portalUrl}
                target="_blank"
                rel="noopener noreferrer"
                title={focusMeta.portalUrl}
                className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
              >
                <ExternalLink className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                <span className="hidden md:inline">{formatPortalHost(focusMeta.portalUrl)}</span>
              </a>
            )}

            <button
              type="button"
              disabled={loading}
              onClick={() => void load()}
              aria-label={t("common.refresh")}
              title={t("common.refresh")}
              className="btn-secondary inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
            </button>

            {tabSelection === "gemini" ? (
              <button
                type="button"
                onClick={() => setGeminiImportOpen(true)}
                className="btn-primary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
              >
                <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.keys.geminiAddAccount")}</span>
              </button>
            ) : tabSelection === "codebuddy" ? (
              <div className="inline-flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => setCbImportOpen(true)}
                  className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
                >
                  <Upload className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>{t("codebuddy.accounts.importButton")}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setCbAddOpen(true)}
                  className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
                >
                  <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>{t("codebuddy.accounts.addManual")}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setCbOauthOpen(true)}
                  className="btn-primary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
                >
                  <KeyRound className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>{t("codebuddy.accounts.oauthTitle")}</span>
                </button>
              </div>
            ) : tabSelection === "chatgpt" ? (
              <div className="inline-flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => setCgSourcesOpen(true)}
                  className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
                >
                  <Link2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>{t("chatgpt.sources.title")}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setCgImportOpen(true)}
                  className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
                >
                  <Upload className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>{t("chatgpt.accounts.addManual")}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setCgOauthOpen(true)}
                  className="btn-primary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
                >
                  <KeyRound className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>{t("chatgpt.accounts.oauthTitle")}</span>
                </button>
              </div>
            ) : (
              <button
                type="button"
                onClick={() => setImportOpen(true)}
                className="btn-primary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
              >
                <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.keys.importBtn")}</span>
              </button>
            )}
          </>
        }
      />

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
            <span className="truncate" title={loadError}>{loadError}</span>
          </span>
          <button
            type="button"
            onClick={() => void load()}
            className="inline-flex h-7 shrink-0 items-center rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--surface)] px-2 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      <div
        className={`flex-1 min-h-0 overflow-y-auto xl:overflow-hidden ${
          selectedItem
            ? "grid grid-cols-1 xl:grid-cols-[minmax(0,1.45fr)_minmax(340px,0.95fr)] gap-3"
            : "flex flex-col"
        }`}
      >
        <section className="panel-surface flex-1 flex min-h-[320px] flex-col overflow-hidden">
          <div className="shrink-0 flex flex-col gap-2 border-b border-[var(--border-1)] px-4 py-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2 min-w-0">
                <h2 className="text-sm font-semibold text-[var(--text-1)] tabular-nums shrink-0">
                  {t("freekit.keys.listTitle", formatNumber(filteredItems.length, locale))}
                </h2>

                <div className="seg-track inline-flex items-center rounded-[var(--r-md)] p-0.5 text-[11px]">
                  {(
                    [
                      { id: "all", label: t("freekit.keys.filterAll"), count: statusCounts.all },
                      { id: "healthy", label: t("freekit.keys.filterHealthy"), count: statusCounts.healthy },
                      { id: "attention", label: t("freekit.keys.filterAttention"), count: statusCounts.attention },
                      { id: "error", label: t("freekit.keys.filterError"), count: statusCounts.error },
                    ] as const
                  ).map((chip) => {
                    const active = statusFilter === chip.id;
                    return (
                      <button
                        key={chip.id}
                        type="button"
                        onClick={() => setStatusFilter(chip.id)}
                        className={`inline-flex items-center gap-1 rounded-[var(--r-sm)] px-2 py-0.5 whitespace-nowrap transition-colors ${
                          active ? "seg-tab-active font-semibold" : "seg-tab"
                        }`}
                      >
                        <span>{chip.label}</span>
                        <span className="font-mono text-[10px] text-[var(--text-3)] tabular-nums">
                          {formatNumber(chip.count, locale)}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {tabSelection === "all" && groupedByProvider.length > 1 && (
                <button
                  type="button"
                  onClick={toggleAllProviderGroups}
                  className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium shrink-0"
                >
                  {allGroupsCollapsed ? (
                    <ChevronsUpDown className="h-3.5 w-3.5" strokeWidth={1.5} />
                  ) : (
                    <ChevronsDownUp className="h-3.5 w-3.5" strokeWidth={1.5} />
                  )}
                  <span>
                    {allGroupsCollapsed ? t("freekit.keys.expandAll") : t("freekit.keys.collapseAll")}
                  </span>
                </button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div className="relative flex-1 min-w-[180px]">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
                  strokeWidth={1.5}
                />
                <input
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder={t("freekit.keys.searchPlaceholder")}
                  aria-label={t("freekit.keys.searchPlaceholder")}
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </div>

              <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  disabled={testingAll || loading || filteredItems.length === 0}
                  onClick={() => void handleTestAll()}
                  className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
                >
                  <Check className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>
                    {testingAll
                      ? t("freekit.keys.testingAll")
                      : tabSelection === "claude"
                        ? t("freekit.keys.claudeRefreshAll")
                        : t("freekit.keys.testAll")}
                  </span>
                </button>

                {tabSelection === "codebuddy" && (
                  <>
                    <button
                      type="button"
                      disabled={busyAction !== "" || codebuddyAccounts.length === 0}
                      onClick={() => void handleRefreshAllCodeBuddyQuotas()}
                      className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
                    >
                      <Gauge className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                      <span>{t("freekit.keys.quotaRefreshAll")}</span>
                    </button>
                    <button
                      type="button"
                      disabled={busyAction !== "" || codebuddyAccounts.length === 0}
                      onClick={() => void handleCheckinAllCodeBuddy()}
                      className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
                    >
                      <CalendarCheck2 className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                      <span>{t("freekit.keys.checkinAllBtn")}</span>
                    </button>
                  </>
                )}

                {proxies.length > 0 && assignableAccounts.length > 0 && (
                  <button
                    type="button"
                    onClick={() => setBulkAssignModal({ open: true, initialMode: "one_to_one" })}
                    className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
                  >
                    <Link2 className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                    <span>{t("freekit.keys.quickProxyBtn")}</span>
                  </button>
                )}

                <button
                  type="button"
                  disabled={busyAction !== "" || filteredItems.length === 0}
                  onClick={() => setDeleteInvalidOpen(true)}
                  className="btn-danger inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
                >
                  <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>
                    {tabSelection === "claude"
                      ? t("freekit.keys.claudeDeleteExpired")
                      : t("freekit.keys.deleteInvalid")}
                  </span>
                </button>

                {tabSelection !== "gemini" && (
                  <button
                    type="button"
                    disabled={filteredItems.length === 0 || exporting}
                    onClick={handleRequestExport}
                    className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
                  >
                    <Download className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                    <span>{t("freekit.keys.export")}</span>
                  </button>
                )}
              </div>
            </div>
          </div>

          <BulkActionBar
            selectedCount={checkedAccountKeys.length}
            onClear={() => setCheckedUids([])}
          >
            <button
              type="button"
              onClick={() => setBulkAssignModal({ open: true, initialMode: "one_to_one" })}
              className="btn-primary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
            >
              <Link2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.bulk.assignProxy")}</span>
            </button>
            <button
              type="button"
              onClick={() => setBulkAssignModal({ open: true, initialMode: "unassign" })}
              className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
            >
              <Unlink className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.bulk.unassignProxy")}</span>
            </button>
          </BulkActionBar>

          <div className="flex-1 min-h-0 overflow-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-2)] text-[11px] font-medium text-[var(--text-2)] whitespace-nowrap">
                  <th className="w-9 pl-3.5 pr-1 py-2">
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      aria-label={t("freekit.bulk.selectAll")}
                      disabled={filteredItems.length === 0}
                      checked={allFilteredChecked}
                      onChange={toggleCheckAllFiltered}
                    />
                  </th>
                  <th className="px-2.5 py-2">{t("freekit.keys.colName")}</th>
                  <th className="px-2.5 py-2">{t("freekit.keys.colPlan")}</th>
                  <th className="px-2.5 py-2">{t("freekit.keys.colProxy")}</th>
                  <th className="px-2.5 py-2">{t("freekit.keys.colStatus")}</th>
                  <th className="px-2.5 py-2 text-right">{t("freekit.keys.colUsage")}</th>
                  <th className="px-3.5 py-2 text-right">{t("freekit.keys.colReset")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {loading && filteredItems.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="px-4 py-8 text-center text-xs text-[var(--text-3)]">
                      {t("common.loading")}
                    </td>
                  </tr>
                ) : filteredItems.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="px-6 py-10 text-center">
                      <div className="mx-auto flex max-w-md flex-col items-center gap-3">
                        <div className="space-y-1">
                          <div className="text-sm font-semibold text-[var(--text-1)]">
                            {t("freekit.keys.emptyTitle")}
                          </div>
                          <p className="text-xs text-[var(--text-2)] leading-relaxed">
                            {t("freekit.keys.emptySub")}
                          </p>
                        </div>
                        <div className="flex flex-wrap items-center justify-center gap-2">
                          {tabSelection === "gemini" ? (
                            <button
                              type="button"
                              onClick={() => setGeminiImportOpen(true)}
                              className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                            >
                              <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
                              <span>{t("freekit.keys.geminiAddAccount")}</span>
                            </button>
                          ) : tabSelection === "codebuddy" ? (
                            <>
                              <button
                                type="button"
                                onClick={() => setCbOauthOpen(true)}
                                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                              >
                                <KeyRound className="h-3.5 w-3.5" strokeWidth={1.5} />
                                <span>{t("codebuddy.accounts.oauthTitle")}</span>
                              </button>
                              <button
                                type="button"
                                onClick={() => setCbAddOpen(true)}
                                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                              >
                                <Plus className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                                <span>{t("codebuddy.accounts.addManual")}</span>
                              </button>
                            </>
                          ) : tabSelection === "chatgpt" ? (
                            <>
                              <button
                                type="button"
                                onClick={() => setCgOauthOpen(true)}
                                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                              >
                                <KeyRound className="h-3.5 w-3.5" strokeWidth={1.5} />
                                <span>{t("chatgpt.accounts.oauthTitle")}</span>
                              </button>
                              <button
                                type="button"
                                onClick={() => setCgImportOpen(true)}
                                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                              >
                                <Upload className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                                <span>{t("chatgpt.accounts.addManual")}</span>
                              </button>
                            </>
                          ) : tabSelection === "openrouter" ? (
                            <button
                              type="button"
                              onClick={() => setOauthOpen(true)}
                              className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                            >
                              <Shield className="h-3.5 w-3.5" strokeWidth={1.5} />
                              <span>{t("freekit.keys.oauthBtn")}</span>
                            </button>
                          ) : (
                            <button
                              type="button"
                              onClick={() => setBridgeModal({ open: true, tab: "extension" })}
                              className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                            >
                              <Plug className="h-3.5 w-3.5" strokeWidth={1.5} />
                              <span>{t("freekit.bridge.tabExtension")}</span>
                            </button>
                          )}
                          {tabSelection === "gemini" || tabSelection === "codebuddy" || tabSelection === "chatgpt" ? null : (
                            <button
                              type="button"
                              onClick={() => setImportOpen(true)}
                              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
                            >
                              <Plus className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.5} />
                              <span>{t("freekit.keys.addManual")}</span>
                            </button>
                          )}
                        </div>
                      </div>
                    </td>
                  </tr>
                ) : tabSelection === "all" ? (
                  groupedByProvider.map(({ meta, items }) => {
                    const GroupMark = getProviderMark(meta.id);
                    const collapsed = Boolean(collapsedProviders[meta.id]);
                    const groupAllChecked = items.every((it) => checkedUidSet.has(it.uid));
                    const healthyCount = items.filter((it) => classifyItemFilterBucket(it.status) === "healthy").length;
                    const attentionCount = items.filter((it) => classifyItemFilterBucket(it.status) === "attention").length;
                    const errorCount = items.length - healthyCount - attentionCount;
                    const toggleGroupCheck = () => {
                      const groupUids = items.map((it) => it.uid);
                      if (groupAllChecked) {
                        const remove = new Set(groupUids);
                        setCheckedUids((prev) => prev.filter((id) => !remove.has(id)));
                      } else {
                        setCheckedUids((prev) => Array.from(new Set([...prev, ...groupUids])));
                      }
                    };
                    return (
                      <Fragment key={meta.id}>
                        <tr className="bg-[var(--surface-2)]/80 hover:bg-[var(--surface-2)] transition-colors">
                          <td className="w-9 pl-3.5 pr-1 py-2">
                            <input
                              type="checkbox"
                              className="u-checkbox"
                              aria-label={meta.name}
                              checked={groupAllChecked}
                              onChange={toggleGroupCheck}
                            />
                          </td>
                          <td colSpan={6} className="px-2.5 py-2">
                            <div className="flex flex-wrap items-center justify-between gap-2">
                              <button
                                type="button"
                                onClick={() => toggleProviderGroup(meta.id)}
                                className="inline-flex flex-wrap items-center gap-2 text-left text-xs font-semibold text-[var(--text-1)]"
                              >
                                {collapsed ? (
                                  <ChevronRight className="h-3.5 w-3.5 text-[var(--text-3)]" strokeWidth={1.75} />
                                ) : (
                                  <ChevronDown className="h-3.5 w-3.5 text-[var(--text-3)]" strokeWidth={1.75} />
                                )}
                                <span
                                  className={`inline-flex h-[20px] w-[20px] shrink-0 items-center justify-center rounded-[var(--r-sm)] ${getProviderBrandTileClass(meta.id)}`}
                                >
                                  <GroupMark className="h-[12px] w-[12px]" strokeWidth={1.5} />
                                </span>
                                <span>{meta.name}</span>
                                <span className="rounded-full border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 font-mono text-[10px] font-medium text-[var(--text-2)] tabular-nums">
                                  {formatNumber(items.length, locale)}
                                </span>
                                <span className="hidden sm:inline-flex items-center gap-1.5">
                                  {healthyCount > 0 && (
                                    <Badge tone="ok" dot className="px-2 py-0.5 text-[10.5px]">
                                      {t("freekit.keys.groupSummaryHealthy", formatNumber(healthyCount, locale))}
                                    </Badge>
                                  )}
                                  {attentionCount > 0 && (
                                    <Badge tone="warn" dot className="px-2 py-0.5 text-[10.5px]">
                                      {t("freekit.keys.groupSummaryCapped", formatNumber(attentionCount, locale))}
                                    </Badge>
                                  )}
                                  {errorCount > 0 && (
                                    <Badge tone="bad" dot className="px-2 py-0.5 text-[10.5px]">
                                      {t("freekit.keys.groupSummaryError", formatNumber(errorCount, locale))}
                                    </Badge>
                                  )}
                                </span>
                              </button>

                              <button
                                type="button"
                                onClick={() => handleTabChange(meta.id)}
                                className="btn-soft-blue inline-flex h-6 shrink-0 items-center px-2 text-[11px] font-medium"
                              >
                                {t("freekit.keys.openProviderTab")}
                              </button>
                            </div>
                          </td>
                        </tr>
                        {!collapsed &&
                          items.map((row) => {
                            const isSelected = selectedItem?.uid === row.uid;
                            const isChecked = checkedUidSet.has(row.uid);
                            const countdown = formatCooldownCountdown(
                              row.cooldownUntil ?? row.cooldownSec,
                              nowMs,
                            );
                            const resetDisplay = countdown !== "—" ? countdown : row.resetLabel || "—";
                            const proxyText = proxyNameByUid.get(row.uid) || t("freekit.keys.proxyDirect");
                            const hasProxy = proxyNameByUid.has(row.uid);
                            return (
                              <tr
                                key={row.uid}
                                onClick={() => setSelectedUid(row.uid)}
                                className={`cursor-pointer transition-colors ${
                                  isSelected
                                    ? "bg-[var(--accent-soft)]"
                                    : isChecked
                                      ? "bg-[var(--accent-soft)]/40"
                                      : "hover:bg-[var(--surface-2)]/70"
                                }`}
                              >
                                <td
                                  className="w-9 pl-3.5 pr-1 py-2"
                                  onClick={(e) => e.stopPropagation()}
                                >
                                  <input
                                    type="checkbox"
                                    className="u-checkbox"
                                    aria-label={row.name}
                                    checked={isChecked}
                                    onChange={() => toggleRowCheck(row.uid)}
                                  />
                                </td>
                                <td className="px-2.5 py-2">
                                  <div className="font-medium text-[var(--text-1)] truncate max-w-[200px]">
                                    {row.name}
                                  </div>
                                  <div className="font-mono text-[11px] text-[var(--text-3)] truncate max-w-[200px]">
                                    {row.masked}
                                  </div>
                                </td>
                                <td className="px-2.5 py-2 whitespace-nowrap">
                                  <span className="font-mono text-xs text-[var(--text-2)] truncate max-w-[140px] block">
                                    {row.group}
                                  </span>
                                </td>
                                <td className="px-2.5 py-2 whitespace-nowrap">
                                  <span
                                    className={`font-mono text-[11px] truncate max-w-[120px] block ${
                                      hasProxy ? "text-[var(--text-1)]" : "text-[var(--text-3)]"
                                    }`}
                                    title={proxyText}
                                  >
                                    {proxyText}
                                  </span>
                                </td>
                                <td className="px-2.5 py-2 whitespace-nowrap">
                                  <Badge tone={freekitStatusTone(row.status)}>
                                    {t(getFreeKitStatusKey(row.status))}
                                  </Badge>
                                </td>
                                <td
                                  className={`px-2.5 py-2 text-right font-mono tabular-nums whitespace-nowrap ${
                                    row.usageCritical ? "text-[var(--bad)] font-medium" : "text-[var(--text-1)]"
                                  }`}
                                >
                                  {row.usageText}
                                </td>
                                <td className="px-3.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                                  {resetDisplay}
                                </td>
                              </tr>
                            );
                          })}
                      </Fragment>
                    );
                  })
                ) : (
                  filteredItems.map((row) => {
                    const isSelected = selectedItem?.uid === row.uid;
                    const isChecked = checkedUidSet.has(row.uid);
                    const countdown = formatCooldownCountdown(
                      row.cooldownUntil ?? row.cooldownSec,
                      nowMs,
                    );
                    const resetDisplay = countdown !== "—" ? countdown : row.resetLabel || "—";
                    const proxyText = proxyNameByUid.get(row.uid) || t("freekit.keys.proxyDirect");
                    const hasProxy = proxyNameByUid.has(row.uid);
                    return (
                      <tr
                        key={row.uid}
                        onClick={() => setSelectedUid(row.uid)}
                        className={`cursor-pointer transition-colors ${
                          isSelected
                            ? "bg-[var(--accent-soft)]"
                            : isChecked
                              ? "bg-[var(--accent-soft)]/40"
                              : "hover:bg-[var(--surface-2)]/70"
                        }`}
                      >
                        <td
                          className="w-9 pl-3.5 pr-1 py-2"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <input
                            type="checkbox"
                            className="u-checkbox"
                            aria-label={row.name}
                            checked={isChecked}
                            onChange={() => toggleRowCheck(row.uid)}
                          />
                        </td>
                        <td className="px-2.5 py-2">
                          <div className="font-medium text-[var(--text-1)] truncate max-w-[200px]">
                            {row.name}
                          </div>
                          <div className="font-mono text-[11px] text-[var(--text-3)] truncate max-w-[200px]">
                            {row.masked}
                          </div>
                        </td>
                        <td className="px-2.5 py-2 whitespace-nowrap">
                          <span className="font-mono text-xs text-[var(--text-2)] truncate max-w-[140px] block">
                            {row.group}
                          </span>
                        </td>
                        <td className="px-2.5 py-2 whitespace-nowrap">
                          <span
                            className={`font-mono text-[11px] truncate max-w-[120px] block ${
                              hasProxy ? "text-[var(--text-1)]" : "text-[var(--text-3)]"
                            }`}
                            title={proxyText}
                          >
                            {proxyText}
                          </span>
                        </td>
                        <td className="px-2.5 py-2 whitespace-nowrap">
                          <Badge tone={freekitStatusTone(row.status)}>
                            {t(getFreeKitStatusKey(row.status))}
                          </Badge>
                        </td>
                        <td
                          className={`px-2.5 py-2 text-right font-mono tabular-nums whitespace-nowrap ${
                            row.usageCritical ? "text-[var(--bad)] font-medium" : "text-[var(--text-1)]"
                          }`}
                        >
                          {row.usageText}
                        </td>
                        <td className="px-3.5 py-2 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                          {resetDisplay}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          <div className="shrink-0 flex items-center gap-2 border-t border-[var(--border-1)] bg-[var(--surface-2)] px-3.5 py-1.5 text-[11px] text-[var(--text-2)]">
            <Shield className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" strokeWidth={1.5} />
            <span>
              {tabSelection === "all"
                ? t("freekit.keys.quotaFootAll")
                : t(getFreeProviderMeta(tabSelection).quotaNoteKey)}
            </span>
          </div>
        </section>

        {selectedItem && (
          <div className="min-h-[320px] xl:min-h-0 flex flex-col">
            <KeyDetailPane
              item={selectedItem}
              proxies={proxies}
              geminiProxies={geminiProxies}
              nowMs={nowMs}
              busyAction={busyAction}
              lastTestResult={testResults[selectedItem.uid]}
              onSavePatch={handleSavePatch}
              onSaveGemini={handleSaveGemini}
              onCheckGemini={handleCheckGemini}
              onRotateGemini={handleRotateGemini}
              onRevealSecret={handleRequestRevealSecret}
              onTestKey={handleTestKey}
              onClearCooldown={handleClearCooldown}
              onDeleteKey={(item) => setDeleteTarget(item)}
              onRefreshClaude={handleRefreshClaude}
              onSaveClaudeProxy={handleSaveClaudeProxy}
              onSaveCodeBuddy={handleSaveCodeBuddy}
              onRefreshCodeBuddy={handleRefreshCodeBuddy}
              onRefreshQuotaCodeBuddy={handleRefreshQuotaCodeBuddy}
              onCheckinCodeBuddy={handleCheckinCodeBuddy}
              onAppealCodeBuddy={(acc) => setAppealCodeBuddyTarget(acc)}
              onSaveChatGPT={handleSaveChatGPT}
              onRefreshChatGPT={handleRefreshChatGPT}
              onOpenDetectCloudflare={() => setCfDetectOpen(true)}
              onJumpMirror={jumpMirror}
              onJumpLogs={jumpLogs}
              onJumpWorkspace={jumpWorkspace}
            />
          </div>
        )}
      </div>

      <ImportKeysModal
        open={importOpen}
        defaultProvider={tabSelection}
        onClose={() => setImportOpen(false)}
        onImported={() => void load()}
      />

      <GeminiAccountImportModal
        open={geminiImportOpen}
        onClose={() => setGeminiImportOpen(false)}
        onImported={() => void load()}
      />

      <OAuthPKCEModal
        open={oauthOpen}
        onClose={handleCloseOAuthPkce}
        onSuccess={handleReloadAfterModal}
      />

      <CloudflareDetectModal
        open={cfDetectOpen}
        onClose={() => setCfDetectOpen(false)}
        onSavedKey={handleReloadAfterModal}
      />

      <BrowserBridgeModal
        open={bridgeModal.open}
        initialTab={bridgeModal.tab}
        onClose={handleCloseBridgeModal}
        onSynced={handleReloadAfterModal}
      />

      <PromptModal
        open={revealTarget !== null}
        title={t("freekit.keys.detail.revealTitle")}
        label={revealTarget ? t("freekit.keys.detail.revealLabel", revealTarget.name) : ""}
        inputType="password"
        confirmLabel={t("freekit.keys.detail.reveal")}
        cancelLabel={t("common.cancel")}
        busy={revealing}
        onSubmit={(pw) => void handleRevealSubmit(pw)}
        onCancel={() => setRevealTarget(null)}
      />

      <Modal
        open={revealedSecret !== null}
        title={t("freekit.keys.detail.revealedTitle")}
        subtitle={revealedSecret?.label}
        onClose={() => setRevealedSecret(null)}
        maxWidth="max-w-md"
        footer={
          <>
            <button
              type="button"
              onClick={() => {
                if (revealedSecret) {
                  void copyText(revealedSecret.secret).then((ok) =>
                    pushToast(
                      ok ? t("freekit.common.copied") : t("common.copyFailed"),
                      ok ? "ok" : "bad",
                    ),
                  );
                }
              }}
              className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Copy className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.common.copy")}</span>
            </button>
            <button
              type="button"
              onClick={() => setRevealedSecret(null)}
              className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium"
            >
              {t("common.close")}
            </button>
          </>
        }
      >
        <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 font-mono text-xs text-[var(--text-1)] break-all select-all">
          {revealedSecret?.secret}
        </div>
      </Modal>

      <PromptModal
        open={exportOpen}
        title={t("freekit.keys.exportTitle")}
        label={t("freekit.keys.exportLabel", tabSelection === "all" ? "Pools Account" : focusMeta.name)}
        inputType="password"
        confirmLabel={t("freekit.keys.export")}
        cancelLabel={t("common.cancel")}
        busy={exporting}
        onSubmit={(pw) => void handleExportSubmit(pw)}
        onCancel={() => setExportOpen(false)}
      />

      <ConfirmModal
        open={deleteTarget !== null}
        title={t("freekit.keys.detail.deleteTitle")}
        message={deleteTarget ? t("freekit.keys.detail.deleteConfirm", deleteTarget.name) : ""}
        confirmLabel={t("freekit.keys.detail.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={busyAction === "delete"}
        onConfirm={() => void handleDeleteConfirm()}
        onCancel={() => setDeleteTarget(null)}
      />

      <ConfirmModal
        open={deleteInvalidOpen}
        title={t("freekit.keys.deleteInvalidTitle")}
        message={t(
          "freekit.keys.deleteInvalidConfirm",
          tabSelection === "all" ? t("nav.freeMirror") : focusMeta.name,
        )}
        confirmLabel={t("freekit.keys.deleteInvalid")}
        cancelLabel={t("common.cancel")}
        danger
        busy={busyAction === "delete-invalid"}
        onConfirm={() => void handleDeleteInvalidConfirm()}
        onCancel={() => setDeleteInvalidOpen(false)}
      />

      <ProxyAssignModal
        open={bulkAssignModal.open}
        entryPoint="account-first"
        proxies={proxies}
        initialMode={bulkAssignModal.initialMode}
        accounts={assignableAccounts}
        initialSelectedAccountKeys={checkedAccountKeys}
        geminiPoolHasProxies={geminiProxies.some((p) => !p.trashed)}
        onClose={() => setBulkAssignModal((prev) => ({ ...prev, open: false }))}
        onAssigned={async (resp) => {
          setProxies(resp.proxies);
          setCheckedUids([]);
          await load();
        }}
      />

      <CodeBuddyAccountModals
        oauthOpen={cbOauthOpen}
        onCloseOAuth={handleCloseCbOAuth}
        addOpen={cbAddOpen}
        onCloseAdd={handleCloseCbAdd}
        importOpen={cbImportOpen}
        onCloseImport={handleCloseCbImport}
        onChanged={handleReloadAfterModal}
      />

      <CodeBuddyAppealModal
        account={appealCodeBuddyTarget}
        onClose={() => setAppealCodeBuddyTarget(null)}
      />

      <ChatGPTAccountModals
        oauthOpen={cgOauthOpen}
        onCloseOAuth={handleCloseCgOAuth}
        importOpen={cgImportOpen}
        onCloseImport={handleCloseCgImport}
        sourcesOpen={cgSourcesOpen}
        onCloseSources={handleCloseCgSources}
        onChanged={handleReloadAfterModal}
      />
    </div>
  );
}
