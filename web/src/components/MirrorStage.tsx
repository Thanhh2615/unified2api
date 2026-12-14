import { useCallback, useEffect, useRef, useState, type ComponentType, type ReactNode } from "react";
import { AlertTriangle, ArrowUpRight, Lock, Maximize2, Minimize2, RefreshCw } from "lucide-react";
import { useI18n } from "../i18n";
import { StatusTag } from "./StatusIndicator";

const LOAD_FAILURE_MS = 15000;

export interface MirrorStageProps {
  title: string;
  origin: string;
  src: string;
  mark?: ComponentType<{ className?: string }>;
  loadingHint: string;
  errorMessage?: string;
  blockedHint?: string;
  fullscreen?: boolean;
  modeBadge?: string;
  leftControls?: ReactNode;
  headerExtra?: ReactNode;
  onReload: () => void;
  onOpenExternal: () => void;
  onToggleFullscreen?: () => void;
  className?: string;
}

const CHROME_BUTTON_CLASS =
  "inline-flex h-7 w-7 items-center justify-center rounded-[var(--r-sm)] border border-transparent text-[var(--text-2)] transition-colors hover:border-[var(--border-1)] hover:bg-[var(--surface)] hover:text-[var(--text-1)]";

export function MirrorStage({
  title,
  origin,
  src,
  mark: Mark,
  loadingHint,
  errorMessage,
  blockedHint,
  fullscreen = false,
  modeBadge,
  leftControls,
  headerExtra,
  onReload,
  onOpenExternal,
  onToggleFullscreen,
  className = "",
}: MirrorStageProps) {
  const { t } = useI18n();
  const [loaded, setLoaded] = useState(false);
  const [loadTimedOut, setLoadTimedOut] = useState(false);
  const loadedRef = useRef(false);

  const handleFrameLoad = useCallback(() => {
    loadedRef.current = true;
    setLoaded(true);
    setLoadTimedOut(false);
  }, []);

  useEffect(() => {
    const failureTimer = window.setTimeout(() => {
      if (!loadedRef.current) setLoadTimedOut(true);
    }, LOAD_FAILURE_MS);
    return () => window.clearTimeout(failureTimer);
  }, []);

  const failed = Boolean(errorMessage) || loadTimedOut;
  const failureText = errorMessage ?? t("mirror.stage.loadFailed");
  const statusLabel = failed
    ? t("status.error")
    : loaded
      ? t("mirror.stage.ready")
      : t("mirror.stage.connecting");
  const badgeText = failed ? "ERR" : loaded ? (modeBadge ?? "LIVE") : "SYNC";
  const fullscreenLabel = fullscreen ? t("mirror.stage.exitFullscreen") : t("mirror.stage.fullscreen");

  return (
    <div
      className={`flex min-h-0 flex-col overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-1)] bg-[var(--surface-2)] ${className}`}
    >
      <div className="flex min-h-9 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] px-2.5 py-1.5">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
          {leftControls}

          <div
            title={blockedHint ? `${title} · ${origin} · ${blockedHint}` : `${title} · ${origin}`}
            className={`${
              leftControls ? "hidden xl:inline-flex max-w-[220px]" : "flex flex-1"
            } h-7 min-w-0 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-2 font-mono text-[11px] text-[var(--text-3)]`}
          >
            <Lock className="h-3 w-3 shrink-0 text-[var(--text-3)]" strokeWidth={1.75} aria-hidden="true" />
            <span className="truncate">{origin}</span>
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {headerExtra ? <div className="flex shrink-0 items-center">{headerExtra}</div> : null}

          <span title={blockedHint ? `${statusLabel} · ${blockedHint}` : statusLabel}>
            <StatusTag tone={failed ? "bad" : loaded ? "ok" : "warn"}>{badgeText}</StatusTag>
          </span>

          <div className="flex shrink-0 items-center gap-0.5">
            <button type="button" onClick={onReload} className={CHROME_BUTTON_CLASS} title={t("common.reload")} aria-label={t("common.reload")}>
              <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
            {onToggleFullscreen ? (
              <button
                type="button"
                onClick={onToggleFullscreen}
                className={CHROME_BUTTON_CLASS}
                title={fullscreenLabel}
                aria-label={fullscreenLabel}
                aria-pressed={fullscreen}
              >
                {fullscreen ? (
                  <Minimize2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                ) : (
                  <Maximize2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                )}
              </button>
            ) : null}
            <button
              type="button"
              onClick={onOpenExternal}
              className={CHROME_BUTTON_CLASS}
              title={t("mirror.stage.openExternal")}
              aria-label={t("mirror.stage.openExternal")}
            >
              <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
            </button>
          </div>
        </div>
      </div>

      <div className="relative min-h-0 flex-1 bg-[var(--surface)]">
        {failed ? (
          <div className="flex h-full items-center justify-center p-6">
            <div className="max-w-sm space-y-3 text-center">
              <AlertTriangle className="mx-auto h-5 w-5 text-[var(--warn)]" strokeWidth={1.75} />
              <p className="text-[13px] text-[var(--text-2)]">{failureText}</p>
              <div className="flex items-center justify-center gap-2">
                <button type="button" onClick={onReload} className="btn-primary inline-flex h-8 items-center px-3 text-xs font-medium">
                  {t("mirror.stage.retry")}
                </button>
                <button
                  type="button"
                  onClick={onOpenExternal}
                  className="inline-flex h-8 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                >
                  {t("mirror.stage.openExternal")}
                </button>
              </div>
            </div>
          </div>
        ) : (
          <div className="mirror-viewport h-full w-full">
            <iframe
              className="mirror-content"
              src={src}
              title={title}
              referrerPolicy="no-referrer"
              style={{ colorScheme: "dark" }}
              onLoad={handleFrameLoad}
            />
          </div>
        )}

        {failed ? null : (
          <div
            aria-hidden={loaded}
            className={`absolute inset-0 flex flex-col items-center justify-center gap-3 bg-[var(--surface-2)] transition-opacity duration-150 ${
              loaded ? "pointer-events-none opacity-0" : "opacity-100"
            }`}
          >
            {Mark ? <Mark className="h-6 w-6 text-[var(--text-3)]" /> : null}
            <p className="text-[13px] text-[var(--text-2)]">{loadingHint}</p>
            <div className="flex flex-col items-center gap-2" aria-hidden="true">
              <span className="h-1.5 w-40 rounded-[var(--r-cell)] bg-[var(--border-1)]" />
              <span className="h-1.5 w-56 rounded-[var(--r-cell)] bg-[var(--border-1)]" />
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
