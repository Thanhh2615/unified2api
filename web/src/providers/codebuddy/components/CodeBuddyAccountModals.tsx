import { useEffect, useState, type FormEvent } from "react";
import { AlertTriangle, ExternalLink } from "lucide-react";
import { codebuddyApi } from "../api";
import { classifyCodeBuddySecret } from "../helpers";
import type { CodeBuddyOAuthSession, CodeBuddyRegion } from "../types";
import { useI18n } from "../../../i18n";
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

  useEffect(() => {
    if (!oauthSession?.auth_state || oauthSession.status !== "pending") return;
    const stateId = oauthSession.auth_state;
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      void codebuddyApi
        .oauthPoll(stateId)
        .then((next) => {
          setOauthSession(next);
          if (next.status === "completed") {
            pushToast(
              t("codebuddy.accounts.oauthSuccess", next.account_name || next.account_id || ""),
              "ok",
            );
            onCloseOAuth();
            void onChanged(next.account_id);
          } else if (next.status === "error") {
            pushToast(next.error || t("status.error"), "bad");
          }
        })
        .catch(() => {
          // transient poll failure
        });
    }, 2000);
    return () => window.clearInterval(timer);
  }, [oauthSession, onChanged, onCloseOAuth, pushToast, t]);

  const handleStartOAuth = async () => {
    setOauthStarting(true);
    try {
      const session = await codebuddyApi.oauthStart(oauthRegion);
      setOauthSession(session);
      if (session.auth_url) {
        window.open(session.auth_url, "_blank", "noopener,noreferrer");
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setOauthStarting(false);
    }
  };

  const handleCancelOAuth = async () => {
    if (oauthSession?.auth_state && oauthSession.status === "pending") {
      try {
        await codebuddyApi.oauthCancel(oauthSession.auth_state);
      } catch {
        // ignore cancel error
      }
    }
    setOauthSession(null);
    onCloseOAuth();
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
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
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
                  className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                >
                  {t("codebuddy.accounts.oauthCancel")}
                </button>
              )}
            </div>
          </div>

          {oauthSession?.status === "pending" && oauthSession.auth_url && (
            <div className="panel-subtle p-3 space-y-2 text-xs">
              <div className="flex items-center justify-between gap-2">
                <StatusTag tone="warn">{t("codebuddy.accounts.oauthWaiting")}</StatusTag>
                <a
                  href={oauthSession.auth_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 font-medium text-[var(--accent-text)] hover:underline"
                >
                  <span>{t("codebuddy.accounts.oauthOpenLink")}</span>
                  <ExternalLink className="h-3 w-3" strokeWidth={1.75} />
                </a>
              </div>
              <div className="font-mono text-[11px] text-[var(--text-3)] break-all">
                {oauthSession.auth_url}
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
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
              />
            </label>
            <label className="block space-y-1">
              <span className="text-xs font-medium text-[var(--text-2)]">
                {t("codebuddy.accounts.fieldRegion")}
              </span>
              <select
                value={addRegion}
                onChange={(e) => setAddRegion(e.target.value === "cn" ? "cn" : "intl")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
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
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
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
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 font-mono text-xs text-[var(--text-1)]"
            />
          </label>
          <div className="flex justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={onCloseAdd}
              className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)]"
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
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs text-[var(--text-1)]"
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
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] p-2.5 font-mono text-xs text-[var(--text-1)]"
          />
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={onCloseImport}
              className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)]"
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
