import { useEffect, useMemo, useState } from "react";
import { ExternalLink, ShieldAlert } from "lucide-react";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import { useI18n } from "../../../i18n";
import {
  createGeminiCookie,
  parseManualCookieInput,
  syncGeminiCookie,
} from "../../gemini/api";

const AUTHUSER_SLOTS = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9] as const;

export function GeminiAccountImportModal({
  open,
  onClose,
  onImported,
}: {
  open: boolean;
  onClose: () => void;
  onImported: () => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [label, setLabel] = useState("");
  const [note, setNote] = useState("");
  const [authuser, setAuthuser] = useState(0);
  const [raw, setRaw] = useState("");
  const [upsert, setUpsert] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const parsed = useMemo(() => parseManualCookieInput(raw), [raw]);

  useEffect(() => {
    if (parsed.detectedAuthuser !== null) {
      setAuthuser(parsed.detectedAuthuser);
    }
  }, [parsed.detectedAuthuser]);

  useEffect(() => {
    if (!open) {
      setError(null);
    }
  }, [open]);

  const handleSubmit = async () => {
    setError(null);
    if (!parsed.cookieHeader) {
      setError(t("gemini.accounts.importEmpty"));
      return;
    }
    const finalLabel = label.trim() || `gemini-u${authuser}`;
    setSubmitting(true);
    try {
      if (upsert) {
        const res = await syncGeminiCookie({
          label: finalLabel,
          authuser,
          cookie: parsed.cookieHeader,
        });
        pushToast(res.message || `${finalLabel}: ${res.action}`, res.success ? "ok" : "bad");
      } else {
        await createGeminiCookie({
          label: finalLabel,
          cookie: parsed.cookieHeader,
          note: note.trim(),
          authuser,
        });
        pushToast(finalLabel, "ok");
      }
      setRaw("");
      setLabel("");
      setNote("");
      onClose();
      onImported();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      title={t("gemini.accounts.importTitle")}
      subtitle={t("gemini.accounts.importSubtitle")}
      onClose={() => {
        if (!submitting) onClose();
      }}
      maxWidth="max-w-lg"
      footer={
        <>
          <a
            href="https://gemini.google.com/app"
            target="_blank"
            rel="noopener noreferrer"
            className="mr-auto inline-flex h-8 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
          >
            <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>gemini.google.com</span>
          </a>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="inline-flex h-8 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("common.cancel")}
          </button>
          <button
            type="button"
            disabled={submitting || !parsed.cookieHeader}
            onClick={() => void handleSubmit()}
            className="btn-primary inline-flex h-8 items-center px-3.5 text-xs font-medium disabled:opacity-50"
          >
            {submitting ? t("common.saving") : t("gemini.accounts.importSubmit")}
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
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              placeholder={t("gemini.accounts.labelPlaceholder")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
          <label className="space-y-1">
            <span className="block font-medium text-[var(--text-2)]">
              {t("gemini.accounts.slotField")}
            </span>
            <select
              value={authuser}
              onChange={(e) => setAuthuser(Number(e.target.value))}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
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
            value={raw}
            onChange={(e) => setRaw(e.target.value)}
            placeholder={t("gemini.accounts.importRawPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] p-2.5 font-mono text-[11px] text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
        </label>

        {parsed.cookieHeader && (
          <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5 space-y-1.5">
            <div className="text-[11px] text-[var(--text-2)]">
              {t(
                "gemini.accounts.importDetected",
                parsed.format.toUpperCase(),
                parsed.cookieNames.length,
                [
                  parsed.has1PSID ? "1PSID" : null,
                  parsed.has1PSIDTS ? "1PSIDTS" : null,
                  parsed.hasOSID ? "OSID" : null,
                  parsed.hasSAPISID ? "SAPISID" : null,
                ]
                  .filter(Boolean)
                  .join(", ") || "—",
              )}
            </div>
            {!parsed.has1PSID && (
              <div className="flex items-center gap-1.5 text-[11px] text-[var(--bad)]">
                <ShieldAlert className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                <span>{t("gemini.accounts.importMissing1PSID")}</span>
              </div>
            )}
            {!parsed.hasOSID && (
              <div className="flex items-center gap-1.5 text-[11px] text-[var(--warn)]">
                <ShieldAlert className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
                <span>{t("gemini.accounts.importMissingOSID")}</span>
              </div>
            )}
          </div>
        )}

        {!upsert && (
          <label className="block space-y-1">
            <span className="block font-medium text-[var(--text-2)]">
              {t("gemini.accounts.noteField")}
            </span>
            <input
              type="text"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder={t("gemini.accounts.notePlaceholder")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
        )}

        <label className="flex items-center gap-2 text-xs text-[var(--text-2)] cursor-pointer">
          <input
            type="checkbox"
            className="u-checkbox"
            checked={upsert}
            onChange={(e) => setUpsert(e.target.checked)}
          />
          <span>{t("gemini.accounts.importSyncMode")}</span>
        </label>

        {error && (
          <div className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
            {error}
          </div>
        )}
      </div>
    </Modal>
  );
}
