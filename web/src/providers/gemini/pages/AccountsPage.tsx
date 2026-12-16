import { useCallback, useEffect, useMemo, useState } from "react";
import {
  CheckCircle2,
  Pencil,
  Plus,
  Plug,
  RefreshCw,
  RotateCw,
  ShieldAlert,
  Trash2,
} from "lucide-react";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { Modal } from "../../../components/Modal";
import { StatusTag, type StatusTone } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

function toStatusTagTone(tone: ReturnType<typeof geminiCookieTone>): StatusTone {
  return tone === "ok" || tone === "warn" || tone === "bad" ? tone : "neutral";
}
import { useI18n } from "../../../i18n";
import { apiRequest } from "../../../lib/api";
import { formatProxyDisplay, formatShortDate } from "../../../lib/format";
import { formatProxyIntelCompact } from "../../../lib/proxyIntel";
import { BrowserBridgeModal } from "../../_shared/freekit/BrowserBridgeModal";
import {
  checkGeminiCookie,
  createGeminiCookie,
  deleteGeminiCookie,
  listGeminiCookies,
  listGeminiProxies,
  parseManualCookieInput,
  rotateGeminiCookie,
  syncGeminiCookie,
  toggleGeminiCookie,
  updateGeminiCookie,
} from "../api";
import type { GeminiCookieAccount, GeminiProxyItem } from "../types";
import { geminiCookieLabel, geminiCookieTone } from "../status";

interface BridgeStatusLight {
  paired?: boolean;
  paired_count?: number;
}

const AUTHUSER_SLOTS = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9] as const;

export function AccountsPage() {
  const { t, lang, locale } = useI18n();
  const { pushToast } = useToast();

  const [accounts, setAccounts] = useState<GeminiCookieAccount[]>([]);
  const [proxies, setProxies] = useState<GeminiProxyItem[]>([]);
  const [pairedClients, setPairedClients] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null);

  const [bridgeOpen, setBridgeOpen] = useState(false);

  // Manual import modal state
  const [importOpen, setImportOpen] = useState(false);
  const [importLabel, setImportLabel] = useState("");
  const [importNote, setImportNote] = useState("");
  const [importAuthuser, setImportAuthuser] = useState(0);
  const [importRaw, setImportRaw] = useState("");
  const [importUpsert, setImportUpsert] = useState(true);
  const [importing, setImporting] = useState(false);
  const [importError, setImportError] = useState<string | null>(null);

  // Edit modal state
  const [editTarget, setEditTarget] = useState<GeminiCookieAccount | null>(null);
  const [editLabel, setEditLabel] = useState("");
  const [editNote, setEditNote] = useState("");
  const [editAuthuser, setEditAuthuser] = useState(0);
  const [savingEdit, setSavingEdit] = useState(false);

  // Delete confirm state
  const [deleteTarget, setDeleteTarget] = useState<GeminiCookieAccount | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [cookieRes, proxyRes, bridgeRes] = await Promise.all([
        listGeminiCookies(),
        listGeminiProxies(),
        apiRequest<BridgeStatusLight>("/api/hub/bridge/status").catch(
          (): BridgeStatusLight => ({ paired: false, paired_count: 0 }),
        ),
      ]);
      setAccounts(cookieRes.items ?? []);
      setProxies(proxyRes.items ?? []);
      setPairedClients(
        typeof bridgeRes.paired_count === "number"
          ? bridgeRes.paired_count
          : bridgeRes.paired
            ? 1
            : 0,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const parsedImport = useMemo(() => parseManualCookieInput(importRaw), [importRaw]);

  useEffect(() => {
    if (parsedImport.detectedAuthuser !== null) {
      setImportAuthuser(parsedImport.detectedAuthuser);
    }
  }, [parsedImport.detectedAuthuser]);

  const handleToggle = async (acc: GeminiCookieAccount) => {
    setBusyId(acc.id);
    try {
      await toggleGeminiCookie(acc.id);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleCheck = async (acc: GeminiCookieAccount) => {
    setBusyId(acc.id);
    try {
      const res = await checkGeminiCookie(acc.id);
      if (res.ok) {
        pushToast(t("gemini.accounts.checkDoneOk", acc.label, res.took_ms), "ok");
      } else {
        pushToast(t("gemini.accounts.checkDoneFail", acc.label, res.detail || "error"), "bad");
      }
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleRotate = async (acc: GeminiCookieAccount) => {
    setBusyId(acc.id);
    try {
      const res = await rotateGeminiCookie(acc.id);
      if (res.ok) {
        pushToast(t("gemini.accounts.rotateDoneOk", acc.label), "ok");
      } else {
        pushToast(t("gemini.accounts.rotateDoneFail", acc.label, res.detail || "error"), "bad");
      }
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleProxyChange = async (acc: GeminiCookieAccount, proxyId: number) => {
    setBusyId(acc.id);
    try {
      await updateGeminiCookie(acc.id, { proxy_id: proxyId });
      pushToast(t("gemini.accounts.proxySaved", acc.label), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setBusyId(null);
    }
  };

  const handleImportSubmit = async () => {
    setImportError(null);
    if (!parsedImport.cookieHeader) {
      setImportError(t("gemini.accounts.importEmpty"));
      return;
    }
    const label = importLabel.trim() || `gemini-u${importAuthuser}`;
    setImporting(true);
    try {
      if (importUpsert) {
        const res = await syncGeminiCookie({
          label,
          authuser: importAuthuser,
          cookie: parsedImport.cookieHeader,
        });
        pushToast(res.message || `${label}: ${res.action}`, res.success ? "ok" : "bad");
      } else {
        await createGeminiCookie({
          label,
          cookie: parsedImport.cookieHeader,
          note: importNote.trim(),
          authuser: importAuthuser,
        });
        pushToast(label, "ok");
      }
      setImportOpen(false);
      setImportRaw("");
      setImportLabel("");
      setImportNote("");
      await load();
    } catch (err) {
      setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setImporting(false);
    }
  };

  const openEditModal = (acc: GeminiCookieAccount) => {
    setEditTarget(acc);
    setEditLabel(acc.label);
    setEditNote(acc.note ?? "");
    setEditAuthuser(acc.authuser ?? 0);
  };

  const handleSaveEdit = async () => {
    if (!editTarget) return;
    setSavingEdit(true);
    try {
      await updateGeminiCookie(editTarget.id, {
        label: editLabel.trim() || editTarget.label,
        note: editNote,
        authuser: editAuthuser,
      });
      setEditTarget(null);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSavingEdit(false);
    }
  };

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await deleteGeminiCookie(deleteTarget.id);
      setDeleteTarget(null);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-3">
      <div className="shrink-0 flex flex-wrap items-start justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-base font-semibold text-[var(--text-1)]">
              {t("gemini.accounts.title")}
            </h1>
            <Badge tone="neutral" className="tabular-nums">
              {accounts.length}
            </Badge>
          </div>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.accounts.subtitle")}</p>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            aria-label={t("common.refresh")}
            title={t("common.refresh")}
            className="btn-secondary inline-flex h-8 w-8 items-center justify-center disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
          </button>
          <button
            type="button"
            onClick={() => setBridgeOpen(true)}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Plug className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("gemini.accounts.openBridge")}</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setImportError(null);
              setImportOpen(true);
            }}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("gemini.accounts.importBtn")}</span>
          </button>
        </div>
      </div>

      <div className="shrink-0 panel-surface flex flex-wrap items-center justify-between gap-3 px-4 py-3">
        <div className="flex items-start gap-2.5 min-w-0">
          {pairedClients > 0 ? (
            <CheckCircle2 className="mt-0.5 h-4 w-4 text-[var(--ok)] shrink-0" strokeWidth={1.5} />
          ) : (
            <Plug className="mt-0.5 h-4 w-4 text-[var(--accent-text)] shrink-0" strokeWidth={1.5} />
          )}
          <div className="min-w-0">
            <div className="text-xs font-semibold text-[var(--text-1)]">
              {t("gemini.accounts.bridgeBannerTitle")}
            </div>
            <div className="text-xs text-[var(--text-2)]">
              {pairedClients > 0
                ? t("gemini.accounts.bridgeBannerConnected")
                : t("gemini.accounts.bridgeBannerDisconnected")}
            </div>
          </div>
        </div>
        <button
          type="button"
          onClick={() => setBridgeOpen(true)}
          className={`inline-flex h-8 items-center px-3 text-xs font-medium shrink-0 ${
            pairedClients > 0 ? "btn-soft-emerald" : "btn-soft-blue"
          }`}
        >
          {t("gemini.accounts.openBridge")}
        </button>
      </div>

      {error && (
        <div role="alert" className="shrink-0 panel-surface border-[var(--bad-border)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
          {error}
        </div>
      )}

      {loading && accounts.length === 0 ? (
        <div className="panel-surface flex flex-1 items-center justify-center p-8 text-xs text-[var(--text-3)]">
          {t("common.loading")}
        </div>
      ) : accounts.length === 0 ? (
        <div className="panel-surface flex-1 flex flex-col items-center justify-center gap-2 p-8 text-center">
          <p className="text-sm font-medium text-[var(--text-1)]">{t("gemini.accounts.emptyTitle")}</p>
          <p className="text-xs text-[var(--text-2)] max-w-md mx-auto">{t("gemini.accounts.emptySub")}</p>
          <div className="mt-2 flex flex-wrap items-center justify-center gap-2">
            <button
              type="button"
              onClick={() => {
                setImportError(null);
                setImportOpen(true);
              }}
              className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("gemini.accounts.importBtn")}</span>
            </button>
            <button
              type="button"
              onClick={() => setBridgeOpen(true)}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Plug className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("gemini.accounts.openBridge")}</span>
            </button>
          </div>
        </div>
      ) : (
        <div className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
          <div className="flex-1 min-h-0 overflow-auto">
            <table className="w-full text-left text-xs">
              <thead className="sticky top-0 z-10 border-b border-[var(--border-1)] bg-[var(--surface-2)] text-[11px] text-[var(--text-3)]">
                <tr>
                  <th className="px-3.5 py-2 font-medium">{t("gemini.accounts.colLabel")}</th>
                  <th className="px-3 py-2 font-medium">{t("gemini.accounts.colHealth")}</th>
                  <th className="px-3 py-2 font-medium">{t("gemini.accounts.colCookies")}</th>
                  <th className="px-3 py-2 font-medium">{t("gemini.accounts.colSlot")}</th>
                  <th className="px-3 py-2 font-medium">{t("gemini.accounts.colProxy")}</th>
                  <th className="px-3 py-2 font-medium text-right">{t("gemini.accounts.colFail")}</th>
                  <th className="px-3.5 py-2 font-medium text-right">{t("gemini.accounts.colActions")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {accounts.map((acc) => {
                  const isBusy = busyId === acc.id;
                  return (
                    <tr key={acc.id} className="hover:bg-[var(--surface-2)]/50">
                      <td className="px-3.5 py-2.5">
                        <div className="flex items-center gap-2">
                          <span className="font-medium text-[var(--text-1)]">{acc.label}</span>
                          {acc.sapisid_tail && (
                            <span className="font-mono text-[10px] text-[var(--text-3)]">
                              …{acc.sapisid_tail}
                            </span>
                          )}
                        </div>
                        {acc.note && <div className="mt-0.5 text-[11px] text-[var(--text-2)]">{acc.note}</div>}
                        {acc.last_error && (
                          <div className="mt-0.5 text-[11px] font-mono text-[var(--bad)] max-w-xs truncate">
                            {acc.last_error}
                          </div>
                        )}
                        {acc.last_ok_at > 0 && (
                          <div className="mt-0.5 text-[10px] text-[var(--text-3)] tabular-nums">
                            {formatShortDate(acc.last_ok_at, locale)}
                          </div>
                        )}
                      </td>
                      <td className="px-3 py-2.5">
                        <StatusTag tone={toStatusTagTone(geminiCookieTone(acc))}>
                          {geminiCookieLabel(acc, t)}
                        </StatusTag>
                      </td>
                      <td className="px-3 py-2.5">
                        <div className="flex flex-wrap items-center gap-1">
                          <Badge tone={acc.has_1psidts ? "ok" : "warn"}>
                            {t("gemini.accounts.badge1PSIDTS")}
                          </Badge>
                          <Badge
                            tone={acc.has_osid ? "ok" : "warn"}
                            className={!acc.has_osid ? "cursor-help" : ""}
                          >
                            <span title={acc.has_osid ? undefined : t("gemini.accounts.missingOSID")}>
                              {t("gemini.accounts.badgeOSID")}
                            </span>
                          </Badge>
                        </div>
                      </td>
                      <td className="px-3 py-2.5 font-mono text-[var(--text-2)] tabular-nums">
                        /u/{acc.authuser ?? 0}/
                      </td>
                      <td className="px-3 py-2.5">
                        <select
                          aria-label={`${t("gemini.accounts.colProxy")} ${acc.label}`}
                          value={acc.proxy_id ?? 0}
                          disabled={isBusy}
                          onChange={(e) => void handleProxyChange(acc, Number(e.target.value))}
                          className="h-7 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                        >
                          <option value={0}>{t("gemini.common.auto")}</option>
                          {proxies
                            .filter((p) => !p.trashed || acc.proxy_id === p.id)
                            .map((p) => {
                              const meta = formatProxyIntelCompact(p.intel, lang);
                              const trashedTag = p.trashed ? ` [${t("gemini.proxies.tabTrash")}]` : "";
                              return (
                                <option key={p.id} value={p.id}>
                                  {p.name || formatProxyDisplay(p.url)}
                                  {meta ? ` · ${meta}` : ""}
                                  {trashedTag}
                                </option>
                              );
                            })}
                        </select>
                      </td>
                      <td className="px-3 py-2.5 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {acc.fail_count}
                      </td>
                      <td className="px-3.5 py-2.5">
                        <div className="flex items-center justify-end gap-1">
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleCheck(acc)}
                            className="btn-soft-blue inline-flex h-7 items-center px-2 text-xs font-medium disabled:opacity-50"
                          >
                            {isBusy ? t("gemini.accounts.checking") : t("gemini.accounts.check")}
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleRotate(acc)}
                            title={t("gemini.accounts.rotate")}
                            aria-label={t("gemini.accounts.rotate")}
                            className="btn-secondary inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
                          >
                            <RotateCw className="h-3.5 w-3.5" strokeWidth={1.5} />
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleToggle(acc)}
                            className="btn-secondary inline-flex h-7 items-center px-2 text-xs font-medium disabled:opacity-50"
                          >
                            {acc.status === "enabled"
                              ? t("gemini.common.disable")
                              : t("gemini.common.enable")}
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => openEditModal(acc)}
                            title={t("gemini.common.edit")}
                            aria-label={t("gemini.common.edit")}
                            className="btn-secondary inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
                          >
                            <Pencil className="h-3.5 w-3.5" strokeWidth={1.5} />
                          </button>
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => setDeleteTarget(acc)}
                            title={t("gemini.common.delete")}
                            aria-label={t("gemini.common.delete")}
                            className="btn-danger inline-flex h-7 w-7 items-center justify-center disabled:opacity-50"
                          >
                            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}

      <BrowserBridgeModal
        open={bridgeOpen}
        initialTab="extension"
        onClose={() => setBridgeOpen(false)}
        onSynced={() => void load()}
      />

      <Modal
        open={importOpen}
        title={t("gemini.accounts.importTitle")}
        subtitle={t("gemini.accounts.importSub")}
        onClose={() => {
          if (!importing) setImportOpen(false);
        }}
        footer={
          <>
            <button
              type="button"
              disabled={importing}
              onClick={() => setImportOpen(false)}
              className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium"
            >
              {t("gemini.common.cancel")}
            </button>
            <button
              type="submit"
              disabled={importing || !parsedImport.cookieHeader}
              onClick={() => void handleImportSubmit()}
              className="btn-primary inline-flex h-8 items-center px-3.5 text-xs font-medium disabled:opacity-50"
            >
              {t("gemini.accounts.importSubmit")}
            </button>
          </>
        }
      >
        <div className="space-y-3 text-xs">
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="space-y-1">
              <span className="block font-medium text-[var(--text-2)]">
                {t("gemini.accounts.labelField")}
              </span>
              <input
                type="text"
                value={importLabel}
                onChange={(e) => setImportLabel(e.target.value)}
                placeholder={t("gemini.accounts.labelPlaceholder")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
            </label>
            <label className="space-y-1">
              <span className="block font-medium text-[var(--text-2)]">
                {t("gemini.accounts.slotField")}
              </span>
              <select
                value={importAuthuser}
                onChange={(e) => setImportAuthuser(Number(e.target.value))}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                {AUTHUSER_SLOTS.map((slot) => (
                  <option key={slot} value={slot}>
                    /u/{slot}/
                  </option>
                ))}
              </select>
            </label>
          </div>

          <label className="block space-y-1">
            <span className="block font-medium text-[var(--text-2)]">
              {t("gemini.accounts.importRawLabel")}
            </span>
            <textarea
              rows={5}
              value={importRaw}
              onChange={(e) => setImportRaw(e.target.value)}
              placeholder={t("gemini.accounts.importRawPlaceholder")}
              className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2.5 font-mono text-[11px] text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
            />
          </label>

          {parsedImport.cookieHeader && (
            <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 space-y-1.5">
              <div className="text-[11px] text-[var(--text-2)]">
                {t(
                  "gemini.accounts.importDetected",
                  parsedImport.format.toUpperCase(),
                  parsedImport.cookieNames.length,
                  [
                    parsedImport.has1PSID ? "1PSID" : null,
                    parsedImport.has1PSIDTS ? "1PSIDTS" : null,
                    parsedImport.hasOSID ? "OSID" : null,
                    parsedImport.hasSAPISID ? "SAPISID" : null,
                  ]
                    .filter(Boolean)
                    .join(", ") || "—",
                )}
              </div>
              {!parsedImport.has1PSID && (
                <div className="flex items-center gap-1.5 text-[11px] text-[var(--bad)]">
                  <ShieldAlert className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
                  <span>{t("gemini.accounts.importMissing1PSID")}</span>
                </div>
              )}
              {!parsedImport.hasOSID && (
                <div className="flex items-center gap-1.5 text-[11px] text-[var(--warn)]">
                  <ShieldAlert className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
                  <span>{t("gemini.accounts.importMissingOSID")}</span>
                </div>
              )}
            </div>
          )}

          {!importUpsert && (
            <label className="block space-y-1">
              <span className="block font-medium text-[var(--text-2)]">
                {t("gemini.accounts.noteField")}
              </span>
              <input
                type="text"
                value={importNote}
                onChange={(e) => setImportNote(e.target.value)}
                placeholder={t("gemini.accounts.notePlaceholder")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
              />
            </label>
          )}

          <label className="flex items-center gap-2 text-xs text-[var(--text-2)] cursor-pointer">
            <input
              type="checkbox"
              className="u-checkbox"
              checked={importUpsert}
              onChange={(e) => setImportUpsert(e.target.checked)}
            />
            <span>{t("gemini.accounts.importSyncMode")}</span>
          </label>

          {importError && (
            <div className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
              {importError}
            </div>
          )}
        </div>
      </Modal>

      <Modal
        open={editTarget !== null}
        title={t("gemini.accounts.editTitle")}
        onClose={() => {
          if (!savingEdit) setEditTarget(null);
        }}
        maxWidth="max-w-md"
        footer={
          <>
            <button
              type="button"
              disabled={savingEdit}
              onClick={() => setEditTarget(null)}
              className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium"
            >
              {t("gemini.common.cancel")}
            </button>
            <button
              type="button"
              disabled={savingEdit}
              onClick={() => void handleSaveEdit()}
              className="btn-primary inline-flex h-8 items-center px-3.5 text-xs font-medium disabled:opacity-50"
            >
              {t("gemini.common.save")}
            </button>
          </>
        }
      >
        <div className="space-y-3 text-xs">
          <label className="block space-y-1">
            <span className="font-medium text-[var(--text-2)]">{t("gemini.accounts.labelField")}</span>
            <input
              type="text"
              value={editLabel}
              onChange={(e) => setEditLabel(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
          <label className="block space-y-1">
            <span className="font-medium text-[var(--text-2)]">{t("gemini.accounts.slotField")}</span>
            <select
              value={editAuthuser}
              onChange={(e) => setEditAuthuser(Number(e.target.value))}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              {AUTHUSER_SLOTS.map((slot) => (
                <option key={slot} value={slot}>
                  /u/{slot}/
                </option>
              ))}
            </select>
          </label>
          <label className="block space-y-1">
            <span className="font-medium text-[var(--text-2)]">{t("gemini.accounts.noteField")}</span>
            <input
              type="text"
              value={editNote}
              onChange={(e) => setEditNote(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
        </div>
      </Modal>

      <ConfirmModal
        open={deleteTarget !== null}
        danger
        busy={deleting}
        title={t("gemini.accounts.deleteConfirmTitle")}
        message={t("gemini.accounts.deleteConfirmMsg", deleteTarget?.label ?? "")}
        confirmLabel={t("gemini.common.delete")}
        cancelLabel={t("gemini.common.cancel")}
        onConfirm={() => void handleDeleteConfirm()}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
