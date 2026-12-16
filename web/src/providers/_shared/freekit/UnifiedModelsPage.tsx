import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, Play, RefreshCw, Search } from "lucide-react";
import { Badge } from "../../../components/Badge";
import { useToast } from "../../../components/Toast";
import { formatCompact } from "../../../lib/format";
import { isFreeMirrorProviderId, FREE_MIRROR_PROVIDER_IDS } from "../../../lib/routing";
import { claudeApi } from "../../claude/api";
import { buildAvailableModelsWithThinking } from "../../claude/helpers";
import { listGeminiModels } from "../../gemini/api";
import { codebuddyApi } from "../../codebuddy/api";
import { chatgptApi } from "../../chatgpt/api";
import { isChatGPTModelExposed, toggleChatGPTModelExposure } from "../../chatgpt/helpers";
import type { ChatGPTModelsResponse } from "../../chatgpt/types";
import { createFreeKitApi } from "./api";
import {
  filterFreeKitModels,
  FREE_PROVIDER_IDS,
  getFreeProviderMeta,
  isFreeProviderId,
  navigateFreeRoute,
  useActiveFreeProvider,
  type FreeModelCapabilityFilter,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { getProviderMark, ProviderTabBar, type ProviderTabSelection } from "./ProviderTabBar";
import type { FreeKitModelEntry, FreeMirrorProviderId } from "./types";

const CAP_CHIPS: ReadonlyArray<{ id: FreeModelCapabilityFilter; labelKey: string }> = [
  { id: "all", labelKey: "freekit.models.capAll" },
  { id: "free", labelKey: "freekit.models.capFree" },
  { id: "reasoning", labelKey: "freekit.models.capReasoning" },
  { id: "vision", labelKey: "freekit.models.capVision" },
  { id: "tools", labelKey: "freekit.models.capTools" },
];

export function UnifiedModelsPage({
  initialProvider,
  onNavigate,
}: {
  initialProvider?: string;
  onNavigate?: (section: string, tab: string, query?: Record<string, string | undefined>) => void;
}) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();

  const [, setActiveProvider] = useActiveFreeProvider(initialProvider);
  const [tabSelection, setTabSelection] = useState<ProviderTabSelection>(() =>
    initialProvider && isFreeMirrorProviderId(initialProvider)
      ? (initialProvider as FreeMirrorProviderId)
      : "all",
  );

  const [modelsByProvider, setModelsByProvider] = useState<Partial<Record<string, FreeKitModelEntry[]>>>({});
  const [chatgptMeta, setChatgptMeta] = useState<Pick<ChatGPTModelsResponse, "new_models_default" | "exclude_models" | "expose_models"> | null>(null);
  const [capFilter, setCapFilter] = useState<FreeModelCapabilityFilter>("all");
  const [search, setSearch] = useState("");
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [syncing, setSyncing] = useState(false);
  const [savingModels, setSavingModels] = useState(false);
  const savingModelsRef = useRef(false);

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setLoadError("");
      try {
        const results = await Promise.allSettled([
          claudeApi.listAccounts(),
          listGeminiModels(),
          codebuddyApi.listModels(signal),
          chatgptApi.getModels(),
          ...FREE_PROVIDER_IDS.map((pid) => createFreeKitApi(pid).listModels(signal)),
        ]);
        if (signal?.aborted) return "";

        const [claudeRes, geminiRes, codebuddyRes, chatgptRes, ...freeResults] = results;
        const sources = ["Claude", "Gemini", "CodeBuddy", "ChatGPT", ...FREE_PROVIDER_IDS];
        const errors = results.flatMap((result, index) => {
          if (result.status === "fulfilled") return [];
          const reason: unknown = result.reason;
          return [`${sources[index] ?? t("status.error")}: ${reason instanceof Error ? reason.message : t("status.error")}`];
        });
        if (codebuddyRes.status === "fulfilled") {
          const cbErr = (codebuddyRes.value.catalog_error ?? "").trim();
          if (cbErr) {
            errors.push(`CodeBuddy: ${cbErr}`);
          }
        }
        if (errors.length) setLoadError(errors.join("; "));

        const next: Partial<Record<string, FreeKitModelEntry[]>> = {};
        if (claudeRes.status === "fulfilled") {
          const ids = buildAvailableModelsWithThinking(claudeRes.value.accounts ?? []);
          next["claude"] = ids.map((id) => ({
            id,
            provider_id: "claude",
            context_window: 200000,
            modalities: ["text", "image"],
            free: false,
            rate_limit_hint: "5h / 7d",
            supports_reasoning: id.endsWith("-thinking") || id.includes("opus") || id.includes("sonnet"),
            supports_tools: true,
            visible: true,
            exposed: true,
          }));
        }
        // Gemini serves a fixed model surface behind web-session cookies: the API
        // reports id/name/capability only, so context and tool flags stay unknown.
        if (geminiRes.status === "fulfilled") {
          next["gemini"] = geminiRes.value.data.map((m) => ({
            id: m.id,
            provider_id: "gemini",
            name: m.name || m.id,
            context_window: 0,
            modalities:
              m.capability === "image"
                ? ["text", "image"]
                : m.capability === "video"
                  ? ["text", "video"]
                  : ["text"],
            free: false,
            rate_limit_hint: "Web session",
            supports_reasoning: false,
            supports_tools: false,
            visible: true,
            exposed: true,
          }));
        }
        if (codebuddyRes.status === "fulfilled") {
          next["codebuddy"] = (codebuddyRes.value.models ?? []).map((m) => ({
            id: m.id,
            provider_id: "codebuddy",
            name: m.name || m.id,
            context_window: m.context_window ?? 0,
            modalities: m.supports_images ? ["text", "image"] : ["text"],
            free: Boolean(m.is_free),
            rate_limit_hint: m.region ? m.region.toUpperCase() : "INTL / CN",
            supports_reasoning: Boolean(m.supports_reasoning),
            supports_tools: Boolean(m.supports_tools),
            visible: m.exposed,
            exposed: m.exposed,
          }));
        }
        if (chatgptRes.status === "fulfilled") {
          const cg = chatgptRes.value;
          const policy = cg.new_models_default === "hide" ? "hide" : "expose";
          const exclude = cg.exclude_models ?? [];
          const expose = cg.expose_models ?? [];
          setChatgptMeta({ new_models_default: policy, exclude_models: exclude, expose_models: expose });
          next["chatgpt"] = (cg.models ?? []).map((m) => {
            const isExp = isChatGPTModelExposed(m.id, policy, exclude, expose);
            return {
              id: m.id,
              provider_id: "chatgpt",
              name: m.name || m.id,
              context_window: m.context_window ?? 0,
              modalities: ["text"],
              free: (m.plans ?? []).some((p) => p.toLowerCase() === "free"),
              rate_limit_hint: (m.plans ?? []).join(" · ") || "ChatGPT",
              supports_reasoning: m.id.includes("o1") || m.id.includes("o3") || m.id.includes("o4") || m.id.includes("thinking"),
              supports_tools: true,
              visible: isExp,
              exposed: isExp,
            };
          });
        }
        FREE_PROVIDER_IDS.forEach((pid, idx) => {
          const r = freeResults[idx];
          if (r && r.status === "fulfilled") {
            next[pid] = r.value;
          }
        });
        setModelsByProvider((previous) => ({ ...previous, ...next }));
        return errors.join("; ");
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return "";
        const msg = err instanceof Error ? err.message : t("status.error");
        setLoadError(msg);
        return msg;
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [t],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const allModels = useMemo<FreeKitModelEntry[]>(() => {
    const out: FreeKitModelEntry[] = [];
    for (const pid of FREE_MIRROR_PROVIDER_IDS) {
      out.push(...(modelsByProvider[pid] ?? []));
    }
    return out;
  }, [modelsByProvider]);

  const counts = useMemo<Partial<Record<ProviderTabSelection, number>>>(() => {
    const out: Partial<Record<ProviderTabSelection, number>> = { all: allModels.length };
    for (const pid of FREE_MIRROR_PROVIDER_IDS) {
      out[pid] = (modelsByProvider[pid] ?? []).length;
    }
    return out;
  }, [allModels.length, modelsByProvider]);

  const filteredModels = useMemo(
    () =>
      filterFreeKitModels(allModels, {
        provider: tabSelection,
        capability: capFilter,
        query: search,
      }),
    [allModels, capFilter, search, tabSelection],
  );

  const handleTabChange = (next: ProviderTabSelection) => {
    setTabSelection(next);
    if (next !== "all") setActiveProvider(next);
  };

  const handleSync = async () => {
    const targetPids =
      tabSelection === "all"
        ? [...FREE_PROVIDER_IDS, "codebuddy", "chatgpt"]
        : isFreeProviderId(tabSelection) || tabSelection === "codebuddy" || tabSelection === "chatgpt"
          ? [tabSelection]
          : [];
    if (targetPids.length === 0) return;
    setSyncing(true);
    try {
      const results = await Promise.allSettled(
        targetPids.map((pid) => {
          if (pid === "codebuddy") return codebuddyApi.refreshModelsCatalog();
          if (pid === "chatgpt") return chatgptApi.refreshModels();
          return createFreeKitApi(pid).refreshModels();
        }),
      );
      const loadErrors = await load();
      const errors = results.flatMap((result, index) => {
        const pid = targetPids[index] ?? t("status.error");
        if (result.status === "fulfilled") {
          if (pid === "codebuddy") {
            const val = result.value as { catalog_error?: string } | undefined;
            const cbErr = (val?.catalog_error ?? "").trim();
            if (cbErr) return [`CodeBuddy: ${cbErr}`];
          }
          return [];
        }
        const reason: unknown = result.reason;
        return [`${pid}: ${reason instanceof Error ? reason.message : t("status.error")}`];
      });
      if (loadErrors) {
        for (const part of loadErrors.split("; ")) {
          const trimmed = part.trim();
          if (trimmed && !errors.includes(trimmed)) errors.push(trimmed);
        }
      }
      if (errors.length) {
        pushToast(errors.join("; "), "bad");
      } else {
        pushToast(t("freekit.models.synced"), "ok");
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setSyncing(false);
    }
  };

  const handleToggleVisibility = async (model: FreeKitModelEntry) => {
    if (savingModelsRef.current) return;
    savingModelsRef.current = true;
    setSavingModels(true);
    try {
      await saveModelVisibility(model);
    } finally {
      savingModelsRef.current = false;
      setSavingModels(false);
    }
  };

  const saveModelVisibility = async (model: FreeKitModelEntry) => {
    const nextVisible = model.visible === false;
    if (model.provider_id === "codebuddy") {
      const currentList = modelsByProvider["codebuddy"] ?? [];
      const nextExposedIds = currentList
        .filter((m) => (m.id === model.id ? nextVisible : m.visible !== false))
        .map((m) => m.id);
      setModelsByProvider((prev) => ({
        ...prev,
        codebuddy: (prev["codebuddy"] ?? []).map((m) =>
          m.id === model.id ? { ...m, visible: nextVisible, exposed: nextVisible } : m,
        ),
      }));
      try {
        await codebuddyApi.saveExposedModels(nextExposedIds);
      } catch (err) {
        pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
        await load();
      }
      return;
    }
    if (model.provider_id === "chatgpt") {
      const meta = chatgptMeta ?? { new_models_default: "expose" as const, exclude_models: [], expose_models: [] };
      const updated = toggleChatGPTModelExposure(
        model.id,
        nextVisible,
        meta.new_models_default,
        meta.exclude_models,
        meta.expose_models,
      );
      setChatgptMeta({ new_models_default: meta.new_models_default, ...updated });
      setModelsByProvider((prev) => ({
        ...prev,
        chatgpt: (prev["chatgpt"] ?? []).map((m) =>
          m.id === model.id ? { ...m, visible: nextVisible, exposed: nextVisible } : m,
        ),
      }));
      try {
        await chatgptApi.saveModels({
          new_models_default: meta.new_models_default,
          ...updated,
        });
      } catch (err) {
        pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
        await load();
      }
      return;
    }
    if (!isFreeProviderId(model.provider_id)) return;
    setModelsByProvider((prev) => ({
      ...prev,
      [model.provider_id]: (prev[model.provider_id] ?? []).map((m) =>
        m.id === model.id ? { ...m, visible: nextVisible, exposed: nextVisible } : m,
      ),
    }));
    try {
      await createFreeKitApi(model.provider_id).saveModelVisibility({
        model_id: model.id,
        visible: nextVisible,
      });
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
      await load();
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <ProviderTabBar
        value={tabSelection}
        onChange={handleTabChange}
        includeAll
        counts={counts}
        trailing={
          <button
            type="button"
            disabled={syncing || loading || tabSelection === "gemini" || tabSelection === "claude"}
            onClick={() => void handleSync()}
            className="btn-soft-blue inline-flex h-7 shrink-0 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${syncing ? "animate-spin" : ""}`} strokeWidth={1.75} />
            <span>{syncing ? t("freekit.models.syncing") : t("freekit.models.sync")}</span>
          </button>
        }
      />

      {loadError && (
        <div
          role="alert"
          className="shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
        >
          <span className="inline-flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
            <span className="truncate" title={loadError}>{loadError}</span>
          </span>
          <button
            type="button"
            onClick={() => void load()}
            className="btn-secondary inline-flex h-7 shrink-0 items-center px-2 text-xs font-medium"
          >
            {t("freekit.common.retry")}
          </button>
        </div>
      )}

      <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-3.5 py-2">
          <div className="seg-track inline-flex flex-wrap items-center gap-1 rounded-[var(--r-md)] p-0.5">
            {CAP_CHIPS.map((chip) => {
              const active = capFilter === chip.id;
              return (
                <button
                  key={chip.id}
                  type="button"
                  onClick={() => setCapFilter(chip.id)}
                  className={`h-6 rounded-[var(--r-sm)] px-2.5 text-xs whitespace-nowrap transition-colors ${
                    active ? "seg-tab-active font-semibold" : "seg-tab"
                  }`}
                >
                  {t(chip.labelKey)}
                </button>
              );
            })}
          </div>

          <div className="relative w-full sm:w-60">
            <Search
              className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-3)]"
              strokeWidth={1.75}
            />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("freekit.models.searchPlaceholder")}
              aria-label={t("freekit.models.searchPlaceholder")}
              className="h-7 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] pl-8 pr-2 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </div>
        </div>

        <div className="flex-1 min-h-0 overflow-auto">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
              <tr className="border-b border-[var(--border-2)] text-[11px] font-medium text-[var(--text-2)]">
                <th className="px-4 py-2">{t("freekit.models.colModel")}</th>
                <th className="px-4 py-2">{t("freekit.models.colProvider")}</th>
                <th className="px-4 py-2 text-right">{t("freekit.models.colContext")}</th>
                <th className="px-4 py-2">{t("freekit.models.colCaps")}</th>
                <th className="px-4 py-2">{t("freekit.models.colLimits")}</th>
                <th className="px-4 py-2">{t("freekit.models.colVisible")}</th>
                <th className="px-4 py-2 text-right">{t("freekit.models.colTest")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border-1)]">
              {loading && filteredModels.length === 0 ? (
                <tr>
                  <td colSpan={7} className="px-4 py-8 text-center text-xs text-[var(--text-3)]">
                    {t("common.loading")}
                  </td>
                </tr>
              ) : filteredModels.length === 0 ? (
                <tr>
                  <td colSpan={7} className="px-4 py-8 text-center text-xs text-[var(--text-3)]">
                    {t("freekit.models.empty")}
                  </td>
                </tr>
              ) : (
                filteredModels.map((m) => {
                  const pid = isFreeMirrorProviderId(m.provider_id)
                    ? (m.provider_id as FreeMirrorProviderId)
                    : "openrouter";
                  const Mark = getProviderMark(pid);
                  const providerMeta = getFreeProviderMeta(pid);
                  const visible = m.visible !== false;
                  const caps: Array<{ key: string; label: string; tone: "ok" | "neutral" }> = [];
                  if (m.free) caps.push({ key: "free", label: t("freekit.models.capFree"), tone: "ok" });
                  if (m.supports_reasoning) {
                    caps.push({
                      key: "reasoning",
                      label: t("freekit.models.capReasoning"),
                      tone: "neutral",
                    });
                  }
                  if (
                    (m.modalities ?? []).some((x) => {
                      const low = x.toLowerCase();
                      return low.includes("image") || low.includes("vision");
                    })
                  ) {
                    caps.push({ key: "vision", label: t("freekit.models.capVision"), tone: "neutral" });
                  }
                  if (m.supports_tools) {
                    caps.push({ key: "tools", label: t("freekit.models.capTools"), tone: "neutral" });
                  }

                  return (
                    <tr key={`${m.provider_id}:${m.id}`} className="hover:bg-[var(--surface-2)]">
                      <td className="px-4 py-2">
                        <div className="font-mono text-xs font-medium text-[var(--text-1)]">
                          {m.id}
                        </div>
                        {m.alias && (
                          <Badge tone="accent" className="mt-1">
                            alias: {m.alias}
                          </Badge>
                        )}
                      </td>
                      <td className="px-4 py-2 whitespace-nowrap">
                        <div className="inline-flex items-center gap-1.5 text-[var(--text-2)]">
                          <Mark className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                          <span>{providerMeta.shortName}</span>
                        </div>
                      </td>
                      <td className="px-4 py-2 text-right font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                        {m.context_window && m.context_window > 0
                          ? formatCompact(m.context_window, locale)
                          : "—"}
                      </td>
                      <td className="px-4 py-2">
                        <div className="flex flex-wrap gap-1">
                          {caps.map((c) => (
                            <Badge key={c.key} tone={c.tone}>
                              {c.label}
                            </Badge>
                          ))}
                        </div>
                      </td>
                      <td className="px-4 py-2 font-mono text-xs text-[var(--text-2)] whitespace-nowrap">
                        {m.rate_limit_hint || "—"}
                      </td>
                      <td className="px-4 py-2">
                        <input
                          type="checkbox"
                          className="u-checkbox"
                          checked={visible}
                          disabled={savingModels || (!isFreeProviderId(m.provider_id) && m.provider_id !== "codebuddy" && m.provider_id !== "chatgpt")}
                          aria-label={`${m.id} visible`}
                          onChange={() => void handleToggleVisibility(m)}
                        />
                      </td>
                      <td className="px-4 py-2 text-right whitespace-nowrap">
                        <button
                          type="button"
                          onClick={() =>
                            navigateFreeRoute(
                              "hub",
                              "playground",
                              { model: m.id, provider: m.provider_id },
                              onNavigate,
                            )
                          }
                          className="inline-flex h-7 items-center gap-1 rounded-[var(--r-md)] px-2 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface)] hover:text-[var(--text-1)]"
                        >
                          <Play className="h-3 w-3" strokeWidth={1.75} />
                          <span>{t("freekit.models.testBtn")}</span>
                        </button>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
