import { useEffect, useId, useState, type FormEvent } from "react";
import { Check, Copy, KeyRound } from "lucide-react";
import { cmdcodeApi } from "../api";
import { buildAddAccountPayload, buildUpdateAccountPayload } from "../helpers";
import type { CmdCodeAccount, CmdCodeAccountZDR, CmdCodeRevealResult } from "../types";
import { useI18n } from "../../../i18n";
import { copyText } from "../../../lib/format";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";

const ZDR_OPTIONS: readonly CmdCodeAccountZDR[] = ["inherit", "on", "off"];

function ZdrSelector({
  value,
  onChange,
}: {
  value: CmdCodeAccountZDR;
  onChange: (next: CmdCodeAccountZDR) => void;
}) {
  const { t } = useI18n();
  return (
    <div className="grid grid-cols-3 gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-1">
      {ZDR_OPTIONS.map((opt) => {
        const active = value === opt;
        const label =
          opt === "inherit"
            ? t("cc.accounts.zdr.inherit")
            : opt === "on"
              ? t("cc.config.zdrOn")
              : t("cc.config.zdrOff");
        return (
          <button
            key={opt}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(opt)}
            className={`rounded-[var(--r-sm)] px-2 py-1 text-xs font-medium transition-colors ${
              active
                ? "bg-[var(--surface)] text-[var(--accent-text)] shadow-xs"
                : "text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            {label}
          </button>
        );
      })}
    </div>
  );
}

export function AddAccountModal({
  open,
  onClose,
  onOpenOAuth,
  onAdded,
}: {
  open: boolean;
  onClose: () => void;
  onOpenOAuth: () => void;
  onAdded: (account: CmdCodeAccount) => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const formId = useId();
  const [name, setName] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [pauseBelow, setPauseBelow] = useState("0");
  const [zdr, setZdr] = useState<CmdCodeAccountZDR>("inherit");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (open) {
      setName("");
      setApiKey("");
      setPauseBelow("0");
      setZdr("inherit");
      setError("");
    }
  }, [open]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const built = buildAddAccountPayload({
      name,
      apiKey,
      pauseBelowCredits: pauseBelow,
      zdr,
    });
    if (!built.ok) {
      setError(
        built.error === "api_key_required"
          ? t("cc.accounts.modal.apiKeyRequired")
          : t("cc.accounts.modal.pauseFloorInvalid"),
      );
      return;
    }
    setSubmitting(true);
    setError("");
    try {
      const created = await cmdcodeApi.addAccount(built.payload);
      pushToast(t("cc.accounts.modal.addedToast"), "ok");
      onAdded(created);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t("cc.accounts.modal.addTitle")}
      maxWidth="max-w-lg"
      footer={
        <>
          <button
            type="button"
            disabled={submitting}
            onClick={() => {
              onClose();
              onOpenOAuth();
            }}
            className="mr-auto rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
          >
            {t("cc.accounts.connectOAuth")}
          </button>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("common.cancel")}
          </button>
          <button
            type="submit"
            form={formId}
            disabled={submitting}
            className="btn-primary px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
          >
            {submitting ? t("common.saving") : t("cc.accounts.modal.addSubmit")}
          </button>
        </>
      }
    >
      <form id={formId} onSubmit={handleSubmit} className="space-y-3">
        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.name")}
          </span>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("cc.accounts.modal.namePlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs"
          />
        </label>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.apiKey")}
          </span>
          <input
            type="password"
            autoFocus
            value={apiKey}
            onChange={(e) => setApiKey(e.target.value)}
            placeholder={t("cc.accounts.modal.apiKeyPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-xs"
          />
        </label>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.pauseFloor")}
          </span>
          <input
            type="number"
            min={0}
            step="0.01"
            value={pauseBelow}
            onChange={(e) => setPauseBelow(e.target.value)}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-xs tabular-nums"
          />
          <p className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.modal.pauseFloorHint")}</p>
        </label>

        <div className="space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.zdr")}
          </span>
          <ZdrSelector value={zdr} onChange={setZdr} />
          <p className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.modal.zdrHint")}</p>
        </div>

        {error && (
          <div role="alert" className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-1.5 text-xs text-[var(--bad)]">
            {error}
          </div>
        )}
      </form>
    </Modal>
  );
}

export function EditAccountModal({
  account,
  onClose,
  onUpdated,
}: {
  account: CmdCodeAccount | null;
  onClose: () => void;
  onUpdated: (updated: CmdCodeAccount) => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const formId = useId();
  const [name, setName] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [pauseBelow, setPauseBelow] = useState("0");
  const [zdr, setZdr] = useState<CmdCodeAccountZDR>("inherit");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (account) {
      setName(account.name);
      setApiKey("");
      setPauseBelow(String(account.pause_below_credits ?? 0));
      setZdr(account.zdr ?? "inherit");
      setError("");
    }
  }, [account]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!account) return;
    const built = buildUpdateAccountPayload(account, {
      name,
      apiKey,
      pauseBelowCredits: pauseBelow,
      zdr,
    });
    if (!built.ok) {
      setError(t("cc.accounts.modal.pauseFloorInvalid"));
      return;
    }
    if (Object.keys(built.payload).length === 0) {
      onClose();
      return;
    }
    setSaving(true);
    setError("");
    try {
      const updated = await cmdcodeApi.updateAccount(account.id, built.payload);
      pushToast(t("cc.accounts.modal.updatedToast"), "ok");
      onUpdated(updated);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open={account !== null}
      onClose={onClose}
      title={t("cc.accounts.modal.editTitle")}
      subtitle={account?.name}
      maxWidth="max-w-lg"
      footer={
        <>
          <button
            type="button"
            disabled={saving}
            onClick={onClose}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("common.cancel")}
          </button>
          <button
            type="submit"
            form={formId}
            disabled={saving}
            className="btn-primary px-3.5 py-1.5 text-xs font-medium disabled:opacity-50"
          >
            {saving ? t("common.saving") : t("common.save")}
          </button>
        </>
      }
    >
      <form id={formId} onSubmit={handleSubmit} className="space-y-3">
        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.name")}
          </span>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 text-xs"
          />
        </label>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.editKeyLabel")}
          </span>
          <input
            type="password"
            value={apiKey}
            onChange={(e) => setApiKey(e.target.value)}
            placeholder={t("cc.accounts.modal.apiKeyPlaceholder")}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-xs"
          />
          <p className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.modal.editKeyHint")}</p>
        </label>

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.pauseFloor")}
          </span>
          <input
            type="number"
            min={0}
            step="0.01"
            value={pauseBelow}
            onChange={(e) => setPauseBelow(e.target.value)}
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1.5 font-mono text-xs tabular-nums"
          />
          <p className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.modal.pauseFloorHint")}</p>
        </label>

        <div className="space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("cc.accounts.modal.zdr")}
          </span>
          <ZdrSelector value={zdr} onChange={setZdr} />
          <p className="text-[11px] text-[var(--text-3)]">{t("cc.accounts.modal.zdrHint")}</p>
        </div>

        {error && (
          <div role="alert" className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-1.5 text-xs text-[var(--bad)]">
            {error}
          </div>
        )}
      </form>
    </Modal>
  );
}

export function RevealKeyModal({
  revealed,
  onClose,
}: {
  revealed: CmdCodeRevealResult | null;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    setCopied(false);
  }, [revealed]);

  const handleCopy = async () => {
    if (!revealed) return;
    const ok = await copyText(revealed.api_key);
    if (ok) {
      setCopied(true);
      pushToast(t("common.copied"), "ok");
    } else {
      pushToast(t("common.copyFailed"), "bad");
    }
  };

  return (
    <Modal
      open={revealed !== null}
      onClose={onClose}
      title={t("cc.accounts.modal.revealTitle")}
      subtitle={revealed?.name}
      maxWidth="max-w-md"
      footer={
        <>
          <button
            type="button"
            onClick={() => void handleCopy()}
            className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
          >
            {copied ? (
              <Check className="h-3.5 w-3.5" strokeWidth={1.75} />
            ) : (
              <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
            )}
            <span>{copied ? t("common.copied") : t("common.copy")}</span>
          </button>
          <button
            type="button"
            onClick={onClose}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("common.close")}
          </button>
        </>
      }
    >
      {revealed && (
        <div className="space-y-2.5">
          <div className="flex items-center gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5">
            <KeyRound className="h-4 w-4 shrink-0 text-[var(--accent-text)]" strokeWidth={1.75} />
            <code className="font-mono text-xs text-[var(--text-1)] break-all select-all">
              {revealed.api_key}
            </code>
          </div>
          <p className="text-[11px] text-[var(--warn)]">{t("cc.accounts.modal.revealWarning")}</p>
        </div>
      )}
    </Modal>
  );
}
