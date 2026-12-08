import { useCallback, useEffect, useRef, useState } from "react";
import { Check, Copy, ExternalLink, LogOut, RefreshCw, ShieldCheck, XCircle } from "lucide-react";
import { opencodeApi } from "../api";
import type { OpenCodeOAuthView } from "../types";
import { validateOAuthVerificationUrl } from "../helpers";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { useToast } from "../../../components/Toast";
import { copyText, formatDateTime, isZeroGoTime } from "../../../lib/format";

type PlanId = "go" | "zen";

function connectionFingerprint(view: OpenCodeOAuthView | null): string {
  if (!view?.connected) return "";
  return JSON.stringify([
    view.account?.email ?? "",
    view.account?.organization ?? "",
    view.account?.models ?? 0,
    Boolean(view.account?.needs_login),
  ]);
}

function isPendingExpired(view: OpenCodeOAuthView | null): boolean {
  const expiresAt = view?.pending?.expires_at;
  if (!expiresAt) return false;
  const ts = Date.parse(expiresAt);
  return Number.isFinite(ts) && ts <= Date.now();
}

function SingleOAuthCard({
  plan,
  active,
  compact = false,
  onConnectionChanged,
}: {
  plan: PlanId;
  active: boolean;
  compact?: boolean;
  onConnectionChanged?: () => void | Promise<void>;
}) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [state, setState] = useState<OpenCodeOAuthView | null>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [selectedOrg, setSelectedOrg] = useState("");
  const [copiedCode, setCopiedCode] = useState(false);
  const [confirmMode, setConfirmMode] = useState<"zen_payg" | "disconnect" | null>(null);

  const pollTimerRef = useRef<number | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const mountedRef = useRef(true);
  const prevFpRef = useRef("");

  const stopPolling = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  const runAction = useCallback(
    async (
      action: "refresh" | "start" | "poll" | "cancel" | "disconnect",
      fn: (signal: AbortSignal) => Promise<OpenCodeOAuthView>,
    ) => {
      stopPolling();
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;

      setBusy(true);
      setFailure("");
      try {
        const next = await fn(controller.signal);
        if (!mountedRef.current || controller.signal.aborted) return;
        const nextFp = connectionFingerprint(next);
        const changed =
          action === "disconnect" ||
          nextFp !== prevFpRef.current ||
          (action === "poll" && next.connected && !next.pending);
        prevFpRef.current = nextFp;
        setState(next);
        if (next.pending?.organizations?.length) {
          setSelectedOrg((cur) =>
            next.pending?.organizations?.some((o) => o.id === cur) ? cur : "",
          );
        }
        if (changed) {
          await onConnectionChanged?.();
        }
      } catch (err) {
        if (!mountedRef.current || controller.signal.aborted) return;
        setFailure(err instanceof Error ? err.message : String(err));
      } finally {
        if (mountedRef.current && abortRef.current === controller) {
          setBusy(false);
          abortRef.current = null;
        }
      }
    },
    [onConnectionChanged, stopPolling],
  );

  const refresh = useCallback(() => {
    void runAction("refresh", (signal) => opencodeApi.getOAuthStatus(plan, signal));
  }, [plan, runAction]);

  const poll = useCallback(
    (id: string, orgId?: string) => {
      void runAction("poll", (signal) => opencodeApi.pollOAuth(plan, id, orgId, signal));
    },
    [plan, runAction],
  );

  const startFlow = useCallback(() => {
    void runAction("start", (signal) => opencodeApi.startOAuth(plan, signal));
  }, [plan, runAction]);

  const cancelFlow = useCallback(() => {
    void runAction("cancel", (signal) => opencodeApi.cancelOAuth(plan, signal));
  }, [plan, runAction]);

  const disconnectFlow = useCallback(() => {
    void runAction("disconnect", (signal) => opencodeApi.disconnectOAuth(plan, signal));
  }, [plan, runAction]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      stopPolling();
      abortRef.current?.abort();
    };
  }, [stopPolling]);

  useEffect(() => {
    if (active && !document.hidden) {
      refresh();
    } else {
      stopPolling();
    }
  }, [active, refresh, stopPolling]);

  useEffect(() => {
    const onVis = () => {
      if (document.hidden) {
        stopPolling();
      } else if (active) {
        refresh();
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => document.removeEventListener("visibilitychange", onVis);
  }, [active, refresh, stopPolling]);

  useEffect(() => {
    stopPolling();
    const pending = state?.pending;
    if (
      !active ||
      document.hidden ||
      busy ||
      confirmMode !== null ||
      failure ||
      !pending ||
      isPendingExpired(state) ||
      pending.status === "failed" ||
      pending.status === "choosing_org"
    ) {
      return;
    }
    const rawSeconds = Number(pending.retry_after_seconds ?? pending.interval_seconds ?? 5);
    const waitSeconds = Number.isFinite(rawSeconds) ? Math.max(1, Math.min(rawSeconds, 86400)) : 5;
    pollTimerRef.current = window.setTimeout(() => {
      if (isPendingExpired(state) || pending.status === "starting") {
        refresh();
      } else {
        poll(pending.id);
      }
    }, waitSeconds * 1000);
    return stopPolling;
  }, [active, busy, confirmMode, failure, poll, refresh, state, stopPolling]);

  const pending = state?.pending;
  const expired = isPendingExpired(state);
  const working = busy || confirmMode !== null;
  const startDisabled = working || Boolean(pending && pending.status !== "failed" && !expired);
  const safeVerifyUrl = validateOAuthVerificationUrl(pending?.verification_url);

  const handleCopyCode = async () => {
    if (!pending?.user_code) return;
    const ok = await copyText(pending.user_code);
    if (ok) {
      setCopiedCode(true);
      pushToast(t("oc.common.copied"), "ok");
      window.setTimeout(() => setCopiedCode(false), 1600);
    }
  };

  return (
    <div className={`panel-surface flex flex-col ${compact ? "gap-1.5 p-2.5" : "gap-2 p-3"}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <ShieldCheck className="h-3.5 w-3.5 text-[var(--accent-text)] shrink-0" strokeWidth={1.75} />
          <h3 className="text-xs font-semibold text-[var(--text-1)] truncate">
            {t(`oc.oauth.${plan}.title`)}
          </h3>
        </div>
        <Badge
          tone={
            state?.connected
              ? state.account?.needs_login
                ? "warn"
                : "ok"
              : pending
                ? "accent"
                : "neutral"
          }
        >
          {state?.connected
            ? state.account?.needs_login
              ? t("oc.common.pending")
              : t("oc.common.enabled")
            : pending
              ? t("oc.common.loading")
              : t("oc.common.off")}
        </Badge>
      </div>

      {plan === "go" ? (
        <p className="text-[11px] leading-snug text-[var(--text-3)]">
          {t("oc.oauth.go.noPaygNotice")}
        </p>
      ) : (
        <div className="flex flex-col gap-1">
          <p
            role="note"
            className="rounded-[var(--r-sm)] border border-[var(--bad)] bg-[var(--bad-bg)] px-2 py-1 text-[11px] font-medium leading-snug text-[var(--bad)]"
          >
            {t("oc.oauth.zen.paygWarning")}
          </p>
          <p className="text-[11px] leading-snug text-[var(--text-3)]">
            {t("oc.oauth.zen.balanceNotice")}
          </p>
        </div>
      )}

      <div className="flex flex-col gap-1 text-xs text-[var(--text-2)]">
        {state?.connected ? (
          <>
            <p className={state.account?.needs_login ? "text-[var(--warn)] font-medium" : "text-[var(--ok)] font-medium"}>
              {t(`oc.oauth.${plan}.${state.account?.needs_login ? "needsLogin" : "connected"}`)}
            </p>
            {state.account?.error && (
              <p className="text-xs text-[var(--warn)]">{state.account.error}</p>
            )}
            {state.account?.email && (
              <p className="font-mono text-xs text-[var(--text-1)]">{state.account.email}</p>
            )}
            {state.account?.organization && (
              <p className="text-xs">{t("oc.oauth.orgValue", state.account.organization)}</p>
            )}
            {state.account?.models != null && (
              <p className="text-xs tabular-nums">{t(`oc.oauth.${plan}.models`, state.account.models)}</p>
            )}
            {state.account?.expires_at && !state.account.needs_login && !isZeroGoTime(state.account.expires_at) && (
              <p className="text-xs text-[var(--text-3)] tabular-nums">
                {t("oc.oauth.expires", formatDateTime(state.account.expires_at, locale))}
              </p>
            )}
          </>
        ) : !pending ? (
          <p className="text-xs text-[var(--text-3)]">{t(`oc.oauth.${plan}.disconnected`)}</p>
        ) : null}

        {pending && (
          <div className="panel-subtle mt-0.5 flex flex-col gap-1.5 p-2.5 text-xs">
            {expired ? (
              <p className="text-[var(--warn)]">{t("oc.oauth.expired")}</p>
            ) : pending.status === "failed" ? (
              <p className="text-[var(--warn)]">{pending.error || t(`oc.oauth.${plan}.failed`)}</p>
            ) : pending.status === "choosing_org" ? (
              <div className="flex flex-col gap-2">
                <label className="text-xs font-medium text-[var(--text-2)]">
                  {t(`oc.oauth.${plan}.orgLabel`)}
                </label>
                <div className="flex flex-wrap items-center gap-2">
                  <select
                    value={selectedOrg}
                    disabled={working}
                    onChange={(e) => setSelectedOrg(e.target.value)}
                    className="flex-1 min-w-[200px] rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs text-[var(--text-1)]"
                  >
                    <option value="">{t(`oc.oauth.${plan}.chooseOrg`)}</option>
                    {(pending.organizations ?? []).map((org) => (
                      <option key={org.id} value={org.id}>
                        {org.name || org.id}
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    disabled={working || !selectedOrg}
                    onClick={() => poll(pending.id, selectedOrg)}
                    className="btn-primary px-3 py-1.5 text-xs font-medium disabled:opacity-50"
                  >
                    {t("oc.oauth.confirmOrg")}
                  </button>
                </div>
              </div>
            ) : pending.status === "starting" ? (
              <p className="text-[var(--text-2)]">{t("oc.oauth.starting")}</p>
            ) : (
              <>
                <p className="text-[var(--text-2)]">{t("oc.oauth.instructions")}</p>
                {pending.user_code && (
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-[var(--text-3)]">{t("oc.oauth.userCode")}:</span>
                    <code className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-0.5 font-mono text-[13px] font-semibold text-[var(--text-1)]">
                      {pending.user_code}
                    </code>
                    <button
                      type="button"
                      onClick={handleCopyCode}
                      className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                    >
                      {copiedCode ? (
                        <Check className="h-3.5 w-3.5 text-[var(--ok)]" />
                      ) : (
                        <Copy className="h-3.5 w-3.5" />
                      )}
                      <span>{copiedCode ? t("oc.common.copied") : t("oc.common.copy")}</span>
                    </button>
                  </div>
                )}
                {safeVerifyUrl ? (
                  <div>
                    <a
                      href={safeVerifyUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="btn-accent inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
                    >
                      <ExternalLink className="h-3.5 w-3.5" />
                      <span>{t("oc.oauth.openVerification")}</span>
                    </a>
                  </div>
                ) : (
                  <p className="text-[var(--warn)]">{t("oc.oauth.invalidUrl")}</p>
                )}
                {pending.expires_at && !isZeroGoTime(pending.expires_at) && (
                  <p className="text-[var(--text-3)] tabular-nums">
                    {t("oc.oauth.pendingExpires", formatDateTime(pending.expires_at, locale))}
                  </p>
                )}
              </>
            )}
          </div>
        )}

        {failure && (
          <p role="alert" className="text-xs text-[var(--bad)]">
            {t("oc.oauth.error", failure)}
          </p>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
        <button
          type="button"
          disabled={startDisabled}
          onClick={() => {
            if (plan === "zen") {
              setConfirmMode("zen_payg");
            } else {
              startFlow();
            }
          }}
          className="btn-primary px-2.5 py-1 text-xs font-medium disabled:opacity-50"
        >
          {t(`oc.oauth.${plan}.${state?.connected ? "reconnect" : "start"}`)}
        </button>

        <button
          type="button"
          disabled={working}
          onClick={refresh}
          className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
        >
          <RefreshCw className={`h-3 w-3 ${busy ? "animate-spin" : ""}`} />
          <span>{t("oc.common.refresh")}</span>
        </button>

        {pending && (
          <button
            type="button"
            disabled={working}
            onClick={cancelFlow}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            <XCircle className="h-3 w-3" />
            <span>{t("oc.oauth.cancel")}</span>
          </button>
        )}

        {state?.connected && (
          <button
            type="button"
            disabled={working}
            onClick={() => setConfirmMode("disconnect")}
            className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--bad)] hover:bg-[var(--bad-bg)] disabled:opacity-50"
          >
            <LogOut className="h-3 w-3" />
            <span>{t("oc.oauth.disconnectAction")}</span>
          </button>
        )}
      </div>

      <ConfirmModal
        open={confirmMode === "zen_payg"}
        title={t("oc.oauth.zen.confirmTitle")}
        message={t("oc.oauth.zen.confirmMessage")}
        confirmLabel={t("oc.oauth.zen.confirmAction")}
        cancelLabel={t("oc.common.cancel")}
        onCancel={() => setConfirmMode(null)}
        onConfirm={() => {
          setConfirmMode(null);
          startFlow();
        }}
      />

      <ConfirmModal
        open={confirmMode === "disconnect"}
        title={t(`oc.oauth.${plan}.disconnect`)}
        message={t(`oc.oauth.${plan}.disconnectConfirm`)}
        confirmLabel={t("oc.oauth.disconnectAction")}
        cancelLabel={t("oc.common.cancel")}
        danger
        onCancel={() => setConfirmMode(null)}
        onConfirm={() => {
          setConfirmMode(null);
          disconnectFlow();
        }}
      />
    </div>
  );
}

export function OAuthPanel({
  active = true,
  layout = "grid",
  compact = false,
  onConnectionChanged,
}: {
  active?: boolean;
  layout?: "grid" | "stack";
  compact?: boolean;
  onConnectionChanged?: () => void | Promise<void>;
}) {
  return (
    <div
      className={
        layout === "stack"
          ? "flex flex-col gap-2"
          : "grid grid-cols-1 lg:grid-cols-2 gap-2.5"
      }
    >
      <SingleOAuthCard
        plan="go"
        active={active}
        compact={compact}
        onConnectionChanged={onConnectionChanged}
      />
      <SingleOAuthCard
        plan="zen"
        active={active}
        compact={compact}
        onConnectionChanged={onConnectionChanged}
      />
    </div>
  );
}
