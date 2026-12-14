import { useCallback, useEffect, useRef, useState } from "react";
import { Check, Copy, ExternalLink, Loader2 } from "lucide-react";
import { cmdcodeApi } from "../api";
import { validateOAuthCallbackInput } from "../helpers";
import { useI18n } from "../../../i18n";
import { copyText } from "../../../lib/format";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";

export function OAuthModal({
  open,
  onClose,
  onSuccess,
}: {
  open: boolean;
  onClose: () => void;
  onSuccess: (accountId?: string) => void;
}) {
  const { t } = useI18n();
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

  const stopPolling = useCallback(() => {
    if (pollRef.current !== null) {
      window.clearInterval(pollRef.current);
      pollRef.current = null;
    }
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    if (!open) {
      stopPolling();
      setAuthUrl("");
      setCallbackInput("");
      setStatusMessage("");
      setStatusTone("idle");
      setError("");
      setCopiedLink(false);
    }
    return () => stopPolling();
  }, [open, stopPolling]);

  const startPolling = useCallback(() => {
    stopPolling();
    pollRef.current = window.setInterval(() => {
      void cmdcodeApi
        .oauthStatus()
        .then((res) => {
          if (res.state === "success") {
            stopPolling();
            const msg = t("cc.oauth.success", res.account_name || "");
            setStatusTone("ok");
            setStatusMessage(msg);
            pushToast(msg, "ok");
            onSuccess(res.account_id);
            closeTimerRef.current = window.setTimeout(() => onClose(), 900);
          } else if (res.state === "failed") {
            stopPolling();
            const msg = t("cc.oauth.failed", res.error || t("status.error"));
            setStatusTone("bad");
            setStatusMessage(msg);
          }
        })
        .catch(() => {
          // ignore transient polling failure
        });
    }, 2000);
  }, [onClose, onSuccess, pushToast, stopPolling, t]);

  const handleStart = async () => {
    setStarting(true);
    setError("");
    try {
      const res = await cmdcodeApi.oauthStart();
      setAuthUrl(res.auth_url);
      setStatusTone("pending");
      setStatusMessage(res.already_running ? t("cc.oauth.alreadyRunning") : t("cc.oauth.waiting"));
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
      pushToast(t("common.copied"), "ok");
      window.setTimeout(() => setCopiedLink(false), 1500);
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  const handleComplete = async () => {
    const check = validateOAuthCallbackInput(callbackInput);
    if (!check.ok) {
      setError(t("cc.oauth.callbackRequired"));
      return;
    }
    setCompleting(true);
    setError("");
    try {
      const res = await cmdcodeApi.oauthComplete(check.url);
      stopPolling();
      const msg = t("cc.oauth.success", res.account_name || "");
      setStatusTone("ok");
      setStatusMessage(msg);
      pushToast(msg, "ok");
      onSuccess(res.account_id);
      closeTimerRef.current = window.setTimeout(() => onClose(), 900);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setCompleting(false);
    }
  };

  const handleCancel = () => {
    stopPolling();
    if (authUrl) {
      void cmdcodeApi.oauthCancel().catch(() => {});
    }
    onClose();
  };

  return (
    <Modal
      open={open}
      onClose={handleCancel}
      title={t("cc.oauth.title")}
      maxWidth="max-w-lg"
      footer={
        <>
          {!authUrl ? (
            <button
              type="button"
              disabled={starting}
              onClick={() => void handleStart()}
              className="btn-primary px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
            >
              {starting ? t("common.loading") : t("cc.oauth.start")}
            </button>
          ) : (
            <button
              type="button"
              disabled={completing}
              onClick={() => void handleComplete()}
              className="btn-primary px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
            >
              {completing ? t("common.saving") : t("cc.oauth.complete")}
            </button>
          )}
          <button
            type="button"
            onClick={handleCancel}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("common.cancel")}
          </button>
        </>
      }
    >
      <div className="space-y-3">
        {!authUrl ? (
          <p className="text-xs leading-relaxed text-[var(--text-2)]">{t("cc.oauth.intro")}</p>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <a
                href={authUrl}
                target="_blank"
                rel="noopener noreferrer"
                className="btn-accent inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
              >
                <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("cc.oauth.openLink")}</span>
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
                <span>{copiedLink ? t("common.copied") : t("cc.oauth.copyLink")}</span>
              </button>
            </div>

            <label className="block space-y-1">
              <span className="block text-xs font-medium text-[var(--text-2)]">
                {t("cc.oauth.callbackLabel")}
              </span>
              <input
                type="text"
                value={callbackInput}
                onChange={(e) => setCallbackInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    void handleComplete();
                  }
                }}
                placeholder={t("cc.oauth.callbackPlaceholder")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-xs"
              />
            </label>
          </>
        )}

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
          <div role="alert" className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-1.5 text-xs text-[var(--bad)]">
            {error}
          </div>
        )}
      </div>
    </Modal>
  );
}
