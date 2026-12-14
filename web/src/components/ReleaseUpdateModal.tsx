import { useCallback, useEffect, useRef, useState } from "react";
import {
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  Download,
  Package,
  RefreshCw,
  Terminal,
} from "lucide-react";
import { Modal } from "./Modal";
import { Badge } from "./Badge";
import { StatusBar, StatusTag } from "./StatusIndicator";
import { useI18n } from "../i18n";
import { apiRequest } from "../lib/api";
import { formatBytes, formatDateTime, formatVersionBadge } from "../lib/format";
import {
  deriveReleaseStatus,
  formatReleaseNotes,
  isApplyAvailable,
  isSafeExternalUrl,
  isUnstampedVersion,
  pickPrimaryAsset,
  resolveReleaseApplyError,
  resolveReleaseApplyOutcome,
  startRestartHealthPoll,
} from "../lib/releaseUpdates";
import type {
  ReleaseApplyResponse,
  ReleaseChannel,
  UpstreamUpdatesSnapshot,
} from "../types/hub";

type ApplyPhase =
  | "idle"
  | "downloading"
  | "restarting"
  | "applied"
  | "manualRestart"
  | "manual"
  | "failed";

const HEALTH_POLL_INTERVAL_MS = 2000;
const HEALTH_POLL_TIMEOUT_MS = 60000;

export function ReleaseUpdateModal({
  open,
  onClose,
  snapshot,
  checking,
  currentVersion,
  channel = "production",
  onCheckNow,
  onBusyChange,
}: {
  open: boolean;
  onClose: () => void;
  snapshot: UpstreamUpdatesSnapshot | null;
  checking: boolean;
  currentVersion: string;
  channel?: ReleaseChannel;
  onCheckNow: () => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  const { t, locale } = useI18n();
  const [phase, setPhase] = useState<ApplyPhase>("idle");
  const [errorCode, setErrorCode] = useState("");
  const [errorMessage, setErrorMessage] = useState("");
  const [targetVersion, setTargetVersion] = useState("");
  const [manualInfo, setManualInfo] = useState<ReleaseApplyResponse | null>(null);
  const phaseRef = useRef<ApplyPhase>("idle");
  phaseRef.current = phase;
  const stopPollRef = useRef<(() => void) | null>(null);
  const reloadTimerRef = useRef<number | null>(null);

  const stopPolling = useCallback(() => {
    if (stopPollRef.current !== null) {
      stopPollRef.current();
      stopPollRef.current = null;
    }
    if (reloadTimerRef.current !== null) {
      window.clearTimeout(reloadTimerRef.current);
      reloadTimerRef.current = null;
    }
  }, []);

  const item = snapshot?.items?.[0] ?? null;
  const effectiveCurrent = item?.embedded_version || currentVersion;
  const unstamped = isUnstampedVersion(effectiveCurrent);
  const primaryAsset = pickPrimaryAsset(item?.assets, "windows", "amd64");
  const releaseNotes = formatReleaseNotes(item?.release_notes, 8000);
  const canApply = isApplyAvailable(item, channel, effectiveCurrent);
  const isBusy = phase === "downloading" || phase === "restarting";

  useEffect(() => {
    onBusyChange?.(open && (isBusy || phase === "applied"));
    return () => {
      onBusyChange?.(false);
    };
  }, [open, isBusy, phase, onBusyChange]);

  useEffect(() => {
    if (!open) {
      stopPolling();
      if (phaseRef.current !== "manualRestart") {
        setPhase("idle");
        setTargetVersion("");
      }
      setErrorCode("");
      setErrorMessage("");
      setManualInfo(null);
    }
    return () => stopPolling();
  }, [open, stopPolling]);

  const startHealthPolling = useCallback(
    (expectedVersion: string) => {
      stopPolling();
      stopPollRef.current = startRestartHealthPoll({
        expectedVersion,
        previousVersion: effectiveCurrent,
        intervalMs: HEALTH_POLL_INTERVAL_MS,
        timeoutMs: HEALTH_POLL_TIMEOUT_MS,
        onApplied: (liveVersion) => {
          stopPollRef.current = null;
          setTargetVersion(liveVersion || expectedVersion);
          setPhase("applied");
          reloadTimerRef.current = window.setTimeout(() => {
            window.location.reload();
          }, 800);
        },
        onTimeout: () => {
          stopPollRef.current = null;
          setPhase("failed");
          setErrorCode("restart_timeout");
          setErrorMessage(t("updates.release.restartTimeout"));
        },
      });
    },
    [effectiveCurrent, stopPolling, t],
  );

  const handleApply = async () => {
    if (!item || !item.latest_version || isBusy) return;
    setPhase("downloading");
    setErrorCode("");
    setErrorMessage("");
    setManualInfo(null);
    setTargetVersion(item.latest_version);

    try {
      const res = await apiRequest<ReleaseApplyResponse>("/api/hub/updates/apply", {
        method: "POST",
        body: JSON.stringify({ version: item.latest_version }),
      });

      const outcome = resolveReleaseApplyOutcome(res, item.latest_version);
      if (outcome.phase === "manual") {
        setManualInfo(res);
        setPhase("manual");
        return;
      }

      if (outcome.phase === "restarting") {
        setTargetVersion(outcome.version);
        setPhase("restarting");
        startHealthPolling(outcome.version);
        return;
      }

      if (outcome.phase === "manualRestart") {
        setTargetVersion(outcome.version);
        setPhase("manualRestart");
        return;
      }

      setPhase("failed");
      setErrorCode(outcome.code);
      setErrorMessage(t("updates.release.failed"));
    } catch (err) {
      const errorOutcome = resolveReleaseApplyError(
        err,
        item.latest_version,
        t("updates.release.failed"),
      );
      if (errorOutcome.phase === "manualRestart") {
        setTargetVersion(errorOutcome.version);
        setPhase("manualRestart");
        return;
      }
      setPhase("failed");
      setErrorCode(errorOutcome.code);
      setErrorMessage(errorOutcome.message);
    }
  };

  const derivedStatus = deriveReleaseStatus(item, unstamped);
  const statusTone = derivedStatus.tone;
  const statusLabel =
    derivedStatus.kind === "failed"
      ? t("updates.checkFailed")
      : derivedStatus.kind === "update"
        ? t("updates.hasUpdate")
        : derivedStatus.kind === "unstamped"
          ? t("updates.release.unstampedBadge")
          : t("updates.release.upToDate");

  const manualReleaseUrl =
    manualInfo?.release_url || item?.release_url || item?.repo_url;
  const manualAssetUrl = manualInfo?.asset_url || primaryAsset?.url;
  const showManualBlock =
    phase === "manual" || Boolean(item?.update_available && !item.apply_supported);
  const isReadOnlyDirManual = manualInfo?.reason === "executable_dir_not_writable";
  const showDockerHint =
    !isReadOnlyDirManual && item?.error !== "no_matching_asset";

  return (
    <Modal
      open={open}
      onClose={isBusy ? () => {} : onClose}
      title={t("updates.release.title")}
      subtitle={t("updates.release.subtitle")}
      maxWidth="max-w-2xl"
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-3">
          <span className="text-xs text-[var(--text-3)] tabular-nums">
            {snapshot?.checked_at
              ? t("updates.lastChecked", formatDateTime(snapshot.checked_at, locale))
              : ""}
          </span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              disabled={isBusy}
              onClick={onClose}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              {t("common.close")}
            </button>
            <button
              type="button"
              disabled={checking || isBusy}
              onClick={onCheckNow}
              className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${checking ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
              <span>{checking ? t("updates.checking") : t("updates.checkNow")}</span>
            </button>
            {canApply && phase !== "applied" && phase !== "manualRestart" && (
              <button
                type="button"
                disabled={isBusy || checking}
                onClick={() => void handleApply()}
                className="btn-accent inline-flex items-center gap-1.5 px-3.5 py-1.5 text-[13px] font-medium disabled:opacity-60"
              >
                <Download className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>
                  {phase === "downloading"
                    ? t("updates.release.downloading")
                    : phase === "restarting"
                      ? t("updates.release.restarting")
                      : t("updates.release.download")}
                </span>
              </button>
            )}
          </div>
        </div>
      }
    >
      <div className="space-y-3">
        {unstamped && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2.5 text-xs text-[var(--warn)]">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" strokeWidth={1.75} />
            <span>{t("updates.release.unstamped")}</span>
          </div>
        )}

        <div aria-live="polite" className="space-y-2">
          {phase === "downloading" && (
            <div className="flex items-center gap-2.5 rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-3 py-2.5 text-xs text-[var(--accent-text)]">
              <StatusBar tone="ink" size="sm" />
              <RefreshCw className="h-3.5 w-3.5 animate-spin shrink-0" strokeWidth={1.75} />
              <span className="font-medium">{t("updates.release.downloading")}</span>
            </div>
          )}

          {phase === "restarting" && (
            <div className="flex items-center gap-2.5 rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-3 py-2.5 text-xs text-[var(--accent-text)]">
              <StatusBar tone="warn" size="sm" />
              <RefreshCw className="h-3.5 w-3.5 animate-spin shrink-0" strokeWidth={1.75} />
              <span className="font-medium">{t("updates.release.restarting")}</span>
            </div>
          )}

          {phase === "applied" && (
            <div className="flex items-center justify-between gap-2.5 rounded-[var(--r-md)] border border-[var(--ok-border)] bg-[var(--ok-bg)] px-3 py-2.5 text-xs text-[var(--ok)]">
              <div className="flex items-center gap-2">
                <CheckCircle2 className="h-4 w-4 shrink-0" strokeWidth={1.75} />
                <span className="font-medium">
                  {t("updates.release.applied", formatVersionBadge(targetVersion))}
                </span>
              </div>
              <button
                type="button"
                onClick={() => window.location.reload()}
                className="rounded-[var(--r-sm)] border border-[var(--ok-border)] bg-[var(--surface)] px-2 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
              >
                {t("common.reload")}
              </button>
            </div>
          )}

          {phase === "manualRestart" && (
            <div className="rounded-[var(--r-md)] border border-[var(--ok-border)] bg-[var(--ok-bg)] px-3 py-2.5 text-xs text-[var(--ok)] space-y-1">
              <div className="flex items-center gap-2 font-medium">
                <CheckCircle2 className="h-4 w-4 shrink-0" strokeWidth={1.75} />
                <span>
                  {t("updates.release.applied", formatVersionBadge(targetVersion))}
                </span>
              </div>
              <p className="pl-6 text-[var(--text-2)]">
                {t("updates.release.manualRestartRequired")}
              </p>
            </div>
          )}

          {phase === "failed" && (
            <div className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2.5 text-xs text-[var(--bad)] space-y-2">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 font-medium">
                  <AlertTriangle className="h-4 w-4 shrink-0" strokeWidth={1.75} />
                  <span>{t("updates.release.failed")}</span>
                  {errorCode && <StatusTag tone="bad">{errorCode}</StatusTag>}
                </div>
                <div className="flex items-center gap-2">
                  {errorCode === "restart_timeout" && (
                    <button
                      type="button"
                      onClick={() => window.location.reload()}
                      className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                    >
                      {t("common.reload")}
                    </button>
                  )}
                  {canApply &&
                    errorCode !== "restart_timeout" &&
                    errorCode !== "update_restart_pending" && (
                    <button
                      type="button"
                      onClick={() => void handleApply()}
                      className="rounded-[var(--r-sm)] border border-[var(--bad-border)] bg-[var(--surface)] px-2 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                    >
                      {t("updates.release.retry")}
                    </button>
                  )}
                </div>
              </div>
              {errorMessage && (
                <p className="font-mono text-[11px] break-all">{errorMessage}</p>
              )}
            </div>
          )}
        </div>

        {!snapshot ? (
          <div className="py-8 text-center text-[13px] text-[var(--text-3)]">
            {checking ? t("updates.checking") : t("common.noData")}
          </div>
        ) : !item ? (
          <div className="panel-subtle p-4 space-y-2">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Package className="h-4 w-4 text-[var(--text-2)]" strokeWidth={1.75} />
                <span className="text-sm font-semibold text-[var(--text-1)]">
                  {t("app.name")}
                </span>
              </div>
              <StatusTag tone="neutral">{formatVersionBadge(effectiveCurrent)}</StatusTag>
            </div>
            <p className="text-xs text-[var(--text-2)]">
              {t("updates.release.noRelease")}
            </p>
          </div>
        ) : (
          <div className="panel-subtle p-4 space-y-3">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <Package className="h-4 w-4 text-[var(--text-2)] shrink-0" strokeWidth={1.75} />
                  <span className="text-sm font-semibold text-[var(--text-1)]">
                    {item.release_name || item.provider_name}
                  </span>
                  <span className="font-mono text-xs text-[var(--text-3)]">
                    {item.repo}
                  </span>
                </div>
                {item.published_at && (
                  <div className="mt-1 text-xs text-[var(--text-3)] tabular-nums">
                    {t(
                      "updates.release.published",
                      formatDateTime(item.published_at, locale),
                    )}
                  </div>
                )}
              </div>
              <Badge tone={statusTone}>{statusLabel}</Badge>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-xs">
              <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-3">
                <div className="text-[11px] text-[var(--text-3)]">
                  {t("updates.release.current")}
                </div>
                <div className="mt-1 font-mono text-sm font-semibold text-[var(--text-1)] tabular-nums">
                  {formatVersionBadge(effectiveCurrent)}
                </div>
              </div>

              <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-3">
                <div className="text-[11px] text-[var(--text-3)]">
                  {t("updates.release.available")}
                </div>
                <div className="mt-1 flex items-center justify-between gap-2 font-mono text-sm font-semibold text-[var(--text-1)] tabular-nums">
                  <span>
                    {item.latest_version
                      ? formatVersionBadge(item.latest_version)
                      : "—"}
                  </span>
                  {primaryAsset && (
                    <span className="text-[11px] font-normal text-[var(--text-3)]">
                      {formatBytes(primaryAsset.size)}
                    </span>
                  )}
                </div>
              </div>
            </div>

            {item.check_failed && item.error && (
              <div className="rounded-[var(--r-sm)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-2.5 py-2 text-xs font-mono text-[var(--bad)] break-all">
                {item.error}
              </div>
            )}

            {!item.check_failed && item.error === "no_matching_asset" && (
              <div className="rounded-[var(--r-sm)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-2.5 py-2 text-xs text-[var(--warn)]">
                {t("updates.release.noMatchingAsset")}
              </div>
            )}

            {releaseNotes && (
              <div className="space-y-1.5">
                <div className="text-xs font-medium text-[var(--text-2)]">
                  {t("updates.release.notes")}
                </div>
                <pre className="max-h-56 overflow-y-auto whitespace-pre-wrap break-words rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-3 font-sans text-xs leading-relaxed text-[var(--text-2)]">
                  {releaseNotes}
                </pre>
              </div>
            )}

            {showManualBlock && (
              <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-3 space-y-2 text-xs">
                <div className="flex items-center gap-1.5 font-medium text-[var(--text-1)]">
                  <Terminal className="h-3.5 w-3.5 text-[var(--text-2)]" strokeWidth={1.75} />
                  <span>
                    {isReadOnlyDirManual
                      ? t("updates.release.manualReadOnly")
                      : t("updates.release.manual")}
                  </span>
                </div>
                {showDockerHint && (
                  <code className="block rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 py-1.5 font-mono text-[11px] text-[var(--text-1)]">
                    {t("updates.release.manualDocker")}
                  </code>
                )}
              </div>
            )}

            <div className="flex flex-wrap items-center gap-4 text-xs pt-1">
              {isSafeExternalUrl(manualReleaseUrl) && (
                <a
                  href={manualReleaseUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 font-medium text-[var(--accent-text)] hover:underline"
                >
                  <span>{t("updates.openRelease")}</span>
                  <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                </a>
              )}
              {isSafeExternalUrl(manualAssetUrl) && (
                <a
                  href={manualAssetUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 font-medium text-[var(--accent-text)] hover:underline"
                >
                  <span>{t("updates.release.manualDownload")}</span>
                  <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                </a>
              )}
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}
