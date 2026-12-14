import { useCallback, useEffect, useId, useRef, useState, type FormEvent } from "react";
import { AlertTriangle, CheckCircle2, Download, RefreshCw, RotateCw, Upload } from "lucide-react";
import { Modal } from "./Modal";
import { StatusBar, StatusTag } from "./StatusIndicator";
import { useI18n } from "../i18n";
import { apiDownloadPost, apiRequest } from "../lib/api";
import { startBootRestartPoll } from "../lib/releaseUpdates";
import { useToast } from "./Toast";
import type { DataImportStageResult } from "../types/hub";

export type DataTransferMode = "export" | "import";

type TransferPhase = "form" | "busy" | "restarting" | "ready" | "manual" | "timeout" | "failed";

const IMPORT_POLL_INTERVAL_MS = 1500;
const IMPORT_POLL_TIMEOUT_MS = 45000;

export function DataTransferModal({
  open,
  mode,
  onClose,
  onBusyChange,
}: {
  open: boolean;
  mode: DataTransferMode;
  onClose: () => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const formId = useId();
  const [phase, setPhase] = useState<TransferPhase>("form");
  const [password, setPassword] = useState("");
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [filesCount, setFilesCount] = useState(0);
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

  const isLocked = phase === "busy" || phase === "restarting" || phase === "ready";

  useEffect(() => {
    onBusyChange?.(open && isLocked);
    return () => {
      onBusyChange?.(false);
    };
  }, [open, isLocked, onBusyChange]);

  useEffect(() => {
    if (!open) {
      stopPolling();
      setPhase("form");
      setPassword("");
      setSelectedFile(null);
      setFilesCount(0);
      setErrorMessage("");
    }
    return () => stopPolling();
  }, [open, mode, stopPolling]);

  const beginPoll = useCallback(
    (previousBootId: string) => {
      stopPolling();
      stopPollRef.current = startBootRestartPoll({
        previousBootId,
        intervalMs: IMPORT_POLL_INTERVAL_MS,
        timeoutMs: IMPORT_POLL_TIMEOUT_MS,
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

  const handleClose = () => {
    if (isLocked) return;
    onClose();
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (isLocked) return;
    if (mode === "import" && !selectedFile) {
      setErrorMessage(t("hub.settings.dataTransfer.importFileRequired"));
      setPhase("failed");
      return;
    }

    setErrorMessage("");
    setPhase("busy");

    try {
      if (mode === "export") {
        const { blob, filename } = await apiDownloadPost(
          "/api/hub/data/export",
          { password },
          "unified2api-backup.zip",
        );
        const objectUrl = URL.createObjectURL(blob);
        try {
          const link = document.createElement("a");
          link.href = objectUrl;
          link.download = filename;
          document.body.appendChild(link);
          link.click();
          document.body.removeChild(link);
        } finally {
          window.setTimeout(() => URL.revokeObjectURL(objectUrl), 1000);
        }
        pushToast(t("hub.settings.dataTransfer.exportSuccess"), "ok");
        setPhase("form");
        onClose();
        return;
      }

      const form = new FormData();
      form.append("password", password);
      form.append("file", selectedFile as File);
      const res = await apiRequest<DataImportStageResult>("/api/hub/data/import", {
        method: "POST",
        body: form,
      });
      setFilesCount(res.files_count);
      if (res.manual || !res.restarting) {
        setPhase("manual");
        return;
      }
      setPhase("restarting");
      beginPoll(res.boot_id ?? "");
    } catch (err) {
      setErrorMessage(err instanceof Error ? err.message : t("hub.settings.dataTransfer.failed"));
      setPhase("failed");
    }
  };

  const title =
    mode === "export" ? t("hub.settings.dataTransfer.exportTitle") : t("hub.settings.dataTransfer.importTitle");

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={title}
      maxWidth="max-w-md"
      footer={
        phase === "form" || phase === "failed" ? (
          <>
            <button
              type="button"
              onClick={handleClose}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {t("common.cancel")}
            </button>
            <button
              type="submit"
              form={formId}
              className="btn-primary inline-flex items-center gap-1.5 px-3.5 py-1.5 text-xs font-medium"
            >
              {mode === "export" ? (
                <Download className="h-3.5 w-3.5" strokeWidth={1.75} />
              ) : (
                <Upload className="h-3.5 w-3.5" strokeWidth={1.75} />
              )}
              <span>
                {mode === "export"
                  ? t("hub.settings.dataTransfer.exportSubmit")
                  : t("hub.settings.dataTransfer.importSubmit")}
              </span>
            </button>
          </>
        ) : phase === "busy" || phase === "restarting" || phase === "ready" ? (
          <span className="text-[11px] text-[var(--text-3)]">
            {phase === "busy"
              ? mode === "export"
                ? t("hub.settings.dataTransfer.exporting")
                : t("hub.settings.dataTransfer.importing")
              : phase === "ready"
                ? t("hub.settings.dataTransfer.ready")
                : t("hub.settings.dataTransfer.restarting", String(filesCount))}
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
            {phase === "timeout" && (
              <button
                type="button"
                onClick={() => window.location.reload()}
                className="btn-primary inline-flex items-center gap-1.5 px-3.5 py-1.5 text-xs font-medium"
              >
                <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("hub.restart.reloadNow")}</span>
              </button>
            )}
          </>
        )
      }
    >
      <div aria-live="polite" className="space-y-3">
        {(phase === "form" || phase === "failed") && (
          <form id={formId} onSubmit={handleSubmit} className="space-y-3">
            <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2.5">
              <StatusBar tone={mode === "import" ? "warn" : "neutral"} size="sm" className="mt-0.5" />
              <p className="text-xs leading-relaxed text-[var(--text-2)]">
                {mode === "export" ? t("hub.settings.dataTransfer.exportNote") : t("hub.settings.dataTransfer.importWarn")}
              </p>
            </div>

            {mode === "import" && (
              <label className="block space-y-1">
                <span className="block text-xs font-medium text-[var(--text-2)]">
                  {t("hub.settings.dataTransfer.importFileLabel")}
                </span>
                <input
                  type="file"
                  accept=".zip,application/zip"
                  onChange={(e) => {
                    const next = e.target.files?.[0] ?? null;
                    setSelectedFile(next);
                  }}
                  className="block w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs text-[var(--text-1)] file:mr-3 file:rounded-[var(--r-sm)] file:border-0 file:bg-[var(--surface-2)] file:px-2.5 file:py-1 file:text-xs file:font-medium file:text-[var(--text-1)]"
                />
              </label>
            )}

            <label className="block space-y-1">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("hub.settings.dataTransfer.passwordLabel")}
              </span>
              <input
                type="password"
                required
                autoFocus
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs text-[var(--text-1)]"
              />
            </label>

            {phase === "failed" && errorMessage && (
              <div className="flex items-start gap-2 rounded-[var(--r-md)] border border-[var(--bad)]/40 bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
                <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" strokeWidth={1.75} />
                <span className="break-words">{errorMessage}</span>
              </div>
            )}
          </form>
        )}

        {phase === "busy" && (
          <div className="flex items-center gap-2.5 rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-3 py-3 text-xs text-[var(--text-1)]">
            <RotateCw className="h-4 w-4 shrink-0 animate-spin text-[var(--accent-text)]" strokeWidth={1.75} />
            <span>
              {mode === "export" ? t("hub.settings.dataTransfer.exporting") : t("hub.settings.dataTransfer.importing")}
            </span>
          </div>
        )}

        {phase === "restarting" && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-3 py-3">
            <RotateCw className="h-4 w-4 shrink-0 animate-spin text-[var(--accent-text)] mt-0.5" strokeWidth={1.75} />
            <div className="min-w-0 space-y-1">
              <div className="flex items-center gap-2">
                <span className="text-xs font-semibold text-[var(--text-1)]">{t("hub.restart.restarting")}</span>
                <StatusTag tone="warn">PM2</StatusTag>
              </div>
              <p className="text-xs leading-relaxed text-[var(--text-2)]">
                {t("hub.settings.dataTransfer.restarting", String(filesCount))}
              </p>
            </div>
          </div>
        )}

        {phase === "ready" && (
          <div className="flex items-center gap-2.5 rounded-[var(--r-md)] border border-[var(--ok)]/40 bg-[var(--ok-bg)] px-3 py-3 text-xs text-[var(--ok)]">
            <CheckCircle2 className="h-4 w-4 shrink-0" strokeWidth={1.75} />
            <span className="font-medium">{t("hub.settings.dataTransfer.ready")}</span>
          </div>
        )}

        {phase === "manual" && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-3 text-xs text-[var(--warn)]">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" strokeWidth={1.75} />
            <p className="leading-relaxed">{t("hub.settings.dataTransfer.manualRestart", String(filesCount))}</p>
          </div>
        )}

        {phase === "timeout" && (
          <div className="flex items-start gap-2.5 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-3 text-xs text-[var(--warn)]">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" strokeWidth={1.75} />
            <p className="leading-relaxed">{t("hub.settings.dataTransfer.timeout")}</p>
          </div>
        )}
      </div>
    </Modal>
  );
}
