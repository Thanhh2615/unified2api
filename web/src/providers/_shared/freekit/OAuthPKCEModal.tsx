import { useCallback, useEffect, useRef, useState } from "react";
import { Check, Copy, ExternalLink, Loader2 } from "lucide-react";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import { copyText } from "../../../lib/format";
import { openRouterOAuthApi } from "./api";
import { parseOpenRouterCallbackInput } from "./helpers";
import { useFreeKitI18n } from "./i18n";

export function OAuthPKCEModal({
  open,
  onClose,
  onSuccess,
}: {
  open: boolean;
  onClose: () => void;
  onSuccess: (keyId?: string) => void;
}) {
  const { t } = useFreeKitI18n();
  const { pushToast } = useToast();
  const [authUrl, setAuthUrl] = useState("");
  const [callbackInput, setCallbackInput] = useState("");
  const [statusMessage, setStatusMessage] = useState("");
  const [statusTone, setStatusTone] = useState<"idle" | "pending" | "ok" | "bad">("idle");
  const [error, setError] = useState("");
  const [starting, setStarting] = useState(false);
  const [completing, setCompleting] = useState(false);
  const [copiedLink, setCopiedLink] = useState(false);
  const pollRef = useRef<number | null>(null);
  const closeTimerRef = useRef<number | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  const stopTimers = useCallback(() => {
    if (pollRef.current !== null) {
      window.clearInterval(pollRef.current);
      pollRef.current = null;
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

  useEffect(() => {
    if (!open) {
      stopTimers();
      setAuthUrl("");
      setCallbackInput("");
      setStatusMessage("");
      setStatusTone("idle");
      setError("");
      setCopiedLink(false);
    }
    return () => stopTimers();
  }, [open, stopTimers]);

  const startPolling = useCallback(() => {
    stopTimers();
    pollRef.current = window.setInterval(() => {
      void openRouterOAuthApi
        .status()
        .then((res) => {
          if (res.state === "success") {
            stopTimers();
            const msg = t("freekit.oauth.success", res.key_name || res.key_id || "OpenRouter");
            setStatusTone("ok");
            setStatusMessage(msg);
            pushToast(msg, "ok");
            onSuccess(res.key_id);
            closeTimerRef.current = window.setTimeout(() => onClose(), 800);
          } else if (res.state === "failed") {
            stopTimers();
            const msg = t("freekit.oauth.failed", res.error || t("status.error"));
            setStatusTone("bad");
            setStatusMessage(msg);
          }
        })
        .catch(() => {
          // keep polling across transient errors
        });
    }, 2000);
  }, [onClose, onSuccess, pushToast, stopTimers, t]);

  const handleStart = async () => {
    setStarting(true);
    setError("");
    try {
      const res = await openRouterOAuthApi.start();
      setAuthUrl(res.auth_url);
      setStatusTone("pending");
      setStatusMessage(
        res.already_running ? t("freekit.oauth.alreadyRunning") : t("freekit.oauth.waiting"),
      );
      startPolling();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setStarting(false);
    }
  };

  const handleCopyLink = async () => {
    if (!authUrl) return;
    const ok = await copyText(authUrl);
    if (ok) {
      setCopiedLink(true);
      pushToast(t("freekit.common.copied"), "ok");
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopiedLink(false);
      }, 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const handleComplete = async () => {
    const parsed = parseOpenRouterCallbackInput(callbackInput);
    if (!parsed.ok) {
      setError(t("freekit.oauth.callbackRequired"));
      return;
    }
    setCompleting(true);
    setError("");
    try {
      const res = await openRouterOAuthApi.complete({
        code: parsed.code,
        state: parsed.state,
        callback_url: callbackInput.trim(),
      });
      stopTimers();
      const label = res.key?.name || res.key_name || res.key_id || "OpenRouter";
      const msg = t("freekit.oauth.success", label);
      setStatusTone("ok");
      setStatusMessage(msg);
      pushToast(msg, "ok");
      onSuccess(res.key?.id ?? res.key_id);
      closeTimerRef.current = window.setTimeout(() => onClose(), 800);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setCompleting(false);
    }
  };

  const handleCancel = () => {
    stopTimers();
    if (authUrl) {
      void openRouterOAuthApi.cancel().catch(() => {});
    }
    onClose();
  };

  return (
    <Modal
      open={open}
      onClose={handleCancel}
      title={t("freekit.oauth.title")}
      subtitle={t("freekit.oauth.subtitle")}
      maxWidth="max-w-lg"
      footer={
        <>
          <button
            type="button"
            onClick={handleCancel}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("common.cancel")}
          </button>
          {!authUrl ? (
            <button
              type="button"
              disabled={starting}
              onClick={() => void handleStart()}
              className="btn-accent inline-flex items-center gap-1.5 px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
            >
              <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{starting ? t("common.loading") : t("freekit.oauth.start")}</span>
            </button>
          ) : (
            <button
              type="button"
              disabled={completing}
              onClick={() => void handleComplete()}
              className="btn-primary px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
            >
              {completing ? t("freekit.common.saving") : t("freekit.oauth.complete")}
            </button>
          )}
        </>
      }
    >
      <div className="space-y-3">
        {!authUrl ? (
          <p className="text-xs leading-relaxed text-[var(--text-2)]">{t("freekit.oauth.intro")}</p>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <a
              href={authUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="btn-accent inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
            >
              <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("freekit.oauth.openLink")}</span>
            </a>
            <button
              type="button"
              onClick={() => void handleCopyLink()}
              className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {copiedLink ? (
                <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
              ) : (
                <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
              )}
              <span>{copiedLink ? t("freekit.common.copied") : t("freekit.oauth.copyLink")}</span>
            </button>
          </div>
        )}

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("freekit.oauth.callbackLabel")}
          </span>
          <input
            type="text"
            value={callbackInput}
            onChange={(e) => setCallbackInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && callbackInput.trim()) {
                e.preventDefault();
                void handleComplete();
              }
            }}
            placeholder={t("freekit.oauth.callbackPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 py-1.5 font-mono text-xs text-[var(--text-1)]"
          />
        </label>

        {statusMessage && (
          <div
            role="status"
            className={`flex items-center gap-2 rounded-[var(--r-md)] border px-3 py-2 text-xs ${
              statusTone === "ok"
                ? "border-[var(--ok)]/40 bg-[var(--ok-bg)] text-[var(--ok)]"
                : statusTone === "bad"
                  ? "border-[var(--bad)]/40 bg-[var(--bad-bg)] text-[var(--bad)]"
                  : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)]"
            }`}
          >
            {statusTone === "pending" && (
              <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-[var(--accent-text)]" />
            )}
            <span>{statusMessage}</span>
          </div>
        )}

        {error && (
          <div role="alert" className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
            {error}
          </div>
        )}
      </div>
    </Modal>
  );
}
