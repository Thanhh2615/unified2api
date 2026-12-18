import { useEffect, useRef, useState } from "react";
import { Check, Copy, ExternalLink, Mail, Send } from "lucide-react";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import { copyText } from "../../../lib/format";
import { codebuddyApi } from "../api";
import {
  buildCodeBuddyAppealDraft,
  extractCodeBuddyRequestId,
  formatCodeBuddyRegionLabel,
} from "../helpers";
import type { CodeBuddyAccount, CodeBuddyAppealResult } from "../types";

export function safeHttpUrl(raw?: string): string {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) return "";
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === "https:" || parsed.protocol === "http:") {
      return parsed.toString();
    }
  } catch {
    // Reject malformed or non-HTTP(S) schemes such as javascript:/data:.
  }
  return "";
}

export function buildMailtoHref(
  region: CodeBuddyAccount["region"],
  supportEmail: string,
  requestId: string,
  draftBody: string,
): string {
  const subject = `Account Restriction Appeal (Error 11140)${requestId ? ` - RequestID ${requestId}` : ""}`;
  const params: string[] = [];
  if (region !== "cn") {
    params.push(`cc=${encodeURIComponent("codebuddy_ai@tencent.com")}`);
  }
  params.push(`subject=${encodeURIComponent(subject)}`);
  params.push(`body=${encodeURIComponent(draftBody)}`);
  return `mailto:${supportEmail}?${params.join("&")}`;
}

export function CodeBuddyAppealModal({
  account,
  onClose,
}: {
  account: CodeBuddyAccount | null;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [draft, setDraft] = useState("");
  const [result, setResult] = useState<CodeBuddyAppealResult | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [copied, setCopied] = useState(false);

  const activeAccountIdRef = useRef<string | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }

    if (!account) {
      activeAccountIdRef.current = null;
      setResult(null);
      setSubmitting(false);
      setCopied(false);
      return;
    }

    const currentId = account.id;
    activeAccountIdRef.current = currentId;
    const initialDraft = buildCodeBuddyAppealDraft(account);
    setDraft(initialDraft);
    setResult(null);
    setSubmitting(false);
    setCopied(false);

    let cancelled = false;
    // Pre-fetch official SSO jump link without submitting a feedback ticket yet.
    void codebuddyApi
      .appealAccount(currentId, { content: initialDraft, mode: "link_only" })
      .then((res) => {
        if (!cancelled && activeAccountIdRef.current === currentId) {
          setResult((current) => (current?.submitted ? current : res));
        }
      })
      .catch(() => {
        // Fallback links are computed locally if pre-fetch is unavailable.
      });

    return () => {
      cancelled = true;
      activeAccountIdRef.current = null;
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, [account]);

  const handleSubmit = async () => {
    if (!account || submitting) return;
    const targetId = account.id;
    setSubmitting(true);
    try {
      const res = await codebuddyApi.appealAccount(targetId, {
        content: draft.trim(),
        mode: "submit",
      });
      if (activeAccountIdRef.current !== targetId) return;
      setResult(res);
      if (res.submitted) {
        const endpoint = res.endpoint_used || "/v2/feedback";
        pushToast(
          res.feedback_id
            ? t("codebuddy.accounts.appealSubmitted", endpoint, res.feedback_id)
            : t("codebuddy.accounts.appealSubmittedNoId", endpoint),
          "ok",
        );
      } else {
        pushToast(
          t("codebuddy.accounts.appealFallbackNotice", res.submit_error || t("status.error")),
          "info",
        );
      }
    } catch (err) {
      if (activeAccountIdRef.current !== targetId) return;
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      if (activeAccountIdRef.current === targetId) {
        setSubmitting(false);
      }
    }
  };

  const handleCopy = async () => {
    const ok = await copyText(draft);
    if (!ok) {
      pushToast(t("common.copyFailed"), "bad");
      return;
    }
    setCopied(true);
    pushToast(t("codebuddy.accounts.appealCopied"), "ok");
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      setCopied(false);
    }, 1500);
  };

  const reqId = account ? result?.request_id || extractCodeBuddyRequestId(account.last_error) : "";
  const defaultPortalUrl = account
    ? account.region === "cn"
      ? "https://cloud.tencent.com/online-service?from=connect-us&Is=sdk-floatbar"
      : "https://console.tencentcloud.com/workorder/category"
    : "";
  const portalUrl = account
    ? safeHttpUrl(result?.redirect_url) ||
      safeHttpUrl(result?.sso_appeal_url) ||
      safeHttpUrl(result?.support_url) ||
      defaultPortalUrl
    : "";
  const supportEmail = account
    ? result?.support_email || (account.region === "cn" ? "codebuddy@tencent.com" : "workbuddycode_ai@tencent.com")
    : "";
  const mailtoUrl = account ? buildMailtoHref(account.region, supportEmail, reqId, draft) : "";

  return (
    <Modal
      open={Boolean(account)}
      title={t("codebuddy.accounts.appealTitle")}
      subtitle={account?.email || account?.name || account?.id}
      onClose={onClose}
    >
      {account && (
        <div className="space-y-3 text-xs">
          <p className="text-[var(--text-2)]">{t("codebuddy.accounts.appealHint")}</p>

          <div className="panel-subtle p-2.5 grid grid-cols-1 sm:grid-cols-2 gap-1.5 font-mono text-[11px]">
            <div className="truncate">
              <span className="text-[var(--text-3)]">{t("codebuddy.accounts.colAccount")}: </span>
              <span className="text-[var(--text-1)]">{account.email || account.name}</span>
            </div>
            <div className="truncate">
              <span className="text-[var(--text-3)]">{t("codebuddy.accounts.colRegion")}: </span>
              <span className="text-[var(--text-1)]">{formatCodeBuddyRegionLabel(account.region)}</span>
            </div>
            {account.user_id && (
              <div className="truncate">
                <span className="text-[var(--text-3)]">UID: </span>
                <span className="text-[var(--text-1)]">{account.user_id}</span>
              </div>
            )}
            {reqId && (
              <div className="truncate">
                <span className="text-[var(--text-3)]">{t("codebuddy.accounts.appealRequestId")}: </span>
                <span className="text-[var(--text-1)]">{reqId}</span>
              </div>
            )}
          </div>

          <label className="block space-y-1">
            <span className="text-[11px] font-medium text-[var(--text-2)]">
              {t("codebuddy.accounts.appealMessageLabel")}
            </span>
            <textarea
              rows={7}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-[11.5px] text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>

          {result?.submitted && (
            <div className="rounded-[var(--r-md)] border border-[var(--ok)]/30 bg-[var(--ok)]/10 px-3 py-2 text-[11.5px] text-[var(--ok)]">
              {result.feedback_id
                ? t("codebuddy.accounts.appealSubmitted", result.endpoint_used || "/v2/feedback", result.feedback_id)
                : t("codebuddy.accounts.appealSubmittedNoId", result.endpoint_used || "/v2/feedback")}
            </div>
          )}

          {result && !result.submitted && result.submit_error && (
            <div className="rounded-[var(--r-md)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-3 py-2 text-[11.5px] text-[var(--warn)]">
              {t("codebuddy.accounts.appealFallbackNotice", result.submit_error)}
            </div>
          )}

          {safeHttpUrl(result?.sso_appeal_url) && (
            <div className="text-[11px] text-[var(--text-3)]">
              {t("codebuddy.accounts.appealSsoReady")}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                disabled={submitting || !draft.trim()}
                onClick={() => void handleSubmit()}
                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <Send className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{submitting ? t("codebuddy.accounts.appealSubmitting") : t("codebuddy.accounts.appealSubmitApi")}</span>
              </button>
              <a
                href={portalUrl}
                target="_blank"
                rel="noopener noreferrer"
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
              >
                <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("codebuddy.accounts.appealOpenPortal")}</span>
              </a>
              <a
                href={mailtoUrl}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
              >
                <Mail className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{t("codebuddy.accounts.appealOpenEmail")}</span>
              </a>
            </div>

            <button
              type="button"
              onClick={() => void handleCopy()}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium"
            >
              {copied ? <Check className="h-3.5 w-3.5 text-[var(--ok)]" /> : <Copy className="h-3.5 w-3.5" />}
              <span>{copied ? t("common.copied") : t("codebuddy.accounts.appealCopyDraft")}</span>
            </button>
          </div>
        </div>
      )}
    </Modal>
  );
}
