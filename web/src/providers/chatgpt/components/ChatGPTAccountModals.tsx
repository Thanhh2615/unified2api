import { useEffect, useState, type FormEvent } from "react";
import { ExternalLink, RefreshCw, Trash2 } from "lucide-react";
import { chatgptApi } from "../api";
import type { ChatGPTImportSource, ChatGPTOAuthStart } from "../types";
import { useI18n } from "../../../i18n";
import { formatDateTime } from "../../../lib/format";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";

export interface ChatGPTAccountModalsProps {
  oauthOpen: boolean;
  onCloseOAuth: () => void;
  importOpen: boolean;
  onCloseImport: () => void;
  sourcesOpen: boolean;
  onCloseSources: () => void;
  sources?: ChatGPTImportSource[];
  onChanged: () => Promise<void> | void;
}

export function ChatGPTAccountModals({
  oauthOpen,
  onCloseOAuth,
  importOpen,
  onCloseImport,
  sourcesOpen,
  onCloseSources,
  sources: externalSources,
  onChanged,
}: ChatGPTAccountModalsProps) {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  // OAuth PKCE
  const [oauthEmail, setOauthEmail] = useState("");
  const [oauthSession, setOauthSession] = useState<ChatGPTOAuthStart | null>(null);
  const [oauthCallback, setOauthCallback] = useState("");
  const [oauthBusy, setOauthBusy] = useState(false);

  // Batch Import
  const [importPayload, setImportPayload] = useState("");
  const [importing, setImporting] = useState(false);

  // CPA / Sub2API Sources
  const [internalSources, setInternalSources] = useState<ChatGPTImportSource[]>([]);
  const [sourceKind, setSourceKind] = useState<"cpa" | "sub2api">("cpa");
  const [sourceName, setSourceName] = useState("");
  const [sourceBaseURL, setSourceBaseURL] = useState("");
  const [sourceSecret, setSourceSecret] = useState("");
  const [sourceEmail, setSourceEmail] = useState("");
  const [sourcePassword, setSourcePassword] = useState("");
  const [sourceGroupID, setSourceGroupID] = useState("");
  const [savingSource, setSavingSource] = useState(false);
  const [syncingSourceId, setSyncingSourceId] = useState<string | null>(null);
  const [deleteSourceTarget, setDeleteSourceTarget] = useState<ChatGPTImportSource | null>(null);
  const [deletingSource, setDeletingSource] = useState(false);

  const sources = externalSources ?? internalSources;

  const reloadInternalSources = async () => {
    if (externalSources !== undefined) return;
    try {
      const res = await chatgptApi.listSources();
      setInternalSources(res.sources ?? []);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    }
  };

  useEffect(() => {
    if (sourcesOpen && externalSources === undefined) {
      void reloadInternalSources();
    }
  }, [sourcesOpen, externalSources]);

  const handleStartOAuth = async () => {
    setOauthBusy(true);
    try {
      const session = await chatgptApi.startOAuth(oauthEmail.trim());
      setOauthSession(session);
      window.open(session.authorize_url, "_blank", "noopener,noreferrer");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setOauthBusy(false);
    }
  };

  const handleCompleteOAuth = async () => {
    if (!oauthSession || !oauthCallback.trim()) return;
    setOauthBusy(true);
    try {
      const res = await chatgptApi.completeOAuth(oauthSession.session_id, oauthCallback.trim());
      const label = res.account?.email || res.account?.name || oauthEmail.trim() || "account";
      setOauthSession(null);
      setOauthCallback("");
      setOauthEmail("");
      onCloseOAuth();
      pushToast(t("chatgpt.accounts.refreshOk", label), "ok");
      await onChanged();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setOauthBusy(false);
    }
  };

  const handleCancelOAuth = async () => {
    if (oauthSession) {
      await chatgptApi.cancelOAuth(oauthSession.session_id).catch(() => undefined);
    }
    setOauthSession(null);
    setOauthCallback("");
    onCloseOAuth();
  };

  const handleImport = async (e: FormEvent) => {
    e.preventDefault();
    if (!importPayload.trim()) return;
    setImporting(true);
    try {
      const res = await chatgptApi.importAccounts(importPayload);
      pushToast(
        t("chatgpt.accounts.importSuccess", res.added, res.updated, res.failed),
        res.failed > 0 && res.added === 0 ? "bad" : "ok",
      );
      setImportPayload("");
      onCloseImport();
      await onChanged();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setImporting(false);
    }
  };

  const handleSaveSource = async (e: FormEvent) => {
    e.preventDefault();
    if (!sourceBaseURL.trim()) return;
    setSavingSource(true);
    try {
      await chatgptApi.saveSource({
        kind: sourceKind,
        name: sourceName.trim() || sourceBaseURL.trim(),
        base_url: sourceBaseURL.trim(),
        ...(sourceKind === "cpa"
          ? { secret_key: sourceSecret.trim() }
          : {
              api_key: sourceSecret.trim() || undefined,
              email: sourceEmail.trim() || undefined,
              password: sourcePassword.trim() || undefined,
              group_id: sourceGroupID.trim() || undefined,
            }),
      });
      setSourceName("");
      setSourceBaseURL("");
      setSourceSecret("");
      setSourceEmail("");
      setSourcePassword("");
      setSourceGroupID("");
      await reloadInternalSources();
      await onChanged();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSavingSource(false);
    }
  };

  const handleSyncSource = async (id: string) => {
    setSyncingSourceId(id);
    try {
      const res = await chatgptApi.syncSource(id);
      if (res.ok) {
        pushToast(
          t("chatgpt.sources.syncOk", res.result.added, res.result.updated, res.result.failed),
          "ok",
        );
      } else {
        pushToast(t("chatgpt.sources.syncFail", res.error || t("status.error")), "bad");
      }
      await reloadInternalSources();
      await onChanged();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSyncingSourceId(null);
    }
  };

  const handleConfirmDeleteSource = async () => {
    if (!deleteSourceTarget) return;
    setDeletingSource(true);
    try {
      await chatgptApi.deleteSource(deleteSourceTarget.id);
      setDeleteSourceTarget(null);
      await reloadInternalSources();
      await onChanged();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setDeletingSource(false);
    }
  };

  return (
    <>
      <Modal
        open={oauthOpen}
        title={t("chatgpt.accounts.oauthTitle")}
        onClose={() => void handleCancelOAuth()}
      >
        <div className="space-y-3 text-xs">
          <p className="text-[var(--text-2)] leading-relaxed">{t("chatgpt.accounts.oauthDesc")}</p>
          {!oauthSession ? (
            <div className="space-y-2.5">
              <input
                type="email"
                value={oauthEmail}
                onChange={(e) => setOauthEmail(e.target.value)}
                placeholder={t("chatgpt.accounts.oauthEmailPlaceholder")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              <div className="flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => void handleCancelOAuth()}
                  className="btn-secondary h-8 px-3 text-xs font-medium"
                >
                  {t("common.cancel")}
                </button>
                <button
                  type="button"
                  disabled={oauthBusy}
                  onClick={() => void handleStartOAuth()}
                  className="btn-primary h-8 px-3.5 text-xs font-medium disabled:opacity-50"
                >
                  {t("chatgpt.accounts.oauthStart")}
                </button>
              </div>
            </div>
          ) : (
            <div className="panel-subtle p-3 space-y-2.5">
              <div className="flex items-center justify-between gap-2">
                <a
                  href={oauthSession.authorize_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 font-medium text-[var(--accent-text)] hover:underline"
                >
                  <span>{t("chatgpt.accounts.oauthOpen")}</span>
                  <ExternalLink className="h-3 w-3" strokeWidth={1.75} />
                </a>
                <button
                  type="button"
                  onClick={() => void handleCancelOAuth()}
                  className="text-xs text-[var(--text-3)] hover:text-[var(--text-1)]"
                >
                  {t("chatgpt.accounts.oauthCancel")}
                </button>
              </div>
              <textarea
                rows={3}
                value={oauthCallback}
                onChange={(e) => setOauthCallback(e.target.value)}
                placeholder={t("chatgpt.accounts.oauthCallbackPlaceholder")}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              <button
                type="button"
                disabled={oauthBusy || !oauthCallback.trim()}
                onClick={() => void handleCompleteOAuth()}
                className="btn-primary h-8 px-3 text-xs font-medium disabled:opacity-50"
              >
                {t("chatgpt.accounts.oauthComplete")}
              </button>
            </div>
          )}
        </div>
      </Modal>

      <Modal
        open={importOpen}
        title={t("chatgpt.accounts.importTitle")}
        onClose={onCloseImport}
      >
        <form onSubmit={handleImport} className="space-y-3">
          <textarea
            rows={7}
            value={importPayload}
            onChange={(e) => setImportPayload(e.target.value)}
            placeholder={t("chatgpt.accounts.importPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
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
              disabled={importing || !importPayload.trim()}
              className="btn-primary h-8 px-3.5 text-xs font-medium disabled:opacity-50"
            >
              {importing ? t("common.saving") : t("chatgpt.accounts.importBtn")}
            </button>
          </div>
        </form>
      </Modal>

      <Modal
        open={sourcesOpen}
        title={t("chatgpt.sources.title")}
        maxWidth="max-w-2xl"
        onClose={onCloseSources}
      >
        <div className="space-y-4">
          <form onSubmit={handleSaveSource} className="panel-subtle p-3 space-y-2.5">
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <select
                value={sourceKind}
                onChange={(e) => setSourceKind(e.target.value === "sub2api" ? "sub2api" : "cpa")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="cpa">CPA</option>
                <option value="sub2api">Sub2API</option>
              </select>
              <input
                type="text"
                value={sourceName}
                onChange={(e) => setSourceName(e.target.value)}
                placeholder={t("chatgpt.sources.name")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              <input
                type="url"
                value={sourceBaseURL}
                onChange={(e) => setSourceBaseURL(e.target.value)}
                placeholder={t("chatgpt.sources.baseUrl")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <input
                type="password"
                value={sourceSecret}
                onChange={(e) => setSourceSecret(e.target.value)}
                placeholder={sourceKind === "cpa" ? t("chatgpt.sources.secretKey") : t("chatgpt.sources.apiKey")}
                className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
              {sourceKind === "sub2api" && (
                <>
                  <input
                    type="text"
                    value={sourceEmail}
                    onChange={(e) => setSourceEmail(e.target.value)}
                    placeholder={t("chatgpt.sources.email")}
                    className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                  />
                  <input
                    type="password"
                    value={sourcePassword}
                    onChange={(e) => setSourcePassword(e.target.value)}
                    placeholder={t("chatgpt.sources.password")}
                    className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                  />
                  <input
                    type="text"
                    value={sourceGroupID}
                    onChange={(e) => setSourceGroupID(e.target.value)}
                    placeholder={t("chatgpt.sources.groupId")}
                    className="h-8 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
                  />
                </>
              )}
              <button
                type="submit"
                disabled={savingSource || !sourceBaseURL.trim()}
                className="btn-primary h-8 px-3 text-xs font-medium disabled:opacity-50"
              >
                {t("chatgpt.sources.save")}
              </button>
            </div>
          </form>

          {sources.length === 0 ? (
            <div className="py-6 text-center text-xs text-[var(--text-3)]">{t("chatgpt.sources.empty")}</div>
          ) : (
            <div className="divide-y divide-[var(--border-1)] rounded-[var(--r-md)] border border-[var(--border-1)]">
              {sources.map((src) => (
                <div key={src.id} className="flex flex-wrap items-center justify-between gap-2 p-3 text-xs">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <Badge tone="accent">{src.kind === "cpa" ? "CPA" : "Sub2API"}</Badge>
                      <span className="font-medium text-[var(--text-1)] truncate">{src.name}</span>
                    </div>
                    <div className="mt-1 font-mono text-[11px] text-[var(--text-3)] truncate">
                      {src.base_url}
                      {src.last_sync_at ? ` · ${formatDateTime(src.last_sync_at, locale)}` : ""}
                    </div>
                    {src.last_sync_error && (
                      <div className="mt-1 text-[11px] text-[var(--bad)] break-all">{src.last_sync_error}</div>
                    )}
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    <button
                      type="button"
                      disabled={syncingSourceId === src.id}
                      onClick={() => void handleSyncSource(src.id)}
                      className="btn-secondary inline-flex h-8 items-center gap-1 px-2.5 text-xs font-medium disabled:opacity-50"
                    >
                      <RefreshCw
                        className={`h-3 w-3 ${syncingSourceId === src.id ? "animate-spin" : ""}`}
                        strokeWidth={1.75}
                      />
                      <span>{t("chatgpt.sources.sync")}</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => setDeleteSourceTarget(src)}
                      className="btn-danger inline-flex h-8 items-center px-2"
                      aria-label={t("chatgpt.accounts.delete")}
                    >
                      <Trash2 className="h-3.5 w-3.5" strokeWidth={1.75} />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </Modal>

      <ConfirmModal
        open={Boolean(deleteSourceTarget)}
        title={t("chatgpt.sources.deleteTitle")}
        message={t("chatgpt.sources.confirmDelete", deleteSourceTarget?.name || deleteSourceTarget?.base_url || "")}
        confirmLabel={t("chatgpt.accounts.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={deletingSource}
        onConfirm={() => void handleConfirmDeleteSource()}
        onCancel={() => setDeleteSourceTarget(null)}
      />
    </>
  );
}
