import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { AlertTriangle, Copy, Eye, Info, RefreshCw, Save } from "lucide-react";
import { opencodeApi } from "../api";
import type {
  OpenCodeConfigPutPayload,
  OpenCodeConfigView,
  OpenCodeRevealResponse,
  OpenCodeSecretInput,
  OpenCodeSecretView,
} from "../types";
import {
  buildAnonymousBackoffPayload,
  isEmbeddedConfig,
  normalizePromptEnvironmentPayload,
  persistSavedSecretRemoval,
  toSecretInputs,
} from "../helpers";
import { OAuthPanel } from "../components/OAuthPanel";
import type { WarpFormState } from "../components/ProxiesPanel";
import { ConfigKeysProxiesSection, type KeyBucket } from "./ConfigKeysProxiesSection";
import { ConfigRuntimeTabs } from "./ConfigRuntimeTabs";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { CodeBlock } from "../../../components/CodeBlock";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import { copyText } from "../../../lib/format";

type ConfigTab = "service" | "connection" | "performance";

export function OpenCodeConfigPage() {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [tab, setTab] = useState<ConfigTab>("service");
  const pendingInvalidFieldRef = useRef<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | null>(null);
  const [config, setConfig] = useState<OpenCodeConfigView | null>(null);
  const [loading, setLoading] = useState(true);
  const [mutating, setMutating] = useState(false);

  // Reveal state
  const [revealPromptOpen, setRevealPromptOpen] = useState(false);
  const [revealing, setRevealing] = useState(false);
  const [revealedData, setRevealedData] = useState<OpenCodeRevealResponse | null>(null);

  // Service fields
  const [listen, setListen] = useState("");
  const [prefer, setPrefer] = useState("go");
  const [anonymous, setAnonymous] = useState(false);
  const [keysDirect, setKeysDirect] = useState(false);
  const [webEnabled, setWebEnabled] = useState(false);
  const [webListen, setWebListen] = useState("");
  const [sessionTtl, setSessionTtl] = useState(1440);

  // Secret keys chips + drafts
  const [expandedKeys, setExpandedKeys] = useState<Record<KeyBucket, boolean>>({
    server_keys: false,
    zen_keys: false,
    go_keys: false,
  });
  const [newKeysText, setNewKeysText] = useState<Record<KeyBucket, string>>({
    server_keys: "",
    zen_keys: "",
    go_keys: "",
  });
  const [pendingKeyRemoval, setPendingKeyRemoval] = useState<{
    bucket: KeyBucket;
    item: OpenCodeSecretView;
  } | null>(null);

  // Proxies & WARP
  const [configResetNonce, setConfigResetNonce] = useState(0);
  const [hasProxyDrafts, setHasProxyDrafts] = useState(false);
  const [proxyInputs, setProxyInputs] = useState<OpenCodeSecretInput[]>([]);
  const [proxyfile, setProxyfile] = useState("");
  const [proxyBindingsText, setProxyBindingsText] = useState("{}");
  const [warp, setWarp] = useState<WarpFormState>({
    enabled: false,
    proxy_fallback: false,
    pool_size: 2,
    stack: "ipv6",
    source_ipv6: "",
  });

  // Upstream & Models
  const [upZen, setUpZen] = useState("");
  const [upGo, setUpGo] = useState("");
  const [upAnon, setUpAnon] = useState("");
  const [promptEnvText, setPromptEnvText] = useState("");
  const [refreshSeconds, setRefreshSeconds] = useState(300);
  const [stripFreeSuffix, setStripFreeSuffix] = useState(false);
  const [freeOnly, setFreeOnly] = useState(false);
  const [activeProbes, setActiveProbes] = useState(false);
  const [backoffThreshold, setBackoffThreshold] = useState("");
  const [backoffBaseHours, setBackoffBaseHours] = useState("");
  const [backoffMaxHours, setBackoffMaxHours] = useState("");
  const [protocolsText, setProtocolsText] = useState("{}");
  const [aliasesText, setAliasesText] = useState("{}");

  // Retry, Performance, Reasoning & Logging
  const [retryMaxAttempts, setRetryMaxAttempts] = useState(3);
  const [retryTimeoutSeconds, setRetryTimeoutSeconds] = useState(60);
  const [streamResumeEnabled, setStreamResumeEnabled] = useState(false);
  const [streamResumeMaxAttempts, setStreamResumeMaxAttempts] = useState(1);
  const [streamResumeTimeout, setStreamResumeTimeout] = useState(60);

  const [maxIdleConns, setMaxIdleConns] = useState(100);
  const [maxIdleConnsPerHost, setMaxIdleConnsPerHost] = useState(20);
  const [maxConnsPerHost, setMaxConnsPerHost] = useState(0);
  const [idleConnTimeout, setIdleConnTimeout] = useState(90);
  const [connectTimeout, setConnectTimeout] = useState(15);
  const [failureCooldown, setFailureCooldown] = useState(60);
  const [attemptTimeout, setAttemptTimeout] = useState(60);
  const [firstEventTimeout, setFirstEventTimeout] = useState(0);
  const [streamIdleTimeout, setStreamIdleTimeout] = useState(0);
  const [maxAnonymousExits, setMaxAnonymousExits] = useState(0);
  const [freeTierBlockSeconds, setFreeTierBlockSeconds] = useState(0);

  const [reasoningEffort, setReasoningEffort] = useState("");
  const [reasoningByModelText, setReasoningByModelText] = useState("{}");

  const [logLevel, setLogLevel] = useState("info");
  const [logRingSize, setLogRingSize] = useState(2000);
  const [logFilePath, setLogFilePath] = useState("");
  const [dumpBodies, setDumpBodies] = useState(false);

  const hydrateFromConfig = useCallback((cfg: OpenCodeConfigView) => {
    setConfig(cfg);
    setListen(cfg.listen ?? "");
    setPrefer(cfg.prefer ?? "go");
    setAnonymous(Boolean(cfg.anonymous));
    setKeysDirect(Boolean(cfg.keys_direct));
    setWebEnabled(Boolean(cfg.webui?.enabled));
    setWebListen(cfg.webui?.listen ?? "");
    setSessionTtl(cfg.webui?.session_ttl_minutes ?? 1440);

    setNewKeysText({ server_keys: "", zen_keys: "", go_keys: "" });
    setHasProxyDrafts(false);
    setConfigResetNonce((n) => n + 1);

    setProxyfile(cfg.proxyfile ?? "");
    setProxyBindingsText(JSON.stringify(cfg.proxy_bindings ?? {}, null, 2));
    setWarp({
      enabled: Boolean(cfg.warp?.enabled),
      proxy_fallback: Boolean(cfg.warp?.proxy_fallback),
      pool_size: cfg.warp?.pool_size || 2,
      stack: cfg.warp?.stack || "ipv6",
      source_ipv6: cfg.warp?.source_ipv6 ?? "",
    });

    setUpZen(cfg.upstream?.zen ?? "");
    setUpGo(cfg.upstream?.go ?? "");
    setUpAnon(cfg.upstream?.anonymous ?? "");
    const envObj = normalizePromptEnvironmentPayload(cfg.upstream?.prompt_environment);
    setPromptEnvText(envObj ? JSON.stringify(envObj, null, 2) : "");

    setRefreshSeconds(cfg.models?.refresh_seconds ?? 300);
    setStripFreeSuffix(Boolean(cfg.models?.strip_free_suffix));
    setFreeOnly(Boolean(cfg.models?.free_only));
    setActiveProbes(Boolean(cfg.models?.active_probes));
    const backoff = cfg.models?.anonymous_backoff;
    setBackoffThreshold(backoff?.threshold ? String(backoff.threshold) : "");
    setBackoffBaseHours(backoff?.base_hours ? String(backoff.base_hours) : "");
    setBackoffMaxHours(backoff?.max_hours ? String(backoff.max_hours) : "");
    setProtocolsText(JSON.stringify(cfg.models?.protocols ?? {}, null, 2));
    setAliasesText(JSON.stringify(cfg.models?.aliases ?? {}, null, 2));

    setRetryMaxAttempts(cfg.retry?.max_attempts ?? 3);
    setRetryTimeoutSeconds(cfg.retry?.timeout_seconds ?? 60);
    setStreamResumeEnabled(Boolean(cfg.retry?.stream_resume_enabled));
    setStreamResumeMaxAttempts(cfg.retry?.stream_resume_max_attempts ?? 1);
    setStreamResumeTimeout(cfg.retry?.stream_resume_timeout ?? 60);

    setMaxIdleConns(cfg.performance?.max_idle_conns ?? 100);
    setMaxIdleConnsPerHost(cfg.performance?.max_idle_conns_per_host ?? 20);
    setMaxConnsPerHost(cfg.performance?.max_conns_per_host ?? 0);
    setIdleConnTimeout(cfg.performance?.idle_conn_timeout_seconds ?? 90);
    setConnectTimeout(cfg.performance?.connect_timeout_seconds ?? 15);
    setFailureCooldown(cfg.performance?.failure_cooldown_seconds ?? 60);
    setAttemptTimeout(cfg.performance?.attempt_timeout_seconds ?? 60);
    setFirstEventTimeout(cfg.performance?.first_event_timeout_seconds ?? 0);
    setStreamIdleTimeout(cfg.performance?.stream_idle_timeout_seconds ?? 0);
    setMaxAnonymousExits(cfg.performance?.max_anonymous_exits ?? 0);
    setFreeTierBlockSeconds(cfg.performance?.free_tier_block_seconds ?? 0);

    setReasoningEffort(cfg.reasoning?.effort ?? "");
    setReasoningByModelText(JSON.stringify(cfg.reasoning?.effort_by_model ?? {}, null, 2));

    setLogLevel(cfg.logging?.level ?? "info");
    setLogRingSize(cfg.logging?.ring_size ?? 2000);
    setLogFilePath(cfg.logging?.file_path ?? "");
    setDumpBodies(Boolean(cfg.logging?.dump_request_bodies));
  }, []);

  const loadConfig = useCallback(async () => {
    setLoading(true);
    try {
      const cfg = await opencodeApi.getConfig();
      hydrateFromConfig(cfg);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setLoading(false);
    }
  }, [hydrateFromConfig, pushToast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  useEffect(() => {
    if (tab !== "connection") return;
    const field = pendingInvalidFieldRef.current;
    if (!field) return;
    pendingInvalidFieldRef.current = null;
    field.focus();
    field.reportValidity();
  }, [tab]);

  const buildSecretInputs = (bucket: KeyBucket): OpenCodeSecretInput[] => {
    const kept = toSecretInputs(config?.[bucket]);
    const added: OpenCodeSecretInput[] = newKeysText[bucket]
      .split(/\r?\n/)
      .map((v) => v.trim())
      .filter(Boolean)
      .map((value) => ({ value }));
    return [...kept, ...added];
  };

  const parseJsonField = <T,>(label: string, raw: string, fallback: T): T => {
    const trimmed = raw.trim();
    if (!trimmed) return fallback;
    try {
      return JSON.parse(trimmed) as T;
    } catch (err) {
      throw new Error(
        t("oc.cfg.invalidJson", label, err instanceof Error ? err.message : String(err)),
      );
    }
  };

  const embeddedMode = isEmbeddedConfig(config);

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!config || mutating) return;

    let parsedBindings: Record<string, string>;
    let parsedPromptEnvRaw: Record<string, unknown> | null;
    let parsedProtocols: Record<string, string>;
    let parsedAliases: Record<string, string>;
    let parsedEffortByModel: Record<string, string>;

    try {
      parsedBindings = parseJsonField("proxy_bindings", proxyBindingsText, {});
      parsedPromptEnvRaw = parseJsonField<Record<string, unknown> | null>(
        "prompt_environment",
        promptEnvText,
        null,
      );
      parsedProtocols = parseJsonField("protocols", protocolsText, {});
      parsedAliases = parseJsonField("aliases", aliasesText, {});
      parsedEffortByModel = parseJsonField("effort_by_model", reasoningByModelText, {});
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
      return;
    }

    const normalizedPromptEnv = normalizePromptEnvironmentPayload(parsedPromptEnvRaw);
    const anonBackoff = buildAnonymousBackoffPayload({
      threshold: backoffThreshold,
      baseHours: backoffBaseHours,
      maxHours: backoffMaxHours,
    });

    setMutating(true);
    try {
      const payload: OpenCodeConfigPutPayload = {
        ...(!embeddedMode
          ? {
              listen,
              server_keys: buildSecretInputs("server_keys"),
              webui: {
                enabled: webEnabled,
                listen: webListen.trim(),
                username: config.webui?.username ?? "",
                session_ttl_minutes: Number(sessionTtl),
              },
            }
          : {}),
        zen_keys: buildSecretInputs("zen_keys"),
        go_keys: buildSecretInputs("go_keys"),
        anonymous,
        keys_direct: keysDirect,
        warp: {
          enabled: warp.enabled,
          proxy_fallback: warp.proxy_fallback,
          pool_size: Number(warp.pool_size),
          stack: warp.stack,
          source_ipv6: warp.source_ipv6.trim(),
        },
        proxies: proxyInputs,
        proxyfile: proxyfile.trim(),
        proxy_bindings: parsedBindings,
        prefer,
        upstream: {
          zen: upZen.trim(),
          go: upGo.trim(),
          anonymous: upAnon.trim(),
          ...(normalizedPromptEnv ? { prompt_environment: normalizedPromptEnv } : {}),
        },
        retry: {
          max_attempts: Number(retryMaxAttempts),
          timeout_seconds: Number(retryTimeoutSeconds),
          stream_resume_enabled: streamResumeEnabled,
          stream_resume_max_attempts: Number(streamResumeMaxAttempts),
          stream_resume_timeout: Number(streamResumeTimeout),
        },
        models: {
          refresh_seconds: Number(refreshSeconds),
          protocols: parsedProtocols,
          aliases: parsedAliases,
          strip_free_suffix: stripFreeSuffix,
          free_only: freeOnly,
          active_probes: activeProbes,
          anonymous_backoff: anonBackoff,
        },
        reasoning: {
          effort: reasoningEffort,
          effort_by_model: parsedEffortByModel,
        },
        performance: {
          max_idle_conns: Number(maxIdleConns),
          max_idle_conns_per_host: Number(maxIdleConnsPerHost),
          max_conns_per_host: Number(maxConnsPerHost),
          idle_conn_timeout_seconds: Number(idleConnTimeout),
          connect_timeout_seconds: Number(connectTimeout),
          failure_cooldown_seconds: Number(failureCooldown),
          attempt_timeout_seconds: Number(attemptTimeout),
          first_event_timeout_seconds: Number(firstEventTimeout),
          stream_idle_timeout_seconds: Number(streamIdleTimeout),
          max_anonymous_exits: Number(maxAnonymousExits),
          free_tier_block_seconds: Number(freeTierBlockSeconds),
        },
        logging: {
          level: logLevel,
          ring_size: Number(logRingSize),
          file_path: logFilePath.trim(),
          dump_request_bodies: dumpBodies,
        },
      };

      const res = await opencodeApi.putConfig(payload);
      hydrateFromConfig(res.config);
      void opencodeApi.getDebugModels().catch(() => undefined);

      if (res.result?.restart_required && res.result.restart_fields?.length) {
        pushToast(
          t("oc.cfg.savedRestart", res.result.restart_fields.join(", ")),
          "info",
        );
      } else {
        pushToast(t("oc.cfg.saved"), "ok");
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setMutating(false);
    }
  };

  const handleReload = async () => {
    if (mutating) return;
    setMutating(true);
    try {
      const res = await opencodeApi.reloadConfig();
      const fresh = await opencodeApi.getConfig();
      hydrateFromConfig(fresh);
      void opencodeApi.getDebugModels().catch(() => undefined);
      pushToast(
        res.restart_required ? t("oc.cfg.reloadedRestart") : t("oc.cfg.reloaded"),
        "ok",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setMutating(false);
    }
  };

  const handleRevealSubmit = async (password: string) => {
    setRevealing(true);
    try {
      const secrets = await opencodeApi.revealSecrets(password);
      setRevealPromptOpen(false);
      setRevealedData(secrets);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setRevealing(false);
    }
  };

  const handleCopyRevealedList = async (items: readonly string[]) => {
    const clean = items.map((v) => v.trim()).filter(Boolean);
    if (clean.length === 0) return;
    const ok = await copyText(clean.join("\n"));
    pushToast(
      ok ? t("oc.cfg.copiedItems", clean.length) : t("common.copyFailed"),
      ok ? "ok" : "bad",
    );
  };

  const keyBucketLabel = (bucket: KeyBucket): string => {
    if (bucket === "zen_keys") return t("oc.cfg.zenKeys");
    if (bucket === "go_keys") return t("oc.cfg.goKeys");
    return t("oc.cfg.serverKeys");
  };

  const handleDeleteSavedProxies = useCallback(
    async (ids: string[]): Promise<boolean> => {
      if (ids.length === 0 || mutating) return false;
      setMutating(true);
      try {
        const res = await persistSavedSecretRemoval({
          bucket: "proxies",
          removeIds: ids,
          getConfig: () => opencodeApi.getConfig(),
          putConfig: (payload) => opencodeApi.putConfig(payload),
        });
        if (!res) return false;
        setConfig(res.config);
        void opencodeApi.getDebugModels().catch(() => undefined);
        if (res.result?.restart_required && res.result.restart_fields?.length) {
          pushToast(
            t("oc.cfg.savedRestart", res.result.restart_fields.join(", ")),
            "info",
          );
        } else {
          pushToast(t("oc.proxy.removed", ids.length), "ok");
        }
        return true;
      } catch (err) {
        pushToast(err instanceof Error ? err.message : String(err), "bad");
        return false;
      } finally {
        setMutating(false);
      }
    },
    [mutating, pushToast, t],
  );

  const handleConfirmRemoveKeyChip = async () => {
    if (!pendingKeyRemoval || mutating) return;
    const { bucket, item } = pendingKeyRemoval;
    setMutating(true);
    try {
      const res = await persistSavedSecretRemoval({
        bucket,
        removeIds: [item.id],
        getConfig: () => opencodeApi.getConfig(),
        putConfig: (payload) => opencodeApi.putConfig(payload),
      });
      setPendingKeyRemoval(null);
      if (!res) return;
      setConfig(res.config);
      void opencodeApi.getDebugModels().catch(() => undefined);
      if (res.result?.restart_required && res.result.restart_fields?.length) {
        pushToast(
          t("oc.cfg.savedRestart", res.result.restart_fields.join(", ")),
          "info",
        );
      } else {
        pushToast(t("oc.cfg.keyRemoved", keyBucketLabel(bucket)), "ok");
      }
    } catch (err) {
      setPendingKeyRemoval(null);
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setMutating(false);
    }
  };

  const hasUnsavedChanges = useMemo(() => {
    if (!config) return false;
    if (
      hasProxyDrafts ||
      newKeysText.server_keys.trim() !== "" ||
      newKeysText.zen_keys.trim() !== "" ||
      newKeysText.go_keys.trim() !== ""
    ) {
      return true;
    }

    const envObj = normalizePromptEnvironmentPayload(config.upstream?.prompt_environment);
    const baselinePromptEnv = envObj ? JSON.stringify(envObj, null, 2) : "";
    const backoff = config.models?.anonymous_backoff;

    return (
      (!embeddedMode &&
        (listen !== (config.listen ?? "") ||
          webEnabled !== Boolean(config.webui?.enabled) ||
          webListen !== (config.webui?.listen ?? "") ||
          sessionTtl !== (config.webui?.session_ttl_minutes ?? 1440))) ||
      prefer !== (config.prefer ?? "go") ||
      anonymous !== Boolean(config.anonymous) ||
      keysDirect !== Boolean(config.keys_direct) ||
      proxyfile !== (config.proxyfile ?? "") ||
      proxyBindingsText !== JSON.stringify(config.proxy_bindings ?? {}, null, 2) ||
      warp.enabled !== Boolean(config.warp?.enabled) ||
      warp.proxy_fallback !== Boolean(config.warp?.proxy_fallback) ||
      warp.pool_size !== (config.warp?.pool_size || 2) ||
      warp.stack !== (config.warp?.stack || "ipv6") ||
      warp.source_ipv6 !== (config.warp?.source_ipv6 ?? "") ||
      upZen !== (config.upstream?.zen ?? "") ||
      upGo !== (config.upstream?.go ?? "") ||
      upAnon !== (config.upstream?.anonymous ?? "") ||
      promptEnvText !== baselinePromptEnv ||
      refreshSeconds !== (config.models?.refresh_seconds ?? 300) ||
      stripFreeSuffix !== Boolean(config.models?.strip_free_suffix) ||
      freeOnly !== Boolean(config.models?.free_only) ||
      activeProbes !== Boolean(config.models?.active_probes) ||
      backoffThreshold !== (backoff?.threshold ? String(backoff.threshold) : "") ||
      backoffBaseHours !== (backoff?.base_hours ? String(backoff.base_hours) : "") ||
      backoffMaxHours !== (backoff?.max_hours ? String(backoff.max_hours) : "") ||
      protocolsText !== JSON.stringify(config.models?.protocols ?? {}, null, 2) ||
      aliasesText !== JSON.stringify(config.models?.aliases ?? {}, null, 2) ||
      retryMaxAttempts !== (config.retry?.max_attempts ?? 3) ||
      retryTimeoutSeconds !== (config.retry?.timeout_seconds ?? 60) ||
      streamResumeEnabled !== Boolean(config.retry?.stream_resume_enabled) ||
      streamResumeMaxAttempts !== (config.retry?.stream_resume_max_attempts ?? 1) ||
      streamResumeTimeout !== (config.retry?.stream_resume_timeout ?? 60) ||
      maxIdleConns !== (config.performance?.max_idle_conns ?? 100) ||
      maxIdleConnsPerHost !== (config.performance?.max_idle_conns_per_host ?? 20) ||
      maxConnsPerHost !== (config.performance?.max_conns_per_host ?? 0) ||
      idleConnTimeout !== (config.performance?.idle_conn_timeout_seconds ?? 90) ||
      connectTimeout !== (config.performance?.connect_timeout_seconds ?? 15) ||
      failureCooldown !== (config.performance?.failure_cooldown_seconds ?? 60) ||
      attemptTimeout !== (config.performance?.attempt_timeout_seconds ?? 60) ||
      firstEventTimeout !== (config.performance?.first_event_timeout_seconds ?? 0) ||
      streamIdleTimeout !== (config.performance?.stream_idle_timeout_seconds ?? 0) ||
      maxAnonymousExits !== (config.performance?.max_anonymous_exits ?? 0) ||
      freeTierBlockSeconds !== (config.performance?.free_tier_block_seconds ?? 0) ||
      reasoningEffort !== (config.reasoning?.effort ?? "") ||
      reasoningByModelText !== JSON.stringify(config.reasoning?.effort_by_model ?? {}, null, 2) ||
      logLevel !== (config.logging?.level ?? "info") ||
      logRingSize !== (config.logging?.ring_size ?? 2000) ||
      logFilePath !== (config.logging?.file_path ?? "") ||
      dumpBodies !== Boolean(config.logging?.dump_request_bodies)
    );
  }, [
    aliasesText,
    anonymous,
    attemptTimeout,
    backoffBaseHours,
    backoffMaxHours,
    backoffThreshold,
    config,
    connectTimeout,
    dumpBodies,
    embeddedMode,
    failureCooldown,
    firstEventTimeout,
    freeOnly,
    freeTierBlockSeconds,
    hasProxyDrafts,
    idleConnTimeout,
    keysDirect,
    listen,
    logFilePath,
    logLevel,
    logRingSize,
    maxAnonymousExits,
    maxConnsPerHost,
    maxIdleConns,
    maxIdleConnsPerHost,
    newKeysText,
    activeProbes,
    prefer,
    promptEnvText,
    protocolsText,
    proxyBindingsText,
    proxyfile,
    reasoningByModelText,
    reasoningEffort,
    refreshSeconds,
    retryMaxAttempts,
    retryTimeoutSeconds,
    sessionTtl,
    streamIdleTimeout,
    streamResumeEnabled,
    streamResumeMaxAttempts,
    streamResumeTimeout,
    stripFreeSuffix,
    upAnon,
    upGo,
    upZen,
    warp,
    webEnabled,
    webListen,
  ]);

  const restartFields = config?.restart_required_fields ?? [];
  const configTabs: ReadonlyArray<{ id: ConfigTab; label: string }> = [
    { id: "service", label: t("oc.cfg.tab.service") },
    { id: "connection", label: t("oc.cfg.tab.connection") },
    { id: "performance", label: t("oc.cfg.tab.performance") },
  ];

  return (
    <>
      <form
        onSubmit={(e) => void handleSave(e)}
        onInvalidCapture={(e) => {
          const field = e.target;
          if (
            tab === "connection" ||
            !(
              field instanceof HTMLInputElement ||
              field instanceof HTMLSelectElement ||
              field instanceof HTMLTextAreaElement
            ) ||
            !field.closest("#oc-config-proxies")
          ) {
            return;
          }
          e.preventDefault();
          pendingInvalidFieldRef.current = field;
          setTab("connection");
        }}
        className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5"
      >
      {/* Restart Required Banner */}
      {restartFields.length > 0 && (
        <div
          role="alert"
          className="shrink-0 flex items-start gap-2 rounded-[var(--r-md)] border border-[var(--warn)] bg-[var(--warn-bg)] px-3 py-1.5 text-xs text-[var(--warn)]"
        >
          <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" strokeWidth={1.75} />
          <span>
            {t(
              "oc.cfg.restartNotice",
              restartFields.join(", "),
              config?.effective?.listen || "—",
              config?.effective?.webui_listen || "—",
            )}
          </span>
        </div>
      )}

      {/* Configuration groups and shared actions */}
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex flex-wrap rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5">
          {configTabs.map((item) => (
            <button
              key={item.id}
              id={`oc-config-${item.id}`}
              type="button"
              aria-pressed={tab === item.id}
              onClick={() => setTab(item.id)}
              className={`rounded-[var(--r-sm)] px-2.5 py-1 text-xs font-medium transition-colors ${
                tab === item.id
                  ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {item.label}
            </button>
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            disabled={mutating || loading}
            onClick={() => void handleReload()}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50 transition-colors"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
              strokeWidth={1.75}
            />
            <span>{t("oc.cfg.reloadBtn")}</span>
          </button>

          <button
            type="button"
            disabled={mutating || loading}
            onClick={() => setRevealPromptOpen(true)}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50 transition-colors"
          >
            <Eye className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("oc.cfg.revealBtn")}</span>
          </button>

          {hasUnsavedChanges && <Badge tone="warn">{t("oc.cfg.unsaved")}</Badge>}

          <button
            type="submit"
            disabled={mutating || loading || !config}
            className="btn-primary inline-flex items-center gap-1 px-3 py-1 text-xs font-medium disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{mutating ? t("oc.common.loading") : t("oc.cfg.saveBtn")}</span>
          </button>
        </div>
      </div>

      <div className="flex-1 min-h-0 lg:overflow-y-auto flex flex-col gap-2.5 pr-0.5">
      {tab === "service" && (
        <div className="flex shrink-0 flex-col gap-2.5">
          {embeddedMode && (
            <div className="panel-subtle shrink-0 flex items-center gap-2 px-3 py-2 text-xs text-[var(--text-2)]">
              <Info className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" strokeWidth={1.75} />
              <span>{t("oc.cfg.embeddedBanner")}</span>
            </div>
          )}

          <div
            className={
              embeddedMode
                ? "grid grid-cols-1 gap-2.5"
                : "grid grid-cols-1 lg:grid-cols-2 gap-2.5"
            }
          >
            <div className="panel-surface flex flex-col gap-2.5 p-3">
              <div
                className={
                  embeddedMode
                    ? "grid grid-cols-1 md:grid-cols-2 gap-3 items-start"
                    : "grid grid-cols-1 sm:grid-cols-2 gap-2.5"
                }
              >
                {!embeddedMode && (
                  <div className="flex flex-col gap-1">
                    <label className="text-xs font-medium text-[var(--text-2)]">
                      {t("oc.cfg.listen")}
                    </label>
                    <input
                      type="text"
                      disabled={mutating}
                      value={listen}
                      onChange={(e) => setListen(e.target.value)}
                      className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)]"
                    />
                  </div>
                )}

                <div className="flex flex-col gap-1">
                  <label className="text-xs font-medium text-[var(--text-2)]">
                    {t("oc.cfg.prefer")}
                  </label>
                  <select
                    disabled={mutating}
                    value={prefer}
                    onChange={(e) => setPrefer(e.target.value)}
                    className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs text-[var(--text-1)]"
                  >
                    <option value="go">{t("oc.cfg.preferGo")}</option>
                    <option value="zen">{t("oc.cfg.preferZen")}</option>
                  </select>
                </div>

                <div className="flex flex-col gap-1.5 pt-0.5">
                  <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      disabled={mutating}
                      checked={anonymous}
                      onChange={(e) => setAnonymous(e.target.checked)}
                    />
                    <span>{t("oc.cfg.anonymous")}</span>
                  </label>
                  <p className="text-[11px] leading-snug text-[var(--text-3)] pl-6">
                    {t("oc.cfg.anonHint")}
                  </p>

                  <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer pt-1">
                    <input
                      type="checkbox"
                      className="u-checkbox"
                      disabled={mutating}
                      checked={keysDirect}
                      onChange={(e) => setKeysDirect(e.target.checked)}
                    />
                    <span>{t("oc.cfg.keysDirect")}</span>
                  </label>
                </div>
              </div>
            </div>

            {!embeddedMode && (
              <div className="panel-surface flex flex-col gap-2 p-3">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                  <div className="flex flex-col gap-1">
                    <label className="text-xs font-medium text-[var(--text-2)]">
                      {t("oc.cfg.webListen")}
                    </label>
                    <input
                      type="text"
                      disabled={mutating}
                      value={webListen}
                      onChange={(e) => setWebListen(e.target.value)}
                      className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)]"
                    />
                  </div>

                  <div className="flex flex-col gap-1">
                    <label className="text-xs font-medium text-[var(--text-2)]">
                      {t("oc.cfg.sessionTtl")}
                    </label>
                    <input
                      type="number"
                      min={5}
                      disabled={mutating}
                      value={sessionTtl}
                      onChange={(e) => setSessionTtl(Number(e.target.value))}
                      className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs text-[var(--text-1)] tabular-nums"
                    />
                  </div>
                </div>

                <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer pt-0.5">
                  <input
                    type="checkbox"
                    className="u-checkbox"
                    disabled={mutating}
                    checked={webEnabled}
                    onChange={(e) => setWebEnabled(e.target.checked)}
                  />
                  <span>{t("oc.cfg.webEnabled")}</span>
                </label>
              </div>
            )}
          </div>

          <OAuthPanel active={tab === "service"} onConnectionChanged={loadConfig} />
        </div>
      )}

      <ConfigKeysProxiesSection
        showKeys={tab === "service"}
        showProxies={tab === "connection"}
        embeddedMode={embeddedMode}
        mutating={mutating}
        config={config}
        resetNonce={configResetNonce}
        expandedKeys={expandedKeys}
        newKeysText={newKeysText}
        onRequestRemoveKeyChip={(bucket, item) => setPendingKeyRemoval({ bucket, item })}
        onToggleExpand={(bucket) =>
          setExpandedKeys((p) => ({ ...p, [bucket]: !p[bucket] }))
        }
        onDraftChange={(bucket, v) =>
          setNewKeysText((p) => ({ ...p, [bucket]: v }))
        }
        proxyfile={proxyfile}
        proxyBindingsText={proxyBindingsText}
        warp={warp}
        onProxyfileChange={setProxyfile}
        onProxyBindingsChange={setProxyBindingsText}
        onWarpChange={setWarp}
        onProxyInputsChange={setProxyInputs}
        onDeleteSavedProxies={handleDeleteSavedProxies}
        onProxyDraftDirtyChange={setHasProxyDrafts}
      />

      {tab !== "service" && (
        <ConfigRuntimeTabs
          tab={tab === "connection" ? "upstream" : "performance"}
          mutating={mutating}
          upZen={upZen}
          setUpZen={setUpZen}
          upGo={upGo}
          setUpGo={setUpGo}
          upAnon={upAnon}
          setUpAnon={setUpAnon}
          promptEnvText={promptEnvText}
          setPromptEnvText={setPromptEnvText}
          refreshSeconds={refreshSeconds}
          setRefreshSeconds={setRefreshSeconds}
          stripFreeSuffix={stripFreeSuffix}
          setStripFreeSuffix={setStripFreeSuffix}
          freeOnly={freeOnly}
          setFreeOnly={setFreeOnly}
          activeProbes={activeProbes}
          setActiveProbes={setActiveProbes}
          backoffThreshold={backoffThreshold}
          setBackoffThreshold={setBackoffThreshold}
          backoffBaseHours={backoffBaseHours}
          setBackoffBaseHours={setBackoffBaseHours}
          backoffMaxHours={backoffMaxHours}
          setBackoffMaxHours={setBackoffMaxHours}
          protocolsText={protocolsText}
          setProtocolsText={setProtocolsText}
          aliasesText={aliasesText}
          setAliasesText={setAliasesText}
          retryMaxAttempts={retryMaxAttempts}
          setRetryMaxAttempts={setRetryMaxAttempts}
          retryTimeoutSeconds={retryTimeoutSeconds}
          setRetryTimeoutSeconds={setRetryTimeoutSeconds}
          streamResumeEnabled={streamResumeEnabled}
          setStreamResumeEnabled={setStreamResumeEnabled}
          streamResumeMaxAttempts={streamResumeMaxAttempts}
          setStreamResumeMaxAttempts={setStreamResumeMaxAttempts}
          streamResumeTimeout={streamResumeTimeout}
          setStreamResumeTimeout={setStreamResumeTimeout}
          maxIdleConns={maxIdleConns}
          setMaxIdleConns={setMaxIdleConns}
          maxIdleConnsPerHost={maxIdleConnsPerHost}
          setMaxIdleConnsPerHost={setMaxIdleConnsPerHost}
          maxConnsPerHost={maxConnsPerHost}
          setMaxConnsPerHost={setMaxConnsPerHost}
          idleConnTimeout={idleConnTimeout}
          setIdleConnTimeout={setIdleConnTimeout}
          connectTimeout={connectTimeout}
          setConnectTimeout={setConnectTimeout}
          failureCooldown={failureCooldown}
          setFailureCooldown={setFailureCooldown}
          attemptTimeout={attemptTimeout}
          setAttemptTimeout={setAttemptTimeout}
          firstEventTimeout={firstEventTimeout}
          setFirstEventTimeout={setFirstEventTimeout}
          streamIdleTimeout={streamIdleTimeout}
          setStreamIdleTimeout={setStreamIdleTimeout}
          maxAnonymousExits={maxAnonymousExits}
          setMaxAnonymousExits={setMaxAnonymousExits}
          freeTierBlockSeconds={freeTierBlockSeconds}
          setFreeTierBlockSeconds={setFreeTierBlockSeconds}
          reasoningEffort={reasoningEffort}
          setReasoningEffort={setReasoningEffort}
          reasoningByModelText={reasoningByModelText}
          setReasoningByModelText={setReasoningByModelText}
          logLevel={logLevel}
          setLogLevel={setLogLevel}
          logRingSize={logRingSize}
          setLogRingSize={setLogRingSize}
          logFilePath={logFilePath}
          setLogFilePath={setLogFilePath}
          dumpBodies={dumpBodies}
          setDumpBodies={setDumpBodies}
        />
      )}
      </div>
    </form>

      {/* Reveal Password PromptModal */}
      <PromptModal
        open={revealPromptOpen}
        title={t("oc.cfg.revealTitle")}
        label={t("oc.cfg.revealPrompt")}
        inputType="password"
        confirmLabel={t("oc.cfg.revealAction")}
        cancelLabel={t("oc.common.cancel")}
        busy={revealing}
        onCancel={() => setRevealPromptOpen(false)}
        onSubmit={(pw) => void handleRevealSubmit(pw)}
      />

      {/* Revealed Secrets Modal */}
      <Modal
        open={revealedData !== null}
        title={t("oc.cfg.revealModalTitle")}
        maxWidth="max-w-2xl"
        onClose={() => setRevealedData(null)}
        footer={
          <button
            type="button"
            onClick={() => setRevealedData(null)}
            className="btn-primary px-3.5 py-1.5 text-xs font-medium"
          >
            {t("oc.common.close")}
          </button>
        }
      >
        <div className="space-y-2.5">
          {revealedData &&
            ((revealedData.proxies?.length ?? 0) > 0 ||
              (revealedData.zen_keys?.length ?? 0) > 0 ||
              (revealedData.go_keys?.length ?? 0) > 0) && (
              <div className="flex flex-wrap items-center gap-1.5">
                {(revealedData.proxies?.length ?? 0) > 0 && (
                  <button
                    type="button"
                    onClick={() => void handleCopyRevealedList(revealedData.proxies ?? [])}
                    className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                  >
                    <Copy className="h-3.5 w-3.5" />
                    <span>{t("oc.cfg.copyRevealedProxies", revealedData.proxies.length)}</span>
                  </button>
                )}
                {(revealedData.zen_keys?.length ?? 0) > 0 && (
                  <button
                    type="button"
                    onClick={() => void handleCopyRevealedList(revealedData.zen_keys ?? [])}
                    className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                  >
                    <Copy className="h-3.5 w-3.5" />
                    <span>{t("oc.cfg.copyRevealedZen", revealedData.zen_keys.length)}</span>
                  </button>
                )}
                {(revealedData.go_keys?.length ?? 0) > 0 && (
                  <button
                    type="button"
                    onClick={() => void handleCopyRevealedList(revealedData.go_keys ?? [])}
                    className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                  >
                    <Copy className="h-3.5 w-3.5" />
                    <span>{t("oc.cfg.copyRevealedGo", revealedData.go_keys.length)}</span>
                  </button>
                )}
              </div>
            )}
          <CodeBlock
            label="JSON"
            code={revealedData ? JSON.stringify(revealedData, null, 2) : ""}
          />
        </div>
      </Modal>

      <ConfirmModal
        open={pendingKeyRemoval !== null}
        title={t("oc.cfg.removeKeyTitle")}
        message={
          pendingKeyRemoval
            ? t(
                "oc.cfg.removeKeyConfirm",
                pendingKeyRemoval.item.display,
                keyBucketLabel(pendingKeyRemoval.bucket),
              )
            : ""
        }
        confirmLabel={t("oc.common.remove")}
        cancelLabel={t("oc.common.cancel")}
        danger
        busy={mutating}
        onCancel={() => setPendingKeyRemoval(null)}
        onConfirm={() => void handleConfirmRemoveKeyChip()}
      />
    </>
  );
}
