import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Copy,
  ExternalLink,
  Loader2,
  RefreshCw,
} from "lucide-react";
import { codebuddyApi } from "../api";
import { classifyCodeBuddySecret } from "../helpers";
import type { CodeBuddyOAuthSession, CodeBuddyRegion } from "../types";
import { useI18n } from "../../../i18n";
import { copyText } from "../../../lib/format";
import { Modal } from "../../../components/Modal";
import { StatusTag } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

export interface CodeBuddyAccountModalsProps {
  oauthOpen: boolean;
  onCloseOAuth: () => void;
  addOpen: boolean;
  onCloseAdd: () => void;
  importOpen: boolean;
  onCloseImport: () => void;
  onChanged: (createdAccountId?: string) => Promise<void> | void;
}

export function CodeBuddyAccountModals({
  oauthOpen,
  onCloseOAuth,
  addOpen,
  onCloseAdd,
  importOpen,
  onCloseImport,
  onChanged,
}: CodeBuddyAccountModalsProps) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  // OAuth CLI
  const [oauthRegion, setOauthRegion] = useState<CodeBuddyRegion>("intl");
  const [oauthSession, setOauthSession] = useState<CodeBuddyOAuthSession | null>(null);
  const [oauthStarting, setOauthStarting] = useState(false);
  const [oauthChecking, setOauthChecking] = useState(false);
  const [oauthPollWarning, setOauthPollWarning] = useState("");
  const [copiedLink, setCopiedLink] = useState(false);

  // Manual Add
  const [addName, setAddName] = useState("");
  const [addRegion, setAddRegion] = useState<CodeBuddyRegion>("intl");
  const [addKey, setAddKey] = useState("");
  const [addProxy, setAddProxy] = useState("");
  const [adding, setAdding] = useState(false);

  // Batch Import
  const [importRegion, setImportRegion] = useState<CodeBuddyRegion>("intl");
  const [importText, setImportText] = useState("");
  const [importing, setImporting] = useState(false);

  // Keep latest callbacks in a ref so frequent parent re-renders (e.g. 1s clock ticks)
  // never tear down and starve the active OAuth polling timer.
  const callbacksRef = useRef({ onChanged, onCloseOAuth, pushToast, t });
  callbacksRef.current = { onChanged, onCloseOAuth, pushToast, t };

  const pollTimerRef = useRef<number | null>(null);
  const closeTimerRef = useRef<number | null>(null);
  const copyTimerRef = useRef<number | null>(null);
  const inFlightRef = useRef(false);
  const generationRef = useRef(0);
  const triggerPollRef = useRef<((showChecking: boolean) => void) | null>(null);

  const clearOAuthTimers = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
  }, []);

  const pollOnce = useCallback(
    async (stateId: string, gen: number, showChecking: boolean): Promise<"pending" | "done"> => {
      if (inFlightRef.current || generationRef.current !== gen) return "pending";
      inFlightRef.current = true;
      if (showChecking) setOauthChecking(true);
      try {
        const next = await codebuddyApi.oauthPoll(stateId);
        if (generationRef.current !== gen) return "done";

        if (next.status === "completed") {
          clearOAuthTimers();
          setOauthPollWarning("");
          setOauthSession(next);
          const { onChanged: notifyChanged, onCloseOAuth: closeOAuth, pushToast: toast, t: tr } =
            callbacksRef.current;
          toast(
            tr("codebuddy.accounts.oauthSuccess", next.account_name || next.account_id || ""),
            "ok",
          );
          void Promise.resolve(notifyChanged(next.account_id)).catch(() => {});
          closeTimerRef.current = window.setTimeout(() => {
            if (generationRef.current === gen) {
              closeTimerRef.current = null;
              closeOAuth();
            }
          }, 1200);
          return "done";
        }

        if (next.status === "error") {
          clearOAuthTimers();
          setOauthPollWarning("");
          setOauthSession({ ...next, auth_state: next.auth_state || stateId });
          const { pushToast: toast, t: tr } = callbacksRef.current;
          toast(next.error || tr("status.error"), "bad");
          return "done";
        }

        if (next.status === "cancelled") {
          clearOAuthTimers();
          setOauthPollWarning("");
          setOauthSession({ ...next, auth_state: next.auth_state || stateId });
          return "done";
        }

        setOauthPollWarning(next.error ? next.error : "");
        return "pending";
      } catch (err) {
        if (generationRef.current !== gen) return "done";
        setOauthPollWarning(err instanceof Error ? err.message : String(err));
        return "pending";
      } finally {
        if (generationRef.current === gen) {
          inFlightRef.current = false;
          if (showChecking) {
            setOauthChecking(false);
          }
        }
      }
    },
    [clearOAuthTimers],
  );

  const pendingStateId =
    oauthOpen && oauthSession?.status === "pending" ? (oauthSession.auth_state ?? "") : "";

  useEffect(() => {
    if (!pendingStateId) {
      triggerPollRef.current = null;
      return;
    }

    const gen = generationRef.current;
    let stopped = false;

    const scheduleNext = () => {
      if (stopped || generationRef.current !== gen) return;
      if (pollTimerRef.current !== null) {
        window.clearTimeout(pollTimerRef.current);
      }
      pollTimerRef.current = window.setTimeout(() => {
        pollTimerRef.current = null;
        void runTick(false);
      }, 2000);
    };

    const runTick = async (showChecking: boolean) => {
      if (stopped || generationRef.current !== gen || inFlightRef.current) return;
      const outcome = await pollOnce(pendingStateId, gen, showChecking);
      if (!stopped && generationRef.current === gen && outcome === "pending") {
        scheduleNext();
      }
    };

    const triggerImmediate = (showChecking: boolean) => {
      if (stopped || generationRef.current !== gen || inFlightRef.current) return;
      if (pollTimerRef.current !== null) {
        window.clearTimeout(pollTimerRef.current);
        pollTimerRef.current = null;
      }
      void runTick(showChecking);
    };

    const onWindowFocus = () => triggerImmediate(false);
    const onVisibilityChange = () => {
      if (!document.hidden) triggerImmediate(false);
    };

    triggerPollRef.current = triggerImmediate;
    window.addEventListener("focus", onWindowFocus);
    document.addEventListener("visibilitychange", onVisibilityChange);
    scheduleNext();

    return () => {
      stopped = true;
      triggerPollRef.current = null;
      if (pollTimerRef.current !== null) {
        window.clearTimeout(pollTimerRef.current);
        pollTimerRef.current = null;
      }
      window.removeEventListener("focus", onWindowFocus);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [pendingStateId, pollOnce]);

  useEffect(() => {
    if (!oauthOpen) {
      generationRef.current += 1;
      inFlightRef.current = false;
      clearOAuthTimers();
      setOauthSession(null);
      setOauthStarting(false);
      setOauthPollWarning("");
      setOauthChecking(false);
      setCopiedLink(false);
    }
  }, [oauthOpen, clearOAuthTimers]);

  useEffect(() => {
    return () => {
      generationRef.current += 1;
      inFlightRef.current = false;
      clearOAuthTimers();
    };
  }, [clearOAuthTimers]);

  const handleStartOAuth = async () => {
    generationRef.current += 1;
    const gen = generationRef.current;
    inFlightRef.current = false;
    clearOAuthTimers();
    setOauthPollWarning("");
    setCopiedLink(false);
    setOauthStarting(true);
    try {
      const session = await codebuddyApi.oauthStart(oauthRegion);
      if (generationRef.current !== gen) return;
      setOauthSession(session);
      if (session.auth_url) {
        window.open(session.auth_url, "_blank", "noopener,noreferrer");
      }
    } catch (err) {
      if (generationRef.current !== gen) return;
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      if (generationRef.current === gen) {
        setOauthStarting(false);
      }
    }
  };

  const handleCopyOAuthLink = async () => {
    const authUrl = oauthSession?.auth_url;
    if (!authUrl) return;
    const gen = generationRef.current;
    const ok = await copyText(authUrl);
    if (generationRef.current !== gen) return;
    if (!ok) {
      pushToast(t("common.copyFailed"), "bad");
      return;
    }
    setCopiedLink(true);
    pushToast(t("common.copied"), "ok");
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      if (generationRef.current === gen) setCopiedLink(false);
    }, 1500);
  };

  const handleCheckNow = () => {
    triggerPollRef.current?.(true);
  };

  const handleCancelOAuth = async () => {
    const stateToCancel =
      oauthSession?.status === "pending" ? oauthSession.auth_state : undefined;
    generationRef.current += 1;
    const gen = generationRef.current;
    inFlightRef.current = false;
    clearOAuthTimers();
    setOauthSession(null);
    setOauthStarting(false);
    setOauthPollWarning("");
    setOauthChecking(false);
    setCopiedLink(false);
    onCloseOAuth();
    if (stateToCancel) {
      try {
        await codebuddyApi.oauthCancel(stateToCancel);
      } catch {
        // ignore cancel error
      }
      if (generationRef.current !== gen) return;
    }
  };

  const handleAddAccount = async (e: FormEvent) => {
    e.preventDefault();
    const raw = addKey.trim();
    if (!raw) return;
    setAdding(true);
    try {
      const kind = classifyCodeBuddySecret(raw);
      const created = await codebuddyApi.addAccount({
        name: addName.trim() || undefined,
        region: addRegion,
        proxy: addProxy.trim() || undefined,
        ...(kind === "api_key" ? { api_key: raw } : { access_token: raw }),
      });
      setAddName("");
      setAddKey("");
      setAddProxy("");
      onCloseAdd();
      await onChanged(created.id);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setAdding(false);
    }
  };

  const handleBatchImport = async (e: FormEvent) => {
    e.preventDefault();
    if (!importText.trim()) return;
    setImporting(true);
    try {
      const res = await codebuddyApi.importAccounts(importText, importRegion);
      pushToast(t("codebuddy.accounts.importSuccess", res.added, res.updated), "ok");
      setImportText("");
      onCloseImport();
      await onChanged();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setImporting(false);
    }
  };

  return (
    <>
      <Modal
        open={oauthOpen}
        title={t("codebuddy.accounts.oauthTitle")}
        onClose={() => void handleCancelOAuth()}
      >
        <div className="space-y-3 text-xs">
          <div className="flex flex-wrap items-end gap-2.5">
            <label className="block flex-1 min-w-[160px] space-y-1">
              <span className="text-xs font-medium text-[var(--text-2)]">
                {t("codebuddy.accounts.fieldRegion")}
              </span>
              <select
                value={oauthRegion}
                disabled={oauthSession?.status === "pending"}
                onChange={(e) => setOauthRegion(e.target.value === "cn" ? "cn" : "intl")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="intl">{t("codebuddy.accounts.region.intl")}</option>
                <option value="cn">{t("codebuddy.accounts.region.cn")}</option>
              </select>
            </label>

            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={oauthStarting || oauthSession?.status === "pending"}
                onClick={() => void handleStartOAuth()}
                className="btn-primary h-8 px-3.5 text-xs font-medium disabled:opacity-50"
              >
                {t("codebuddy.accounts.oauthStart")}
              </button>
              {oauthSession?.status === "pending" && (
                <button
                  type="button"
                  onClick={() => void handleCancelOAuth()}
                  className="btn-secondary h-8 px-3 text-xs font-medium"
                >
                  {t("codebuddy.accounts.oauthCancel")}
                </button>
              )}
            </div>
          </div>

          {oauthSession?.status === "pending" && oauthSession.auth_url && (
            <div className="panel-subtle p-3 space-y-2.5 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="inline-flex items-center gap-1.5">
                  <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-[var(--warn)]" strokeWidth={1.75} />
                  <StatusTag tone="warn">{t("codebuddy.accounts.oauthWaiting")}</StatusTag>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <a
                    href={oauthSession.auth_url}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="btn-soft-blue inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium"
                  >
                    <span>{t("codebuddy.accounts.oauthOpenLink")}</span>
                    <ExternalLink className="h-3 w-3" strokeWidth={1.75} />
                  </a>
                  <button
                    type="button"
                    onClick={() => void handleCopyOAuthLink()}
                    className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium"
                  >
                    {copiedLink ? (
                      <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
                    ) : (
                      <Copy className="h-3 w-3" strokeWidth={1.75} />
                    )}
                    <span>{copiedLink ? t("common.copied") : t("codebuddy.accounts.oauthCopyLink")}</span>
                  </button>
                  <button
                    type="button"
                    disabled={oauthChecking}
                    onClick={handleCheckNow}
                    className="btn-secondary inline-flex h-7 items-center gap-1 px-2.5 text-xs font-medium disabled:opacity-50"
                  >
                    <RefreshCw
                      className={`h-3 w-3 ${oauthChecking ? "animate-spin" : ""}`}
                      strokeWidth={1.75}
                    />
                    <span>
                      {oauthChecking
                        ? t("codebuddy.accounts.oauthChecking")
                        : t("codebuddy.accounts.oauthCheckNow")}
                    </span>
                  </button>
                </div>
              </div>
              <p className="text-[11px] leading-relaxed text-[var(--text-2)]">
                {t("codebuddy.accounts.oauthIncognitoHint")}
              </p>
              <div className="font-mono text-[11px] text-[var(--text-3)] break-all select-all">
                {oauthSession.auth_url}
              </div>
              {oauthPollWarning && (
                <div
                  role="status"
                  aria-live="polite"
                  className="flex items-start gap-2 rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-2.5 py-1.5 text-[11px] text-[var(--warn)]"
                >
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                  <span className="break-all">
                    {t("codebuddy.accounts.oauthPollRetrying", oauthPollWarning)}
                  </span>
                </div>
              )}
            </div>
          )}

          {oauthSession?.status === "completed" && (
            <div
              role="status"
              className="flex items-start gap-2 rounded-[var(--r-md)] border border-[var(--ok)]/40 bg-[var(--ok-bg)] px-3 py-2.5 text-xs text-[var(--ok)]"
            >
              <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0" strokeWidth={1.75} />
              <div className="space-y-0.5 min-w-0">
                <div className="font-medium break-all">
                  {t(
                    "codebuddy.accounts.oauthSuccess",
                    oauthSession.account_name || oauthSession.account_id || "",
                  )}
                </div>
                <div className="text-[11px] opacity-90">
                  {t("codebuddy.accounts.oauthSyncedHint")}
                </div>
              </div>
            </div>
          )}

          {oauthSession?.status === "error" && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
            >
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
              <span className="break-all">{oauthSession.error || t("status.error")}</span>
            </div>
          )}
        </div>
      </Modal>

      <Modal
        open={addOpen}
        title={t("codebuddy.accounts.addTitle")}
        onClose={onCloseAdd}
      >
        <form onSubmit={handleAddAccount} className="space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <label className="block space-y-1">
              <span className="text-xs font-medium text-[var(--text-2)]">
                {t("codebuddy.accounts.fieldName")}
              </span>
              <input
                type="text"
                value={addName}
                onChange={(e) => setAddName(e.target.value)}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </label>
            <label className="block space-y-1">
              <span className="text-xs font-medium text-[var(--text-2)]">
                {t("codebuddy.accounts.fieldRegion")}
              </span>
              <select
                value={addRegion}
                onChange={(e) => setAddRegion(e.target.value === "cn" ? "cn" : "intl")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="intl">{t("codebuddy.accounts.region.intl")}</option>
                <option value="cn">{t("codebuddy.accounts.region.cn")}</option>
              </select>
            </label>
          </div>
          <label className="block space-y-1">
            <span className="text-xs font-medium text-[var(--text-2)]">
              {t("codebuddy.accounts.fieldApiKey")}
            </span>
            <input
              type="text"
              value={addKey}
              onChange={(e) => setAddKey(e.target.value)}
              placeholder="ck_... / eyJ..."
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-xs font-medium text-[var(--text-2)]">
              {t("codebuddy.accounts.fieldProxy")}
            </span>
            <input
              type="text"
              value={addProxy}
              onChange={(e) => setAddProxy(e.target.value)}
              placeholder="http://user:pass@host:port"
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
          <div className="flex justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={onCloseAdd}
              className="btn-secondary h-8 px-3 text-xs font-medium"
            >
              {t("common.cancel")}
            </button>
            <button
              type="submit"
              disabled={adding || !addKey.trim()}
              className="btn-primary h-8 px-3.5 text-xs font-medium disabled:opacity-50"
            >
              {adding ? t("common.saving") : t("codebuddy.accounts.addButton")}
            </button>
          </div>
        </form>
      </Modal>

      <Modal
        open={importOpen}
        title={t("codebuddy.accounts.importTitle")}
        onClose={onCloseImport}
      >
        <form onSubmit={handleBatchImport} className="space-y-3">
          <label className="block space-y-1">
            <span className="text-xs font-medium text-[var(--text-2)]">
              {t("codebuddy.accounts.fieldRegion")}
            </span>
            <select
              value={importRegion}
              onChange={(e) => setImportRegion(e.target.value === "cn" ? "cn" : "intl")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              <option value="intl">{t("codebuddy.accounts.region.intl")}</option>
              <option value="cn">{t("codebuddy.accounts.region.cn")}</option>
            </select>
          </label>
          <textarea
            rows={7}
            value={importText}
            onChange={(e) => setImportText(e.target.value)}
            placeholder={t("codebuddy.accounts.importPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={onCloseImport}
              className="btn-secondary h-8 px-3 text-xs font-medium"
            >
              {t("common.cancel")}
            </button>
            <button
              type="submit"
              disabled={importing || !importText.trim()}
              className="btn-primary h-8 px-3.5 text-xs font-medium disabled:opacity-50"
            >
              {importing ? t("common.saving") : t("codebuddy.accounts.importButton")}
            </button>
          </div>
        </form>
      </Modal>
    </>
  );
}
