import { useCallback, useEffect, useRef, useState } from "react";
import {
  AlertTriangle,
  Check,
  Copy,
  FolderOpen,
  Globe,
  KeyRound,
  Plug,
  RefreshCw,
  ScanSearch,
  Unplug,
} from "lucide-react";
import { Badge } from "../../../components/Badge";
import { StatusBar } from "../../../components/StatusIndicator";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import { copyText, formatNumber } from "../../../lib/format";
import { hubBridgeApi } from "./api";
import { useFreeKitI18n } from "./i18n";
import type {
  BridgePairCodeResponse,
  BridgeStatusResponse,
  LocalScanResponse,
} from "./types";

export type BridgeModalTab = "extension" | "scan";

function formatCountdownMMSS(expiresAtIso: string | undefined, nowMs: number): string {
  if (!expiresAtIso) return "0:00";
  const target = Date.parse(expiresAtIso);
  if (!Number.isFinite(target)) return "0:00";
  const remainSec = Math.max(0, Math.ceil((target - nowMs) / 1000));
  const m = Math.floor(remainSec / 60);
  const s = remainSec % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

function formatShortTime(iso: string | undefined, locale: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

// Badge tone for a Bridge sync event. "updated"/"unchanged" are cookie-rotation successes:
// they must never borrow the failure colour, or a healthy rotation reads as an error.
export function bridgeStatusBadgeTone(status: string): "ok" | "warn" | "bad" | "neutral" {
  switch (status) {
    case "added":
    case "updated":
      return "ok";
    case "exists":
    case "unchanged":
      return "neutral";
    case "failed":
    case "invalid":
      return "bad";
    default:
      return "warn";
  }
}

// Label key for a Bridge sync event. Unknown statuses fall back to the failure label so a
// status the UI does not model is never silently rendered as a success.
export function bridgeStatusLabelKey(status: string): string {
  switch (status) {
    case "added":
      return "freekit.bridge.statusAdded";
    case "updated":
      return "freekit.bridge.statusUpdated";
    case "unchanged":
      return "freekit.bridge.statusUnchanged";
    case "exists":
      return "freekit.bridge.statusExists";
    default:
      return "freekit.bridge.statusFailed";
  }
}

const SUPPORTED_BRIDGE_PROVIDERS = [
  "Claude.ai",
  "Gemini",
  "ChatGPT",
  "CodeBuddy",
  "OpenRouter",
  "Cloudflare",
  "NVIDIA NIM",
  "Command Code",
] as const;

const EXTRA_LOCAL_SCAN_SOURCES = [
  "~/.codex/auth.json",
  "~/.codebuddy/.info",
  "CODEBUDDY_API_KEY",
] as const;

export function BrowserBridgeModal({
  open,
  initialTab = "extension",
  onClose,
  onSynced,
}: {
  open: boolean;
  initialTab?: BridgeModalTab;
  onClose: () => void;
  onSynced?: () => void;
}) {
  const { t, lang, locale } = useFreeKitI18n();
  const { pushToast } = useToast();

  const [tab, setTab] = useState<BridgeModalTab>(initialTab);
  const [status, setStatus] = useState<BridgeStatusResponse | null>(null);
  const [statusError, setStatusError] = useState("");
  const [loading, setLoading] = useState(false);
  const [pairCode, setPairCode] = useState<BridgePairCodeResponse | null>(null);
  const [generating, setGenerating] = useState(false);
  const [disconnecting, setDisconnecting] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [scanResult, setScanResult] = useState<LocalScanResponse | null>(null);
  const [copiedId, setCopiedId] = useState("");
  const [nowMs, setNowMs] = useState(() => Date.now());

  const copyTimerRef = useRef<number | null>(null);
  const callbacksRef = useRef({ onClose, onSynced, pushToast, t });
  callbacksRef.current = { onClose, onSynced, pushToast, t };

  const loadStatus = useCallback(
    async (signal?: AbortSignal, challengeId?: string): Promise<BridgeStatusResponse | null> => {
      setLoading(true);
      setStatusError("");
      try {
        const res = await hubBridgeApi.getStatus(signal, challengeId);
        if (!signal?.aborted) {
          setStatus(res);
          return res;
        }
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return null;
        if (!signal?.aborted) {
          setStatusError(err instanceof Error ? err.message : callbacksRef.current.t("status.error"));
        }
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
      return null;
    },
    [],
  );

  useEffect(() => {
    if (!open) return;
    setTab(initialTab);
    setPairCode(null);
    setStatusError("");
    const controller = new AbortController();
    void loadStatus(controller.signal);
    return () => controller.abort();
  }, [open, initialTab, loadStatus]);

  const activeChallengeId = open ? (pairCode?.challenge_id ?? "") : "";
  const activeChallengeExpiresAt = open ? (pairCode?.expires_at ?? "") : "";

  // Countdown tick + live challenge_id polling while a pairing code is open.
  useEffect(() => {
    if (!activeChallengeId) return;
    const challengeId = activeChallengeId;
    const expiresAtMs = Date.parse(activeChallengeExpiresAt);
    let cancelled = false;

    const tickTimer = window.setInterval(() => setNowMs(Date.now()), 1000);
    let pollInFlight = false;
    const controller = new AbortController();
    const pollTimer = window.setInterval(() => {
      if (cancelled || pollInFlight || Date.now() >= expiresAtMs) return;
      pollInFlight = true;
      void hubBridgeApi
        .getStatus(controller.signal, challengeId)
        .then((res) => {
          if (cancelled || controller.signal.aborted) return;
          setStatus(res);
          if (res.challenge_status === "paired") {
            cancelled = true;
            controller.abort();
            window.clearInterval(tickTimer);
            window.clearInterval(pollTimer);
            setPairCode(null);
            const { onClose: closeModal, onSynced: notifySynced, pushToast: toast, t: tr } =
              callbacksRef.current;
            toast(tr("freekit.bridge.pairedSuccessToast"), "ok");
            notifySynced?.();
            closeModal();
          } else if (res.challenge_status === "expired") {
            cancelled = true;
            controller.abort();
            window.clearInterval(tickTimer);
            window.clearInterval(pollTimer);
            setPairCode(null);
          }
        })
        .catch(() => {
          // Ignore transient polling failures; manual refresh surfaces errors cleanly.
        })
        .finally(() => {
          pollInFlight = false;
        });
    }, 2000);

    return () => {
      cancelled = true;
      controller.abort();
      window.clearInterval(tickTimer);
      window.clearInterval(pollTimer);
    };
  }, [activeChallengeId, activeChallengeExpiresAt]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, []);

  const handleCopy = async (id: string, value: string) => {
    const ok = await copyText(value);
    if (!ok) {
      pushToast(t("common.copyFailed"), "bad");
      return;
    }
    setCopiedId(id);
    pushToast(t("common.copied"), "ok");
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      setCopiedId((prev) => (prev === id ? "" : prev));
      copyTimerRef.current = null;
    }, 1500);
  };

  const handleGeneratePairCode = async () => {
    setGenerating(true);
    try {
      const res = await hubBridgeApi.createPairCode();
      setPairCode(res);
      setNowMs(Date.now());
      await loadStatus(undefined, res.challenge_id);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setGenerating(false);
    }
  };

  const handleDisconnect = async () => {
    setDisconnecting(true);
    try {
      await hubBridgeApi.disconnect();
      setPairCode(null);
      pushToast(t("freekit.bridge.disconnectedToast"), "ok");
      await loadStatus();
      onSynced?.();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setDisconnecting(false);
    }
  };

  const handleScanLocal = async () => {
    setScanning(true);
    try {
      const res = await hubBridgeApi.scanLocal();
      setScanResult(res);
      pushToast(
        t("freekit.bridge.scanDone", res.added, res.exists, res.failed),
        res.failed > 0 ? (res.added > 0 ? "info" : "bad") : "ok",
      );
      await loadStatus();
      if (res.added > 0 || res.exists > 0) {
        onSynced?.();
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setScanning(false);
    }
  };

  const statusLabelForItem = (st: string) => t(bridgeStatusLabelKey(st));

  const countdown = pairCode ? formatCountdownMMSS(pairCode.expires_at, nowMs) : "";
  const pairExpired = pairCode ? Date.parse(pairCode.expires_at) <= nowMs : false;

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t("freekit.bridge.title")}
      subtitle={t("freekit.bridge.subtitle")}
      maxWidth="max-w-2xl"
    >
      <div className="space-y-4">
        <div
          role="tablist"
          className="seg-track inline-flex items-center gap-1 rounded-[var(--r-md)] p-1"
        >
          <button
            type="button"
            role="tab"
            aria-selected={tab === "extension"}
            onClick={() => setTab("extension")}
            className={`inline-flex h-8 items-center gap-2 rounded-[var(--r-sm)] px-3 text-xs transition-colors ${
              tab === "extension" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            <Plug className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.bridge.tabExtension")}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "scan"}
            onClick={() => setTab("scan")}
            className={`inline-flex h-8 items-center gap-2 rounded-[var(--r-sm)] px-3 text-xs transition-colors ${
              tab === "scan" ? "seg-tab-active font-semibold" : "seg-tab"
            }`}
          >
            <ScanSearch className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.bridge.tabScan")}</span>
          </button>
        </div>

        {statusError && (
          <div
            role="alert"
            className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
          >
            <span className="inline-flex items-center gap-2 min-w-0">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
              <span className="truncate">{statusError}</span>
            </span>
            <button
              type="button"
              onClick={() => void loadStatus()}
              className="btn-secondary inline-flex h-7 shrink-0 items-center px-2 text-xs font-medium"
            >
              {t("freekit.common.retry")}
            </button>
          </div>
        )}

        {tab === "extension" ? (
          <div className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-4 py-3">
              <div className="flex items-center gap-2.5 min-w-0">
                <StatusBar tone={status?.paired ? "ok" : "neutral"} size="md" />
                <div className="min-w-0">
                  <div className="text-xs font-medium text-[var(--text-1)]">
                    {status?.paired
                      ? t("freekit.bridge.statusPaired", status.paired_count)
                      : t("freekit.bridge.statusUnpaired")}
                  </div>
                  {status?.last_seen_at && (
                    <div className="text-[11px] text-[var(--text-3)] tabular-nums">
                      {t("freekit.bridge.lastSeen", formatShortTime(status.last_seen_at, locale))}
                    </div>
                  )}
                </div>
              </div>

              <div className="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  disabled={loading}
                  onClick={() => {
                    void loadStatus();
                    onSynced?.();
                  }}
                  aria-label={t("common.refresh")}
                  title={t("common.refresh")}
                  className="btn-secondary inline-flex h-8 w-8 items-center justify-center disabled:opacity-50"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
                </button>
                {status?.paired && (
                  <button
                    type="button"
                    disabled={disconnecting}
                    onClick={() => void handleDisconnect()}
                    className="btn-danger inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                  >
                    <Unplug className="h-3.5 w-3.5" strokeWidth={1.5} />
                    <span>{t("freekit.bridge.disconnect")}</span>
                  </button>
                )}
                <button
                  type="button"
                  disabled={generating}
                  onClick={() => void handleGeneratePairCode()}
                  className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                >
                  <KeyRound className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>
                    {generating
                      ? t("freekit.bridge.generating")
                      : t("freekit.bridge.generateCode")}
                  </span>
                </button>
              </div>
            </div>

            {pairCode && !pairExpired && (
              <div className="rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--surface-2)] p-4 space-y-2">
                <div className="flex items-center justify-between gap-2 text-xs">
                  <span className="font-medium text-[var(--text-1)] tabular-nums">
                    {t("freekit.bridge.codeLabel", countdown)}
                  </span>
                  <button
                    type="button"
                    onClick={() => void handleCopy("pair-code", pairCode.code)}
                    className="btn-secondary inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
                  >
                    {copiedId === "pair-code" ? (
                      <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.5} />
                    ) : (
                      <Copy className="h-3.5 w-3.5" strokeWidth={1.5} />
                    )}
                    <span>
                      {copiedId === "pair-code" ? t("freekit.common.copied") : t("freekit.common.copy")}
                    </span>
                  </button>
                </div>
                <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-3 py-2 font-mono text-xs text-[var(--text-1)] break-all select-all">
                  {pairCode.code}
                </div>
                <p className="text-xs text-[var(--text-2)]">{t("freekit.bridge.codeHint")}</p>
              </div>
            )}

            <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-4 space-y-3">
              <div className="text-xs font-medium text-[var(--text-1)]">
                {t("freekit.bridge.installTitle")}
              </div>
              <ol className="space-y-1.5 text-xs text-[var(--text-2)] list-decimal pl-4">
                <li>{t("freekit.bridge.installStep1")}</li>
                <li>{t("freekit.bridge.installStep2")}</li>
                <li>{t("freekit.bridge.installStep3")}</li>
              </ol>

              <div className="flex flex-wrap items-center gap-1.5 pt-1">
                {SUPPORTED_BRIDGE_PROVIDERS.map((name) => (
                  <span
                    key={name}
                    className="inline-flex items-center rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-[var(--text-2)]"
                  >
                    {name}
                  </span>
                ))}
              </div>

              <div className="space-y-2">
                {status?.extension_path && (
                  <div className="flex items-center justify-between gap-2 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-3 py-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <FolderOpen className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" strokeWidth={1.5} />
                      <span className="truncate font-mono text-xs text-[var(--text-1)]" title={status.extension_path}>
                        {status.extension_path}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => void handleCopy("ext-path", status.extension_path)}
                      className="btn-secondary inline-flex h-7 shrink-0 items-center gap-1.5 px-2 text-xs font-medium"
                    >
                      {copiedId === "ext-path" ? (
                        <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.5} />
                      ) : (
                        <Copy className="h-3.5 w-3.5" strokeWidth={1.5} />
                      )}
                      <span>{t("freekit.bridge.copyPath")}</span>
                    </button>
                  </div>
                )}

                {status?.bridge_url && (
                  <div className="flex items-center justify-between gap-2 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-3 py-1.5">
                    <div className="flex items-center gap-2 min-w-0">
                      <Globe className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" strokeWidth={1.5} />
                      <span className="text-[11px] text-[var(--text-3)] shrink-0">
                        {t("freekit.bridge.bridgeUrlLabel")}:
                      </span>
                      <span className="truncate font-mono text-xs text-[var(--text-1)]">
                        {status.bridge_url}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => void handleCopy("bridge-url", status.bridge_url)}
                      className="btn-secondary inline-flex h-7 shrink-0 items-center gap-1.5 px-2 text-xs font-medium"
                    >
                      {copiedId === "bridge-url" ? (
                        <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.5} />
                      ) : (
                        <Copy className="h-3.5 w-3.5" strokeWidth={1.5} />
                      )}
                      <span>{t("freekit.common.copy")}</span>
                    </button>
                  </div>
                )}
              </div>
            </div>

            <div className="space-y-2">
              <div className="text-xs font-medium text-[var(--text-2)]">
                {t("freekit.bridge.recentTitle")}
              </div>
              {!status || status.recent_events.length === 0 ? (
                <div className="rounded-[var(--r-md)] border border-[var(--border-1)] px-4 py-4 text-xs text-[var(--text-3)]">
                  {t("freekit.bridge.recentEmpty")}
                </div>
              ) : (
                <div className="divide-y divide-[var(--border-1)] rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] max-h-48 overflow-y-auto">
                  {status.recent_events.slice(0, 8).map((ev) => (
                    <div key={ev.id} className="flex items-center justify-between gap-3 px-3 py-2 text-xs">
                      <div className="flex items-center gap-2 min-w-0">
                        <span className="font-medium text-[var(--text-1)]">{ev.provider}</span>
                        <span className="truncate font-mono text-[11px] text-[var(--text-3)]">
                          {ev.label || ev.masked_key || ev.source}
                        </span>
                      </div>
                      <div className="flex items-center gap-2 shrink-0">
                        <Badge
                          tone={
                            ev.verified === false ? "warn" : bridgeStatusBadgeTone(ev.status)
                          }
                        >
                          {statusLabelForItem(ev.status)}
                        </Badge>
                        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                          {formatShortTime(ev.synced_at, locale)}
                        </span>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-4 space-y-2.5">
              <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
                <p className="text-xs text-[var(--text-2)] leading-relaxed">
                  {t("freekit.bridge.scanDesc")}
                </p>
                <button
                  type="button"
                  disabled={scanning}
                  onClick={() => void handleScanLocal()}
                  className="btn-primary inline-flex h-8 shrink-0 items-center justify-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
                >
                  <ScanSearch className="h-3.5 w-3.5" strokeWidth={1.5} />
                  <span>
                    {scanning ? t("freekit.bridge.scanning") : t("freekit.bridge.scanAction")}
                  </span>
                </button>
              </div>
              <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--text-3)]">
                <span>{lang === "vi" ? "ChatGPT & CodeBuddy:" : "ChatGPT & CodeBuddy:"}</span>
                {EXTRA_LOCAL_SCAN_SOURCES.map((src) => (
                  <code
                    key={src}
                    className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--text-2)]"
                  >
                    {src}
                  </code>
                ))}
              </div>
            </div>

            {scanResult && (
              <div className="space-y-3">
                <div className="grid grid-cols-2 sm:grid-cols-5 gap-2">
                  {[
                    { label: t("freekit.bridge.metricChecked"), val: scanResult.scanned_sources },
                    { label: t("freekit.bridge.metricFound"), val: scanResult.found },
                    { label: t("freekit.bridge.metricAdded"), val: scanResult.added },
                    { label: t("freekit.bridge.metricExists"), val: scanResult.exists },
                    { label: t("freekit.bridge.metricFailed"), val: scanResult.failed },
                  ].map((m) => (
                    <div
                      key={m.label}
                      className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2"
                    >
                      <div className="text-[11px] text-[var(--text-3)]">{m.label}</div>
                      <div className="mt-0.5 font-mono text-base font-medium text-[var(--text-1)] tabular-nums">
                        {formatNumber(m.val, locale)}
                      </div>
                    </div>
                  ))}
                </div>

                {scanResult.items.length === 0 ? (
                  <div className="rounded-[var(--r-md)] border border-[var(--border-1)] px-4 py-4 text-xs text-[var(--text-3)]">
                    {t("freekit.bridge.scanEmpty")}
                  </div>
                ) : (
                  <div className="divide-y divide-[var(--border-1)] rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] max-h-56 overflow-y-auto">
                    {scanResult.items.map((item, idx) => (
                      <div
                        key={`${item.provider}-${item.source}-${idx}`}
                        className="flex items-center justify-between gap-3 px-3 py-2 text-xs"
                      >
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="font-medium text-[var(--text-1)]">{item.provider}</span>
                            <span className="font-mono text-[11px] text-[var(--text-3)]">{item.source}</span>
                          </div>
                          {item.message &&
                            item.status !== "added" &&
                            item.status !== "updated" &&
                            item.status !== "exists" &&
                            item.status !== "unchanged" && (
                            <div className="text-[11px] text-[var(--bad)] truncate">{item.message}</div>
                          )}
                        </div>
                        <div className="flex items-center gap-2 shrink-0">
                          {item.masked_key && (
                            <span className="font-mono text-[11px] text-[var(--text-3)]">
                              {item.masked_key}
                            </span>
                          )}
                          <Badge tone={bridgeStatusBadgeTone(item.status)}>
                            {statusLabelForItem(item.status)}
                          </Badge>
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </div>
    </Modal>
  );
}
