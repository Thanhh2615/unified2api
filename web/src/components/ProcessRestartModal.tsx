import { useCallback, useEffect, useRef, useState } from "react";
import { AlertTriangle, CheckCircle2, RefreshCw, RotateCw } from "lucide-react";
import { Modal } from "./Modal";
import { StatusBar, StatusTag } from "./StatusIndicator";
import { useI18n } from "../i18n";
import { apiRequest } from "../lib/api";
import { startBootRestartPoll } from "../lib/releaseUpdates";
import type { HubRestartResponse } from "../types/hub";

type RestartPhase = "confirm" | "restarting" | "ready" | "manual" | "timeout" | "failed";

const RESTART_POLL_INTERVAL_MS = 1500;
const RESTART_POLL_TIMEOUT_MS = 45000;

export function ProcessRestartModal({
  open,
  restartSupported = true,
  reason,
  onClose,
  onBusyChange,
}: {
  open: boolean;
  restartSupported?: boolean;
  reason?: string;
  onClose: () => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  const { t } = useI18n();
  const [phase, setPhase] = useState<RestartPhase>("confirm");
  const [errorMessage, setErrorMessage] = useState("");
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

  const isLocked = phase === "restarting" || phase === "ready";

  useEffect(() => {
    onBusyChange?.(open && isLocked);
    return () => {
      onBusyChange?.(false);
    };
  }, [open, isLocked, onBusyChange]);

  useEffect(() => {
    if (!open) {
      stopPolling();
      setPhase("confirm");
      setErrorMessage("");
    }
    return () => stopPolling();
  }, [open, stopPolling]);

  const beginPoll = useCallback(
    (previousBootId: string) => {
      stopPolling();
      stopPollRef.current = startBootRestartPoll({
        previousBootId,
        intervalMs: RESTART_POLL_INTERVAL_MS,
        timeoutMs: RESTART_POLL_TIMEOUT_MS,
        onRestarted: () => {
          stopPollRef.current = null;
          setPhase("ready");
          reloadTimerRef.current = window.setTimeout(() => {
            window.location.reload();
          }, 700);
        },
        onTimeout: () => {
          stopPollRef.current = null;
          setPhase("timeout");
        },
      });
    },
    [stopPolling],
  );

  const handleConfirm = async () => {
    if (isLocked) return;
    setPhase("restarting");
    setErrorMessage("");

    try {
      const res = await apiRequest<HubRestartResponse>("/api/hub/restart", {
        method: "POST",
        body: "{}",
      });
      if (res.manual || !res.restarting) {
        setPhase("manual");
        return;
      }
      beginPoll(res.boot_id ?? "");
    } catch (err) {
      setErrorMessage(err instanceof Error ? err.message : t("hub.restart.failed"));
      setPhase("failed");
    }
  };

  const handleClose = () => {
    if (isLocked) return;
    onClose();
  };

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={t("hub.restart.title")}
      maxWidth="max-w-md"
      footer={
        phase === "confirm" ? (
          <>
            <button
              type="button"
              onClick={handleClose}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {t("common.cancel")}
            </button>
            <button
              type="button"
              onClick={() => void handleConfirm()}
              className="btn-primary inline-flex items-center gap-1.5 px-3.5 py-1.5 text-xs font-medium"
            >
              <RotateCw className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("hub.restart.confirmBtn")}</span>
            </button>
          </>
        ) : phase === "restarting" || phase === "ready" ? (
          <span className="text-[11px] text-[var(--text-3)]">
            {phase === "ready" ? t("hub.restart.ready") : t("hub.restart.waitingHint")}
          </span>
        ) : (
          <>
            <button
              type="button"
              onClick={handleClose}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {t("common.close")}
            </button>
            {phase === "timeout" ? (
              <button
                type="button"
                onClick={() => window.location.reload()}
                className="btn-primary inline-flex items-center gap-1.5 px-3.5 py-1.5 text-xs font-medium"
              >
                <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("hub.restart.reloadNow")}</span>
              </button>
            ) : phase === "failed" ? (
              <button
                type="button"
                onClick={() => void handleConfirm()}
                className="btn-primary inline-flex items-center gap-1.5 px-3.5 py-1.5 text-xs font-medium"
              >
                <RotateCw className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("updates.release.retry")}</span>
              </button>
            ) : null}
          </>
        )
      }
    >
      <div aria-live="polite" className="space-y-3">
        {phase === "confirm" && (
          <>
            <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2.5">
              <StatusBar tone={restartSupported ? "warn" : "neutral"} size="sm" className="mt-0.5" />
              <div className="min-w-0 space-y-1 text-xs leading-relaxed text-[var(--text-2)]">
                {reason && <p className="font-medium text-[var(--text-1)]">{reason}</p>}
                <p>
                  {restartSupported
                    ? t("hub.restart.confirmDesc")
                    : t("hub.restart.confirmStandaloneDesc")}
                </p>
              </div>
            </div>
          </>
        )}

        {phase === "restarting" && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-3 py-3">
            <RotateCw className="h-4 w-4 shrink-0 animate-spin text-[var(--accent-text)] mt-0.5" strokeWidth={1.75} />
            <div className="min-w-0 space-y-1">
              <div className="flex items-center gap-2">
                <span className="text-xs font-semibold text-[var(--text-1)]">
                  {t("hub.restart.restarting")}
                </span>
                <StatusTag tone="warn">PM2</StatusTag>
              </div>
              <p className="text-xs leading-relaxed text-[var(--text-2)]">
                {t("hub.restart.waitingHint")}
              </p>
            </div>
          </div>
        )}

        {phase === "ready" && (
          <div className="flex items-center gap-2.5 rounded-[var(--r-md)] border border-[var(--ok)]/40 bg-[var(--ok-bg)] px-3 py-3 text-xs text-[var(--ok)]">
            <CheckCircle2 className="h-4 w-4 shrink-0" strokeWidth={1.75} />
            <span className="font-medium">{t("hub.restart.ready")}</span>
          </div>
        )}

        {phase === "manual" && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-3 text-xs text-[var(--warn)]">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" strokeWidth={1.75} />
            <p className="leading-relaxed">{t("hub.restart.manual")}</p>
          </div>
        )}

        {phase === "timeout" && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-3 text-xs text-[var(--warn)]">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" strokeWidth={1.75} />
            <p className="leading-relaxed">{t("hub.restart.timeout")}</p>
          </div>
        )}

        {phase === "failed" && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-3 text-xs text-[var(--bad)]">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" strokeWidth={1.75} />
            <div className="space-y-0.5">
              <p className="font-semibold">{t("hub.restart.failed")}</p>
              {errorMessage && <p className="opacity-90 break-words">{errorMessage}</p>}
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}
