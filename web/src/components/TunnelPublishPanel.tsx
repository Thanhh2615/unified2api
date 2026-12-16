import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  Globe,
  Play,
  RefreshCw,
  Save,
  ShieldAlert,
  Square,
  Trash2,
} from "lucide-react";
import { apiRequest, resolveGatewayOrigin } from "../lib/api";
import { copyText } from "../lib/format";
import { buildHash } from "../lib/routing";
import { useI18n } from "../i18n";
import { Badge, type BadgeTone } from "./Badge";
import { useToast } from "./Toast";
import type { HubSettingsView, TunnelConfigUpdate, TunnelProvider, TunnelStatus } from "../types/hub";

type BackendChoice = "cloudflare_named" | "cloudflare_quick" | "tailscale" | "ngrok";

type PendingAction = "" | "config" | "public" | "credentials" | "start" | "stop";

interface BackendOption {
  choice: BackendChoice;
  provider: TunnelProvider;
  mode: string;
  backendKey: string;
  labelKey: string;
  hintKey: string;
  sseSupported: boolean;
  recommended: boolean;
}

const BACKEND_OPTIONS: readonly BackendOption[] = [
  {
    choice: "cloudflare_named",
    provider: "cloudflared",
    mode: "named",
    backendKey: "cloudflared",
    labelKey: "hub.publish.backend.cloudflareNamed",
    hintKey: "hub.publish.hint.cloudflareNamed",
    sseSupported: true,
    recommended: true,
  },
  {
    choice: "tailscale",
    provider: "tailscale",
    mode: "",
    backendKey: "tailscale",
    labelKey: "hub.publish.backend.tailscale",
    hintKey: "hub.publish.hint.tailscale",
    sseSupported: true,
    recommended: false,
  },
  {
    choice: "ngrok",
    provider: "ngrok",
    mode: "",
    backendKey: "ngrok",
    labelKey: "hub.publish.backend.ngrok",
    hintKey: "hub.publish.hint.ngrok",
    sseSupported: true,
    recommended: false,
  },
  {
    choice: "cloudflare_quick",
    provider: "cloudflared",
    mode: "quick",
    backendKey: "cloudflared",
    labelKey: "hub.publish.backend.cloudflareQuick",
    hintKey: "hub.publish.hint.cloudflareQuick",
    sseSupported: false,
    recommended: false,
  },
];

const PHASE_TONE: Record<TunnelStatus["phase"], BadgeTone> = {
  stopped: "neutral",
  starting: "warn",
  running: "ok",
  error: "bad",
};

const INPUT_CLASS =
  "w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)] outline-none focus:border-[var(--accent-border)]";

function readBackendChoice(status: TunnelStatus | null): BackendChoice {
  const provider = status?.config.provider ?? status?.provider ?? "";
  if (provider === "tailscale") return "tailscale";
  if (provider === "ngrok") return "ngrok";
  if (provider === "cloudflared") {
    const mode = status?.config.cloudflare_mode ?? status?.mode ?? "";
    return mode === "quick" ? "cloudflare_quick" : "cloudflare_named";
  }
  return "cloudflare_named";
}

function buildBackendConfigUpdate(option: BackendOption): TunnelConfigUpdate {
  if (option.provider === "cloudflared") {
    return { provider: option.provider, cloudflare_mode: option.mode };
  }
  return { provider: option.provider };
}

function CopyableUrlRow({ label, value }: { label: string; value: string }) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    if (value === "") return;
    const ok = await copyText(value);
    if (ok) {
      setCopied(true);
      pushToast(t("common.copied"), "ok");
      window.setTimeout(() => setCopied(false), 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  return (
    <div className="flex items-center gap-2 text-[11px] text-[var(--text-2)]">
      <span className="shrink-0 font-medium text-[var(--text-3)] min-w-[116px]">{label}</span>
      <code className="min-w-0 flex-1 truncate font-mono text-[var(--text-1)] tabular-nums" title={value || undefined}>
        {value || "—"}
      </code>
      <button
        type="button"
        onClick={() => void handleCopy()}
        disabled={value === ""}
        title={t("common.copy")}
        aria-label={`${t("common.copy")}: ${label}`}
        className="shrink-0 touch-manipulation rounded-[var(--r-sm)] p-1 text-[var(--text-3)] transition-colors hover:bg-[var(--bg-subtle)] hover:text-[var(--text-1)] disabled:opacity-40"
      >
        {copied ? (
          <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
        ) : (
          <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
        )}
      </button>
    </div>
  );
}

export function TunnelPublishPanel({
  gatewayListen,
  publicGatewayUrl = "",
  onPublicGatewayUrlSaved,
}: {
  gatewayListen: string;
  publicGatewayUrl?: string;
  onPublicGatewayUrlSaved?: (value: string) => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [status, setStatus] = useState<TunnelStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [pending, setPending] = useState<PendingAction>("");
  const [choice, setChoice] = useState<BackendChoice>("cloudflare_named");
  const [publicUrlDraft, setPublicUrlDraft] = useState(publicGatewayUrl);
  const [cloudflareToken, setCloudflareToken] = useState("");
  const [cloudflareHostname, setCloudflareHostname] = useState("");
  const [ngrokAuthtoken, setNgrokAuthtoken] = useState("");
  const [ngrokDomain, setNgrokDomain] = useState("");

  useEffect(() => {
    setPublicUrlDraft(publicGatewayUrl);
  }, [publicGatewayUrl]);

  const applyStatus = useCallback((next: TunnelStatus) => {
    setStatus(next);
    setChoice(readBackendChoice(next));
    setCloudflareHostname(next.config.cloudflare_hostname ?? "");
    setNgrokDomain(next.config.ngrok_domain ?? "");
  }, []);

  const loadStatus = useCallback(async () => {
    try {
      const res = await apiRequest<TunnelStatus>("/api/hub/tunnel");
      applyStatus(res);
      setLoadError("");
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      setLoadError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setLoading(false);
    }
  }, [applyStatus, t]);

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  useEffect(() => {
    if (status?.phase !== "starting") return;
    const timer = window.setInterval(() => {
      if (!document.hidden) void loadStatus();
    }, 2000);
    return () => window.clearInterval(timer);
  }, [status?.phase, loadStatus]);

  const selectedOption = BACKEND_OPTIONS.find((option) => option.choice === choice) ?? BACKEND_OPTIONS[0];
  const backendStatus = status?.backends[selectedOption?.backendKey ?? ""];
  const running = status?.running === true;
  const starting = status?.phase === "starting";
  const busy = pending !== "";
  const effectiveOrigin = resolveGatewayOrigin(
    gatewayListen,
    publicUrlDraft,
    running ? status?.public_url : undefined,
  );
  const apiUrl = status?.api_url ?? `${effectiveOrigin}/v1`;
  const isCloudflareNamed = selectedOption?.choice === "cloudflare_named";
  const isNgrok = selectedOption?.choice === "ngrok";
  const showQuickWarning = selectedOption?.choice === "cloudflare_quick";
  const showRunningSseWarning = running && status?.sse_supported === false;

  const hasCredentialOrDomainChanges =
    cloudflareToken.trim() !== "" ||
    ngrokAuthtoken.trim() !== "" ||
    cloudflareHostname.trim() !== (status?.config.cloudflare_hostname ?? "") ||
    ngrokDomain.trim() !== (status?.config.ngrok_domain ?? "");

  const collectPendingSettingsUpdate = (): TunnelConfigUpdate => {
    const update: TunnelConfigUpdate = {};
    const token = cloudflareToken.trim();
    const authtoken = ngrokAuthtoken.trim();
    const hostname = cloudflareHostname.trim();
    const domain = ngrokDomain.trim();
    if (token !== "") update.cloudflare_token = token;
    if (authtoken !== "") update.ngrok_authtoken = authtoken;
    if (hostname !== (status?.config.cloudflare_hostname ?? "")) update.cloudflare_hostname = hostname;
    if (domain !== (status?.config.ngrok_domain ?? "")) update.ngrok_domain = domain;
    return update;
  };

  const handleSavePublicUrl = async (e?: FormEvent) => {
    e?.preventDefault();
    if (busy || publicUrlDraft.trim() === publicGatewayUrl.trim()) return;
    setPending("public");
    try {
      const res = await apiRequest<HubSettingsView>("/api/hub/settings", {
        method: "PUT",
        body: JSON.stringify({ public_gateway_url: publicUrlDraft.trim() }),
      });
      const saved = res.public_gateway_url ?? "";
      setPublicUrlDraft(saved);
      onPublicGatewayUrlSaved?.(saved);
      pushToast(t("hub.publish.publicUrlSaved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setPending("");
    }
  };

  const saveTunnelConfig = async (update: TunnelConfigUpdate, successKey?: string): Promise<boolean> => {
    try {
      const res = await apiRequest<TunnelStatus>("/api/hub/tunnel/config", {
        method: "PUT",
        body: JSON.stringify(update),
      });
      applyStatus(res);
      if (successKey) {
        pushToast(t(successKey), "ok");
      }
      return true;
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
      return false;
    }
  };

  const handleSelectBackend = async (option: BackendOption) => {
    if (busy || option.choice === choice) return;
    setChoice(option.choice);
    setPending("config");
    try {
      await saveTunnelConfig(buildBackendConfigUpdate(option), "hub.publish.configSaved");
    } finally {
      setPending("");
    }
  };

  const handleSaveCredentials = async (e?: FormEvent) => {
    e?.preventDefault();
    const update = collectPendingSettingsUpdate();
    if (busy || Object.keys(update).length === 0) return;
    setPending("credentials");
    try {
      const saved = await saveTunnelConfig(update, "hub.publish.credentialsSaved");
      if (saved) {
        setCloudflareToken("");
        setNgrokAuthtoken("");
      }
    } finally {
      setPending("");
    }
  };

  const handleClearCredential = async (field: "cloudflare_token" | "ngrok_authtoken") => {
    if (busy) return;
    setPending("credentials");
    try {
      const update: TunnelConfigUpdate =
        field === "cloudflare_token" ? { clear_cloudflare_token: true } : { clear_ngrok_authtoken: true };
      const cleared = await saveTunnelConfig(update, "hub.publish.credentialsCleared");
      if (cleared) {
        if (field === "cloudflare_token") setCloudflareToken("");
        else setNgrokAuthtoken("");
      }
    } finally {
      setPending("");
    }
  };

  const handleStart = async () => {
    if (!status || !selectedOption || busy) return;
    setPending("start");
    try {
      const preStartUpdate: TunnelConfigUpdate = {
        ...((status.config.provider ?? "") === "" ? buildBackendConfigUpdate(selectedOption) : {}),
        ...collectPendingSettingsUpdate(),
      };
      if (Object.keys(preStartUpdate).length > 0) {
        const configured = await saveTunnelConfig(preStartUpdate);
        if (!configured) return;
        setCloudflareToken("");
        setNgrokAuthtoken("");
      }
      const res = await apiRequest<TunnelStatus>("/api/hub/tunnel/start", {
        method: "POST",
        body: "{}",
      });
      applyStatus(res);
      pushToast(t("hub.publish.started"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
      await loadStatus();
    } finally {
      setPending("");
    }
  };

  const handleStop = async () => {
    if (busy) return;
    setPending("stop");
    try {
      const res = await apiRequest<TunnelStatus>("/api/hub/tunnel/stop", {
        method: "POST",
        body: "{}",
      });
      applyStatus(res);
      pushToast(t("hub.publish.stopped"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setPending("");
    }
  };

  const goToApiKeys = () => {
    window.location.hash = buildHash("hub", "keys");
  };

  return (
    <section className="panel-surface p-3 space-y-2.5">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <Globe className="mt-0.5 h-4 w-4 shrink-0 text-[var(--accent-text)]" strokeWidth={1.75} />
          <div className="min-w-0">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("hub.publish.title")}</h2>
            <p className="text-[11px] text-[var(--text-2)]">{t("hub.publish.subtitle")}</p>
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          {status && (
            <Badge tone={PHASE_TONE[status.phase]} className="font-mono">
              <span>{t(`hub.publish.phase.${status.phase}`)}</span>
            </Badge>
          )}
          <button
            type="button"
            onClick={() => void loadStatus()}
            title={t("common.refresh")}
            aria-label={t("common.refresh")}
            className="btn-secondary inline-flex h-8 w-8 touch-manipulation items-center justify-center text-xs font-medium"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
          </button>
        </div>
      </div>

      {loadError !== "" && (
        <div
          role="alert"
          className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)] break-all"
        >
          {loadError}
        </div>
      )}

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start">
        <div className="space-y-2.5 min-w-0">
          <form onSubmit={(e) => void handleSavePublicUrl(e)} className="panel-subtle p-2.5 space-y-1.5">
            <label htmlFor="hub-public-gateway-url" className="block text-xs font-medium text-[var(--text-2)]">
              {t("hub.publish.publicUrlLabel")}
            </label>
            <div className="flex items-center gap-1.5">
              <input
                id="hub-public-gateway-url"
                type="url"
                inputMode="url"
                spellCheck={false}
                autoComplete="off"
                value={publicUrlDraft}
                onChange={(e) => setPublicUrlDraft(e.target.value)}
                placeholder={t("hub.publish.publicUrlPlaceholder")}
                className={`${INPUT_CLASS} min-w-0 flex-1 font-mono`}
              />
              <button
                type="submit"
                disabled={busy || publicUrlDraft.trim() === publicGatewayUrl.trim()}
                className="btn-primary inline-flex h-8 shrink-0 touch-manipulation items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{pending === "public" ? t("common.saving") : t("common.save")}</span>
              </button>
            </div>
            <p className="text-[11px] text-[var(--text-3)]">{t("hub.publish.publicUrlHint")}</p>
            <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--text-2)]">
              <span className="font-medium text-[var(--text-3)]">{t("hub.publish.effectiveOrigin")}</span>
              <code className="font-mono text-[var(--text-1)] break-all tabular-nums">{effectiveOrigin}</code>
            </div>
          </form>

          {status && !status.has_enabled_api_keys && (
            <div
              role="status"
              className="rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 space-y-1.5 text-xs text-[var(--warn)]"
            >
              <div className="flex items-center gap-1.5 font-medium">
                <ShieldAlert className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                <span>{t("hub.publish.keysGuardTitle")}</span>
              </div>
              <p>{t("hub.publish.keysGuard")}</p>
              <button
                type="button"
                onClick={goToApiKeys}
                className="btn-secondary inline-flex h-7 items-center touch-manipulation px-2.5 text-[11px] font-medium"
              >
                {t("hub.publish.keysGuardAction")}
              </button>
            </div>
          )}

          <fieldset className="space-y-1.5">
            <legend className="text-xs font-medium text-[var(--text-1)]">{t("hub.publish.backendLabel")}</legend>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
              {BACKEND_OPTIONS.map((option) => {
                const selected = option.choice === choice;
                return (
                  <label
                    key={option.choice}
                    className={`flex items-start gap-2 rounded-[var(--r-md)] border px-2.5 py-2 text-xs transition-colors ${
                      selected
                        ? "border-[var(--btn-blue-border)] bg-[var(--accent-soft)]"
                        : "border-[var(--border-2)] bg-[var(--surface-2)] hover:bg-[var(--surface-3)]"
                    } ${busy ? "cursor-not-allowed opacity-70" : "cursor-pointer"}`}
                  >
                    <input
                      type="radio"
                      name="hub-tunnel-backend"
                      className="mt-0.5 h-3.5 w-3.5 shrink-0 cursor-pointer accent-[var(--accent)]"
                      checked={selected}
                      disabled={busy}
                      onChange={() => void handleSelectBackend(option)}
                    />
                    <span className="min-w-0 flex-1 space-y-1">
                      <span className="flex flex-wrap items-center gap-1">
                        <span className="font-medium text-[var(--text-1)]">{t(option.labelKey)}</span>
                        {option.recommended && <Badge tone="accent">{t("hub.publish.recommended")}</Badge>}
                        {option.sseSupported ? (
                          <Badge tone="ok">{t("hub.publish.sse")}</Badge>
                        ) : (
                          <Badge tone="warn">{t("hub.publish.noSse")}</Badge>
                        )}
                      </span>
                      <span className="block text-[11px] leading-snug text-[var(--text-3)]">
                        {t(option.hintKey)}
                      </span>
                    </span>
                  </label>
                );
              })}
            </div>
          </fieldset>

          {showQuickWarning && (
            <div
              role="alert"
              className="rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 text-xs text-[var(--warn)]"
            >
              {t("hub.publish.quickSseWarning")}
            </div>
          )}
        </div>

        <div className="space-y-2.5 min-w-0">
          <div className="panel-subtle p-2.5 space-y-1.5 text-xs">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[var(--text-2)]">{t("hub.publish.binaryStatus")}</span>
              {backendStatus?.installed ? (
                <Badge tone="ok">{t("hub.publish.binaryInstalled")}</Badge>
              ) : (
                <Badge tone="bad">{t("hub.publish.binaryMissing")}</Badge>
              )}
              {backendStatus?.binary_path && (
                <code className="font-mono text-[11px] text-[var(--text-3)] break-all">
                  {backendStatus.binary_path}
                </code>
              )}
            </div>
            {!backendStatus?.installed && backendStatus?.install_url && (
              <a
                href={backendStatus.install_url}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1 text-[11px] font-medium text-[var(--accent-text)] hover:underline"
              >
                <ExternalLink className="h-3 w-3 shrink-0" strokeWidth={1.75} />
                <span>{t("hub.publish.installLink")}</span>
              </a>
            )}
          </div>

          {(isCloudflareNamed || isNgrok) && (
            <form onSubmit={(e) => void handleSaveCredentials(e)} className="panel-subtle p-2.5 space-y-2 text-xs">
              <h3 className="text-xs font-medium text-[var(--text-1)]">{t("hub.publish.credentialsSection")}</h3>

              {isCloudflareNamed && (
                <div className="space-y-2">
                  <div className="space-y-1">
                    <div className="flex flex-wrap items-center justify-between gap-1.5">
                      <label htmlFor="hub-tunnel-cloudflare-token" className="text-[var(--text-2)]">
                        {t("hub.publish.cloudflareToken")}
                      </label>
                      {status?.has_cloudflare_token && <Badge tone="ok">{t("hub.publish.tokenStored")}</Badge>}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <input
                        id="hub-tunnel-cloudflare-token"
                        type="password"
                        autoComplete="new-password"
                        spellCheck={false}
                        value={cloudflareToken}
                        onChange={(e) => setCloudflareToken(e.target.value)}
                        placeholder={
                          status?.has_cloudflare_token
                            ? t("hub.publish.tokenSaved")
                            : t("hub.publish.tokenPlaceholder")
                        }
                        className={`${INPUT_CLASS} min-w-0 flex-1 font-mono`}
                      />
                      {status?.has_cloudflare_token && (
                        <button
                          type="button"
                          onClick={() => void handleClearCredential("cloudflare_token")}
                          disabled={busy}
                          title={t("hub.publish.clearCredentials")}
                          aria-label={t("hub.publish.clearCredentials")}
                          className="btn-danger inline-flex h-7 w-7 shrink-0 touch-manipulation items-center justify-center disabled:opacity-40"
                        >
                          <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                        </button>
                      )}
                    </div>
                  </div>

                  <label className="block space-y-1">
                    <span className="block text-[var(--text-2)]">{t("hub.publish.cloudflareHostname")}</span>
                    <input
                      type="text"
                      spellCheck={false}
                      autoComplete="off"
                      value={cloudflareHostname}
                      onChange={(e) => setCloudflareHostname(e.target.value)}
                      placeholder={t("hub.publish.cloudflareHostnamePlaceholder")}
                      className={`${INPUT_CLASS} font-mono`}
                    />
                  </label>
                </div>
              )}

              {isNgrok && (
                <div className="space-y-2">
                  <div className="space-y-1">
                    <div className="flex flex-wrap items-center justify-between gap-1.5">
                      <label htmlFor="hub-tunnel-ngrok-authtoken" className="text-[var(--text-2)]">
                        {t("hub.publish.ngrokAuthtoken")}
                      </label>
                      {status?.has_ngrok_authtoken && <Badge tone="ok">{t("hub.publish.tokenStored")}</Badge>}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <input
                        id="hub-tunnel-ngrok-authtoken"
                        type="password"
                        autoComplete="new-password"
                        spellCheck={false}
                        value={ngrokAuthtoken}
                        onChange={(e) => setNgrokAuthtoken(e.target.value)}
                        placeholder={
                          status?.has_ngrok_authtoken
                            ? t("hub.publish.tokenSaved")
                            : t("hub.publish.tokenPlaceholder")
                        }
                        className={`${INPUT_CLASS} min-w-0 flex-1 font-mono`}
                      />
                      {status?.has_ngrok_authtoken && (
                        <button
                          type="button"
                          onClick={() => void handleClearCredential("ngrok_authtoken")}
                          disabled={busy}
                          title={t("hub.publish.clearCredentials")}
                          aria-label={t("hub.publish.clearCredentials")}
                          className="btn-danger inline-flex h-7 w-7 shrink-0 touch-manipulation items-center justify-center disabled:opacity-40"
                        >
                          <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                        </button>
                      )}
                    </div>
                  </div>

                  <label className="block space-y-1">
                    <span className="block text-[var(--text-2)]">{t("hub.publish.ngrokDomain")}</span>
                    <input
                      type="text"
                      spellCheck={false}
                      autoComplete="off"
                      value={ngrokDomain}
                      onChange={(e) => setNgrokDomain(e.target.value)}
                      placeholder={t("hub.publish.ngrokDomainPlaceholder")}
                      className={`${INPUT_CLASS} font-mono`}
                    />
                  </label>
                </div>
              )}

              <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                <p className="text-[11px] text-[var(--text-3)] flex-1 min-w-[160px]">{t("hub.publish.tokenHint")}</p>
                <button
                  type="submit"
                  disabled={busy || !hasCredentialOrDomainChanges}
                  className="btn-primary inline-flex h-8 shrink-0 touch-manipulation items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
                >
                  <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{pending === "credentials" ? t("common.saving") : t("hub.publish.saveCredentials")}</span>
                </button>
              </div>
            </form>
          )}

          <div
            aria-live="polite"
            className={`rounded-[var(--r-md)] border p-2.5 space-y-2 ${
              running
                ? "border-[var(--btn-blue-border)] bg-[var(--surface-2)]"
                : "border-[var(--border-2)] bg-[var(--surface-2)]"
            }`}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--text-1)]">{t("hub.publish.statusSection")}</span>
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => void handleStart()}
                  disabled={busy || running || starting || status?.has_enabled_api_keys === false}
                  title={status?.has_enabled_api_keys === false ? t("hub.publish.keysGuard") : undefined}
                  className="btn-primary inline-flex h-8 touch-manipulation items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
                >
                  <Play className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{pending === "start" ? t("hub.publish.starting") : t("hub.publish.start")}</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleStop()}
                  disabled={busy || (!running && !starting)}
                  className="btn-secondary inline-flex h-8 touch-manipulation items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-60"
                >
                  <Square className="h-3.5 w-3.5" strokeWidth={1.75} />
                  <span>{pending === "stop" ? t("hub.publish.stopping") : t("hub.publish.stop")}</span>
                </button>
              </div>
            </div>

            {loading && !status ? (
              <p className="text-[11px] text-[var(--text-3)]">{t("common.loading")}</p>
            ) : (
              <div className="space-y-1">
                <CopyableUrlRow label={t("hub.publish.publicUrl")} value={status?.public_url ?? ""} />
                <CopyableUrlRow label={t("hub.publish.apiUrl")} value={apiUrl} />
                <CopyableUrlRow label={t("hub.publish.targetUrl")} value={status?.target_url ?? ""} />
              </div>
            )}

            {!running && !starting && (
              <p className="text-[11px] text-[var(--text-3)]">{t("hub.publish.stoppedHint")}</p>
            )}

            {showRunningSseWarning && (
              <div
                role="alert"
                className="rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 text-xs text-[var(--warn)]"
              >
                {t("hub.publish.quickSseWarning")}
              </div>
            )}

            {status?.phase === "error" && status.last_error && (
              <div
                role="alert"
                className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-[11px] text-[var(--bad)] space-y-0.5"
              >
                <span className="block font-medium">{t("hub.publish.lastError")}</span>
                <code className="block font-mono break-all">{status.last_error}</code>
              </div>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}
