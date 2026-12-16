import { useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, ArrowRight, Check, Loader2, Search, Unlink } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { Modal } from "../../../components/Modal";
import { ProxyIntelInlineBadges } from "../../../components/ProxyIntelCells";
import { useToast } from "../../../components/Toast";
import { findUniqueProxyMatch } from "../../../lib/format";
import { formatIPv6CompatibilityWarning, formatProxyIntelCompact } from "../../../lib/proxyIntel";
import { claudeApi } from "../../claude/api";
import { listGeminiCookies, listGeminiProxies } from "../../gemini/api";
import { chatgptApi } from "../../chatgpt/api";
import { codebuddyApi } from "../../codebuddy/api";
import { createFreeKitApi, hubPoolApi } from "./api";
import { FREE_MIRROR_PROVIDERS, FREE_PROVIDER_IDS, getFreeProviderMeta } from "./helpers";
import { useFreeKitI18n } from "./i18n";
import {
  isProxyProfileUnhealthy,
  planProxyAssignmentPreview,
  type ProxyAssignAccountItem,
} from "./proxyAssign";
import { freekitStatusTone, getProviderMark } from "./ProviderTabBar";
import type {
  FreeMirrorProviderId,
  ProxyAssignMode,
  ProxyAssignResponse,
  SharedProxyProfile,
} from "./types";

const ASSIGN_MODES: readonly ProxyAssignMode[] = ["one_to_one", "balanced", "single", "unassign"];
const EMPTY_SELECTION: readonly string[] = [];

export function accountSelectionKey(providerId: FreeMirrorProviderId, accountId: string): string {
  return `${providerId}:${accountId}`;
}

export interface ProxyAssignModalProps {
  open: boolean;
  entryPoint: "proxy-first" | "account-first";
  proxies: readonly SharedProxyProfile[];
  initialSelectedProxyIds?: readonly string[];
  initialMode?: ProxyAssignMode;
  accounts?: readonly ProxyAssignAccountItem[];
  initialSelectedAccountKeys?: readonly string[];
  geminiPoolHasProxies?: boolean;
  onClose: () => void;
  onAssigned: (resp: ProxyAssignResponse) => void | Promise<void>;
}

export function ProxyAssignModal({
  open,
  entryPoint,
  proxies,
  initialSelectedProxyIds = EMPTY_SELECTION,
  initialMode,
  accounts: providedAccounts,
  initialSelectedAccountKeys = EMPTY_SELECTION,
  geminiPoolHasProxies: providedGeminiHasProxies,
  onClose,
  onAssigned,
}: ProxyAssignModalProps) {
  const { t, lang } = useFreeKitI18n();
  const { pushToast } = useToast();
  const activeProxies = useMemo(() => proxies.filter((p) => !p.trashed), [proxies]);

  const [mode, setMode] = useState<ProxyAssignMode>("one_to_one");
  const [onlyUnassigned, setOnlyUnassigned] = useState(true);
  const [skipUnhealthy, setSkipUnhealthy] = useState(true);
  const [selectedProxyIds, setSelectedProxyIds] = useState<string[]>([]);
  const [targetProxyId, setTargetProxyId] = useState("");
  const [selectedAccountKeys, setSelectedAccountKeys] = useState<string[]>([]);

  const [loadedAccounts, setLoadedAccounts] = useState<ProxyAssignAccountItem[]>([]);
  const [loadedGeminiHasProxies, setLoadedGeminiHasProxies] = useState(false);
  const [loadingAccounts, setLoadingAccounts] = useState(false);
  const [accountFilterProvider, setAccountFilterProvider] = useState<"all" | FreeMirrorProviderId>("all");
  const [accountSearch, setAccountSearch] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const initializedForOpen = useRef(false);

  const allAccounts = providedAccounts ?? loadedAccounts;
  const geminiPoolHasProxies = providedGeminiHasProxies ?? loadedGeminiHasProxies;

  useEffect(() => {
    if (!open) {
      initializedForOpen.current = false;
      return;
    }
    if (initializedForOpen.current) return;
    initializedForOpen.current = true;
    const defaultProxies =
      initialSelectedProxyIds.length > 0
        ? Array.from(initialSelectedProxyIds).filter((id) => activeProxies.some((p) => p.id === id))
        : activeProxies.filter((p) => !isProxyProfileUnhealthy(p)).map((p) => p.id);
    const resolvedMode: ProxyAssignMode =
      initialMode ?? (defaultProxies.length === 1 && entryPoint === "proxy-first" ? "single" : "one_to_one");
    setMode(resolvedMode);
    setOnlyUnassigned(true);
    setSkipUnhealthy(true);
    setSelectedProxyIds(defaultProxies);
    setTargetProxyId(defaultProxies[0] ?? activeProxies[0]?.id ?? "");
    setSelectedAccountKeys(Array.from(initialSelectedAccountKeys));
    setAccountFilterProvider("all");
    setAccountSearch("");
  }, [open, entryPoint, initialMode, initialSelectedProxyIds, initialSelectedAccountKeys, activeProxies]);

  // Load per-account proxyable provider accounts when opened from FreePoolPage (proxy-first) without pre-loaded accounts.
  useEffect(() => {
    if (!open || providedAccounts !== undefined) return;
    let active = true;
    setLoadingAccounts(true);

    const proxyNameById = new Map<string, string>();
    for (const px of proxies) {
      proxyNameById.set(px.id, px.name || px.masked_url || px.url);
    }

    const loadAll = async () => {
      try {
        const results = await Promise.allSettled([
          claudeApi.listAccounts(),
          listGeminiCookies(),
          listGeminiProxies(),
          chatgptApi.listAccounts(),
          codebuddyApi.listAccounts(),
          ...FREE_PROVIDER_IDS.map((pid) => createFreeKitApi(pid).listKeys()),
        ]);
        if (!active) return;

        const [claudeRes, geminiRes, geminiProxiesRes, chatgptRes, codebuddyRes, ...freeResults] = results;
        const items: ProxyAssignAccountItem[] = [];

        if (claudeRes.status === "fulfilled") {
          for (const acc of claudeRes.value.accounts ?? []) {
            const pid = (acc.proxy_id ?? "").trim();
            items.push({
              providerId: "claude",
              accountId: acc.email,
              accountName: acc.email,
              currentProxyId: pid,
              currentProxyName: pid ? (proxyNameById.get(pid) ?? pid) : "",
            });
          }
        }

        const geminiProxyMap = new Map<number, { name: string; url: string }>();
        if (geminiProxiesRes.status === "fulfilled") {
          const gProxies = geminiProxiesRes.value.items ?? [];
          setLoadedGeminiHasProxies(gProxies.some((p) => !p.trashed));
          for (const gp of gProxies) {
            geminiProxyMap.set(gp.id, { name: gp.name, url: gp.url });
          }
        } else {
          setLoadedGeminiHasProxies(false);
        }

        if (geminiRes.status === "fulfilled") {
          for (const acc of geminiRes.value.items ?? []) {
            let curId = "";
            let curName = "";
            if (acc.proxy_id && acc.proxy_id > 0) {
              const gp = geminiProxyMap.get(acc.proxy_id);
              const matched = gp ? findUniqueProxyMatch(gp.url, proxies) : undefined;
              if (matched) {
                curId = matched.id;
                curName = matched.name || matched.masked_url || matched.url;
              } else {
                curId = "gemini-local";
                curName = acc.proxy_name || gp?.name || `#${acc.proxy_id}`;
              }
            }
            items.push({
              providerId: "gemini",
              accountId: String(acc.id),
              accountName: acc.label || `#${acc.id}`,
              currentProxyId: curId,
              currentProxyName: curName,
            });
          }
        }

        if (chatgptRes.status === "fulfilled") {
          for (const acc of chatgptRes.value.accounts ?? []) {
            let curId = "";
            let curName = "";
            const rawProxy = (acc.proxy ?? "").trim();
            if (rawProxy) {
              const matched = findUniqueProxyMatch(rawProxy, proxies);
              if (matched) {
                curId = matched.id;
                curName = matched.name || matched.masked_url || matched.url;
              } else {
                curId = "chatgpt-local";
                curName = rawProxy;
              }
            }
            items.push({
              providerId: "chatgpt",
              accountId: acc.id,
              accountName: acc.email || acc.name || acc.id,
              currentProxyId: curId,
              currentProxyName: curName,
            });
          }
        }

        if (codebuddyRes.status === "fulfilled") {
          for (const acc of codebuddyRes.value.accounts ?? []) {
            let curId = "";
            let curName = "";
            const rawProxy = (acc.proxy ?? "").trim();
            if (rawProxy) {
              const matched = findUniqueProxyMatch(rawProxy, proxies);
              if (matched) {
                curId = matched.id;
                curName = matched.name || matched.masked_url || matched.url;
              } else {
                curId = "codebuddy-local";
                curName = rawProxy;
              }
            }
            items.push({
              providerId: "codebuddy",
              accountId: acc.id,
              accountName: acc.name || acc.email || acc.id,
              currentProxyId: curId,
              currentProxyName: curName,
            });
          }
        }

        FREE_PROVIDER_IDS.forEach((pid, idx) => {
          const res = freeResults[idx];
          if (res && res.status === "fulfilled") {
            for (const k of res.value) {
              const pxId = (k.proxy_id ?? "").trim();
              items.push({
                providerId: pid,
                accountId: k.id,
                accountName: k.name || k.id,
                currentProxyId: pxId,
                currentProxyName: pxId ? (proxyNameById.get(pxId) ?? pxId) : "",
              });
            }
          }
        });

        setLoadedAccounts(items);
      } finally {
        if (active) setLoadingAccounts(false);
      }
    };

    void loadAll();
    return () => {
      active = false;
    };
  }, [open, providedAccounts, proxies]);

  const selectedAccountSet = useMemo(() => new Set(selectedAccountKeys), [selectedAccountKeys]);
  const selectedProxySet = useMemo(() => new Set(selectedProxyIds), [selectedProxyIds]);

  const filteredAccounts = useMemo(() => {
    const q = accountSearch.trim().toLowerCase();
    return allAccounts.filter((a) => {
      if (accountFilterProvider !== "all" && a.providerId !== accountFilterProvider) return false;
      if (!q) return true;
      return (
        a.accountName.toLowerCase().includes(q) ||
        a.accountId.toLowerCase().includes(q) ||
        a.providerId.toLowerCase().includes(q) ||
        a.currentProxyName.toLowerCase().includes(q)
      );
    });
  }, [allAccounts, accountFilterProvider, accountSearch]);

  const targetAccounts = useMemo(
    () => allAccounts.filter((a) => selectedAccountSet.has(accountSelectionKey(a.providerId, a.accountId))),
    [allAccounts, selectedAccountSet],
  );

  const candidateProxies = useMemo(() => {
    if (mode === "single") {
      if (!targetProxyId) return [];
      const found = activeProxies.find((p) => p.id === targetProxyId);
      return found ? [found] : [];
    }
    if (selectedProxyIds.length > 0) {
      return activeProxies.filter((p) => selectedProxySet.has(p.id));
    }
    return [];
  }, [mode, targetProxyId, activeProxies, selectedProxyIds.length, selectedProxySet]);

  const preview = useMemo(
    () =>
      planProxyAssignmentPreview(
        targetAccounts,
        candidateProxies,
        {
          mode,
          targetProxyId: mode === "single" ? targetProxyId : undefined,
          onlyUnassigned,
          skipUnhealthy,
          geminiPoolHasProxies,
        },
        lang === "en" ? "en" : "vi",
      ),
    [
      targetAccounts,
      candidateProxies,
      mode,
      targetProxyId,
      onlyUnassigned,
      skipUnhealthy,
      geminiPoolHasProxies,
      lang,
    ],
  );

  const toggleAccount = (key: string) => {
    setSelectedAccountKeys((prev) =>
      prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key],
    );
  };

  const toggleProxy = (id: string) => {
    setSelectedProxyIds((prev) =>
      prev.includes(id) ? prev.filter((p) => p !== id) : [...prev, id],
    );
  };

  const handleSelectUnassignedFiltered = () => {
    const next = new Set(selectedAccountKeys);
    for (const acc of filteredAccounts) {
      if (!acc.currentProxyId) {
        next.add(accountSelectionKey(acc.providerId, acc.accountId));
      }
    }
    setSelectedAccountKeys(Array.from(next));
  };

  const handleSelectAllFiltered = () => {
    const next = new Set(selectedAccountKeys);
    for (const acc of filteredAccounts) {
      next.add(accountSelectionKey(acc.providerId, acc.accountId));
    }
    setSelectedAccountKeys(Array.from(next));
  };

  const handleSelectHealthyProxies = () => {
    setSelectedProxyIds(activeProxies.filter((p) => !isProxyProfileUnhealthy(p)).map((p) => p.id));
  };

  const handleApply = async () => {
    if (submitting || preview.plannedCount === 0) return;
    setSubmitting(true);
    try {
      const resp = await hubPoolApi.assignProxies({
        mode,
        ...(mode === "single"
          ? { target_proxy_id: targetProxyId }
          : mode !== "unassign"
            ? { proxy_ids: selectedProxyIds }
            : {}),
        targets: targetAccounts.map((a) => ({
          provider_id: a.providerId,
          account_id: a.accountId,
        })),
        only_unassigned: onlyUnassigned,
        skip_unhealthy: skipUnhealthy,
        dry_run: false,
      });
      pushToast(t("freekit.assign.appliedToast", resp.applied_count, resp.skipped_count), "ok");
      await onAssigned(resp);
      onClose();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSubmitting(false);
    }
  };

  const subtitle =
    entryPoint === "proxy-first"
      ? t("freekit.assign.subtitleProxyFirst", selectedProxyIds.length)
      : t("freekit.assign.subtitleAccountFirst", targetAccounts.length);

  return (
    <Modal
      open={open}
      onClose={() => {
        if (!submitting) onClose();
      }}
      title={t("freekit.assign.title")}
      subtitle={subtitle}
      maxWidth="max-w-4xl"
      footer={
        <>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium disabled:opacity-50"
          >
            {t("common.cancel")}
          </button>
          <button
            type="button"
            disabled={submitting || preview.plannedCount === 0}
            onClick={() => void handleApply()}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3.5 text-xs font-medium disabled:opacity-50"
          >
            {submitting ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : mode === "unassign" ? (
              <Unlink className="h-3.5 w-3.5" strokeWidth={1.75} />
            ) : (
              <Check className="h-3.5 w-3.5" strokeWidth={1.75} />
            )}
            <span>
              {submitting
                ? t("freekit.assign.applying")
                : t("freekit.assign.apply", preview.plannedCount)}
            </span>
          </button>
        </>
      }
    >
      <div className="space-y-4 text-xs">
        {/* 1. Allocation Mode */}
        <div className="space-y-1.5">
          <div className="text-xs font-semibold text-[var(--text-2)]">
            {t("freekit.assign.modeLabel")}
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2">
            {ASSIGN_MODES.map((m) => {
              const active = mode === m;
              return (
                <button
                  key={m}
                  type="button"
                  onClick={() => setMode(m)}
                  className={`text-left rounded-[var(--r-md)] border p-2.5 transition-colors ${
                    active
                      ? "border-[var(--btn-blue-border)] bg-[var(--accent-soft)] text-[var(--text-1)]"
                      : "border-[var(--border-2)] bg-[var(--surface-2)] text-[var(--text-2)] hover:border-[var(--border-strong)] hover:text-[var(--text-1)]"
                  }`}
                >
                  <div className="font-semibold text-xs text-[var(--text-1)]">
                    {t(`freekit.assign.mode.${m}`)}
                  </div>
                  <div className="mt-0.5 text-[11px] leading-snug text-[var(--text-3)]">
                    {t(`freekit.assign.mode.${m}Desc`)}
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        {/* 2. Target / Proxy Pickers */}
        {mode === "single" && (
          <label className="block space-y-1">
            <span className="block text-[11px] font-medium text-[var(--text-2)]">
              {t("freekit.assign.chooseTargetProxy")}
            </span>
            <select
              value={targetProxyId}
              onChange={(e) => setTargetProxyId(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              {activeProxies.length === 0 ? (
                <option value="">{t("freekit.assign.noProxiesAvailable")}</option>
              ) : (
                activeProxies.map((px) => {
                  const unhealthy = isProxyProfileUnhealthy(px);
                  const intelSummary = formatProxyIntelCompact(px, lang);
                  return (
                    <option key={px.id} value={px.id} disabled={skipUnhealthy && unhealthy}>
                      {px.name} ({px.masked_url ?? px.url})
                      {intelSummary ? ` · ${intelSummary}` : ""} · {t("freekit.pool.colAssigned")}:{" "}
                      {px.assigned_count ?? 0}
                      {unhealthy ? ` [${t("freekit.status.degraded")}]` : ""}
                    </option>
                  );
                })
              )}
            </select>
            {(() => {
              const picked = activeProxies.find((px) => px.id === targetProxyId);
              if (!picked || (picked.ip_version ?? "").toLowerCase() !== "ipv6") return null;
              return (
                <div className="rounded-[var(--r-sm)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-2.5 py-1.5 text-[11px] text-[var(--warn)]">
                  {formatIPv6CompatibilityWarning(lang)}
                </div>
              );
            })()}
          </label>
        )}

        {entryPoint === "account-first" && mode !== "unassign" && mode !== "single" && (
          <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
              <span className="font-medium text-[var(--text-1)]">
                {t("freekit.assign.chooseProxies", selectedProxyIds.length, activeProxies.length)}
              </span>
              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={handleSelectHealthyProxies}
                  className="inline-flex h-6 items-center rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] text-[var(--text-2)] hover:text-[var(--text-1)]"
                >
                  {t("freekit.assign.selectHealthy")}
                </button>
                <button
                  type="button"
                  onClick={() => setSelectedProxyIds([])}
                  className="inline-flex h-6 items-center rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] text-[var(--text-2)] hover:text-[var(--text-1)]"
                >
                  {t("freekit.bulk.clear")}
                </button>
              </div>
            </div>
            {activeProxies.length === 0 ? (
              <div className="px-3 py-4 text-center text-[var(--text-3)]">
                {t("freekit.assign.noProxiesAvailable")}
              </div>
            ) : (
              <div className="max-h-36 overflow-y-auto divide-y divide-[var(--border-1)]">
                {activeProxies.map((px) => {
                  const checked = selectedProxySet.has(px.id);
                  const unhealthy = isProxyProfileUnhealthy(px);
                  return (
                    <label
                      key={px.id}
                      className="flex items-center justify-between gap-2 px-3 py-1.5 hover:bg-[var(--surface)] cursor-pointer"
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <input
                          type="checkbox"
                          className="u-checkbox"
                          checked={checked}
                          onChange={() => toggleProxy(px.id)}
                        />
                        <span className="font-mono text-[var(--text-1)] truncate">
                          {px.masked_url ?? px.url}
                        </span>
                        <ProxyIntelInlineBadges intel={px} lang={lang} />
                        {unhealthy && <Badge tone="warn">{t("freekit.status.degraded")}</Badge>}
                      </div>
                      <span className="shrink-0 font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                        {t("freekit.pool.colAssigned")}: {px.assigned_count ?? 0}
                      </span>
                    </label>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {entryPoint === "proxy-first" && (
          <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-2">
              <span className="font-medium text-[var(--text-1)]">
                {t("freekit.assign.chooseAccounts", targetAccounts.length, allAccounts.length)}
              </span>
              <div className="flex flex-wrap items-center gap-1.5">
                <div className="relative">
                  <Search
                    className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 h-3 w-3 text-[var(--text-3)]"
                    strokeWidth={1.75}
                  />
                  <input
                    type="text"
                    value={accountSearch}
                    onChange={(e) => setAccountSearch(e.target.value)}
                    placeholder={t("freekit.keys.searchPlaceholder")}
                    className="h-6 w-36 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] pl-6 pr-2 text-[11px] text-[var(--text-1)]"
                  />
                </div>
                <button
                  type="button"
                  onClick={handleSelectUnassignedFiltered}
                  className="inline-flex h-6 items-center rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] text-[var(--text-2)] hover:text-[var(--text-1)]"
                >
                  {t("freekit.assign.selectUnassigned")}
                </button>
                <button
                  type="button"
                  onClick={handleSelectAllFiltered}
                  className="inline-flex h-6 items-center rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] text-[var(--text-2)] hover:text-[var(--text-1)]"
                >
                  {t("freekit.assign.selectFiltered")}
                </button>
                <button
                  type="button"
                  onClick={() => setSelectedAccountKeys([])}
                  className="inline-flex h-6 items-center rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 text-[11px] text-[var(--text-2)] hover:text-[var(--text-1)]"
                >
                  {t("freekit.bulk.clear")}
                </button>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-1 border-b border-[var(--border-1)] bg-[var(--surface)] px-3 py-1.5">
              <button
                type="button"
                onClick={() => setAccountFilterProvider("all")}
                className={`h-6 rounded-[var(--r-sm)] px-2 text-[11px] font-medium transition-colors ${
                  accountFilterProvider === "all"
                    ? "bg-[var(--accent-soft)] text-[var(--text-1)]"
                    : "text-[var(--text-3)] hover:text-[var(--text-1)]"
                }`}
              >
                {t("freekit.common.allProviders")} ({allAccounts.length})
              </button>
              {FREE_MIRROR_PROVIDERS.map((meta) => {
                const count = allAccounts.filter((a) => a.providerId === meta.id).length;
                if (count === 0) return null;
                const active = accountFilterProvider === meta.id;
                return (
                  <button
                    key={meta.id}
                    type="button"
                    onClick={() => setAccountFilterProvider(meta.id)}
                    className={`h-6 rounded-[var(--r-sm)] px-2 text-[11px] font-medium transition-colors ${
                      active
                        ? "bg-[var(--accent-soft)] text-[var(--text-1)]"
                        : "text-[var(--text-3)] hover:text-[var(--text-1)]"
                    }`}
                  >
                    {meta.shortName} ({count})
                  </button>
                );
              })}
            </div>

            {loadingAccounts ? (
              <div className="flex items-center justify-center gap-2 px-3 py-6 text-[var(--text-3)]">
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                <span>{t("freekit.assign.loadingAccounts")}</span>
              </div>
            ) : filteredAccounts.length === 0 ? (
              <div className="px-3 py-5 text-center text-[var(--text-3)]">
                {t("freekit.assign.noAccountsFound")}
              </div>
            ) : (
              <div className="max-h-40 overflow-y-auto divide-y divide-[var(--border-1)]">
                {filteredAccounts.map((acc) => {
                  const key = accountSelectionKey(acc.providerId, acc.accountId);
                  const checked = selectedAccountSet.has(key);
                  const Mark = getProviderMark(acc.providerId);
                  const meta = getFreeProviderMeta(acc.providerId);
                  return (
                    <label
                      key={key}
                      className="flex items-center justify-between gap-2 px-3 py-1.5 hover:bg-[var(--surface)] cursor-pointer"
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <input
                          type="checkbox"
                          className="u-checkbox"
                          checked={checked}
                          onChange={() => toggleAccount(key)}
                        />
                        <Mark className="h-3.5 w-3.5 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
                        <span className="font-mono text-[var(--text-1)] truncate">
                          {acc.accountName}
                        </span>
                        <span className="shrink-0 text-[10.5px] text-[var(--text-3)]">
                          {meta.shortName}
                        </span>
                      </div>
                      <span className="shrink-0 font-mono text-[11px] text-[var(--text-3)] truncate max-w-[180px]">
                        {acc.currentProxyName || "—"}
                      </span>
                    </label>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {/* 3. Safety Guards */}
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
          <label
            className={`inline-flex items-center gap-2 ${
              mode === "unassign" ? "opacity-60 cursor-not-allowed" : "cursor-pointer"
            }`}
          >
            <input
              type="checkbox"
              className="u-checkbox"
              disabled={mode === "unassign"}
              checked={onlyUnassigned}
              onChange={(e) => setOnlyUnassigned(e.target.checked)}
            />
            <span className="text-[var(--text-2)]">
              {mode === "unassign"
                ? t("freekit.assign.onlyUnassignedIgnored")
                : t("freekit.assign.onlyUnassigned")}
            </span>
          </label>

          {mode !== "unassign" && (
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                checked={skipUnhealthy}
                onChange={(e) => setSkipUnhealthy(e.target.checked)}
              />
              <span className="text-[var(--text-2)]">{t("freekit.assign.skipUnhealthy")}</span>
            </label>
          )}
        </div>

        {/* 4. Gemini >3 accounts/IP warning */}
        {preview.geminiOverloadWarnings.length > 0 && (
          <div className="space-y-1">
            {preview.geminiOverloadWarnings.map((w) => (
              <div
                key={w.proxyId}
                role="status"
                className="flex items-start gap-2 rounded-[var(--r-md)] border border-[var(--warn)]/40 bg-[var(--warn-bg)] px-3 py-2 text-[11.5px] text-[var(--warn)]"
              >
                <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                <span>{t("freekit.assign.geminiOverloadWarn", w.proxyName, w.geminiCountAfter)}</span>
              </div>
            ))}
          </div>
        )}

        {/* 5. Live Preview Table */}
        <div className="rounded-[var(--r-md)] border border-[var(--border-1)] overflow-hidden">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
            <span className="font-semibold text-[var(--text-1)]">
              {t("freekit.assign.previewTitle")}
            </span>
            <span className="font-mono text-[11px] text-[var(--text-2)] tabular-nums">
              {t("freekit.assign.previewSummary", preview.plannedCount, preview.skippedCount)}
            </span>
          </div>

          <div className="max-h-56 overflow-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 bg-[var(--surface-2)] text-[11px] font-medium text-[var(--text-3)]">
                <tr className="border-b border-[var(--border-1)]">
                  <th className="px-3 py-1.5">{t("freekit.assign.colAccount")}</th>
                  <th className="px-3 py-1.5">{t("freekit.assign.colProvider")}</th>
                  <th className="px-3 py-1.5">{t("freekit.assign.colChange")}</th>
                  <th className="px-3 py-1.5 text-right">{t("freekit.assign.colState")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {preview.items.length === 0 ? (
                  <tr>
                    <td colSpan={4} className="px-3 py-6 text-center text-[var(--text-3)]">
                      {t("freekit.assign.previewEmpty")}
                    </td>
                  </tr>
                ) : (
                  preview.items.map((item) => {
                    const meta = getFreeProviderMeta(item.providerId);
                    const Mark = getProviderMark(item.providerId);
                    const statusText =
                      item.status === "planned"
                        ? mode === "unassign"
                          ? t("freekit.assign.statePlannedUnassign")
                          : t("freekit.assign.statePlannedAssign")
                        : t(`freekit.assign.reason.${item.reason ?? "unchanged"}`);
                    const badgeTone =
                      item.status === "planned"
                        ? mode === "unassign"
                          ? "warn"
                          : "ok"
                        : item.reason === "no_proxy_left"
                          ? "warn"
                          : freekitStatusTone("disabled");
                    return (
                      <tr key={`${item.providerId}:${item.accountId}`}>
                        <td className="px-3 py-1.5 font-mono text-[var(--text-1)] truncate max-w-[180px]">
                          {item.accountName}
                        </td>
                        <td className="px-3 py-1.5">
                          <span className="inline-flex items-center gap-1.5 text-[var(--text-2)]">
                            <Mark className="h-3 w-3 shrink-0" strokeWidth={1.5} />
                            <span>{meta.shortName}</span>
                          </span>
                        </td>
                        <td className="px-3 py-1.5 font-mono text-[11px] text-[var(--text-2)]">
                          <span className="inline-flex items-center gap-1.5 flex-wrap">
                            <span className="text-[var(--text-3)]">{item.oldProxyLabel}</span>
                            <ArrowRight className="h-3 w-3 text-[var(--text-3)] shrink-0" />
                            <span
                              className={
                                item.status === "planned"
                                  ? "font-medium text-[var(--text-1)]"
                                  : "text-[var(--text-3)]"
                              }
                            >
                              {item.newProxyLabel}
                            </span>
                          </span>
                        </td>
                        <td className="px-3 py-1.5 text-right whitespace-nowrap">
                          <Badge tone={badgeTone}>{statusText}</Badge>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </Modal>
  );
}
