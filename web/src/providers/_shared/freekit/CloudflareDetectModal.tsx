import { useEffect, useState, type FormEvent } from "react";
import { Check, Search } from "lucide-react";
import { Modal } from "../../../components/Modal";
import { useToast } from "../../../components/Toast";
import { formatNumber } from "../../../lib/format";
import { cloudflareApi, createFreeKitApi } from "./api";
import { useFreeKitI18n } from "./i18n";
import type { CloudflareDetectAccountItem } from "./types";

export function CloudflareDetectModal({
  open,
  initialToken = "",
  onClose,
  onSelectAccount,
  onSavedKey,
}: {
  open: boolean;
  initialToken?: string;
  onClose: () => void;
  onSelectAccount?: (accountId: string, apiKey: string, authType: string, email: string) => void;
  onSavedKey?: () => void;
}) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();
  const [apiKey, setApiKey] = useState(initialToken);
  const [authType, setAuthType] = useState<"bearer" | "global">("bearer");
  const [email, setEmail] = useState("");
  const [keyName, setKeyName] = useState("");
  const [detecting, setDetecting] = useState(false);
  const [savingId, setSavingId] = useState("");
  const [accounts, setAccounts] = useState<CloudflareDetectAccountItem[]>([]);
  const [searched, setSearched] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (open) {
      setApiKey(initialToken);
      setAuthType("bearer");
      setEmail("");
      setKeyName("");
      setSavingId("");
      setAccounts([]);
      setSearched(false);
      setError("");
    }
  }, [initialToken, open]);

  const handleDetect = async (e: FormEvent) => {
    e.preventDefault();
    const token = apiKey.trim();
    if (!token) {
      setError(t("freekit.cf.emptyToken"));
      return;
    }
    setDetecting(true);
    setError("");
    setSearched(false);
    try {
      const res = await cloudflareApi.detectAccount({
        api_key: token,
        auth_type: authType,
        ...(authType === "global" && email.trim() ? { email: email.trim() } : {}),
      });
      const list = Array.isArray(res.accounts) ? res.accounts : [];
      setAccounts(list);
      setSearched(true);
      if (list.length === 0) {
        setError(t("freekit.cf.noneFound"));
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setDetecting(false);
    }
  };

  const handleSaveWithAccount = async (item: CloudflareDetectAccountItem) => {
    if (onSelectAccount) {
      onSelectAccount(item.id, apiKey.trim(), authType, email.trim());
      onClose();
      return;
    }
    setSavingId(item.id);
    setError("");
    try {
      await createFreeKitApi("cloudflare").addKey({
        name: keyName.trim() || item.name || `cf-${item.id.slice(0, 8)}`,
        api_key: apiKey.trim(),
        account_id: item.id,
        quota_group: item.id,
        auth_type: authType,
        ...(authType === "global" && email.trim() ? { email: email.trim() } : {}),
      });
      pushToast(t("freekit.mirror.savedTo", "Cloudflare Workers AI"), "ok");
      onSavedKey?.();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setSavingId("");
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t("freekit.cf.detectTitle")}
      subtitle={t("freekit.cf.detectSubtitle")}
      maxWidth="max-w-lg"
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <span className="text-xs text-[var(--text-3)]">{t("freekit.cf.freeLimitNote")}</span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium"
            >
              {t("common.close")}
            </button>
            <button
              type="submit"
              form="cf-detect-form"
              disabled={detecting}
              className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <Search className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{detecting ? t("freekit.cf.detecting") : t("freekit.cf.detectRun")}</span>
            </button>
          </div>
        </div>
      }
    >
      <form id="cf-detect-form" onSubmit={(e) => void handleDetect(e)} className="space-y-3">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <label className="block space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">
              {t("freekit.cf.authType")}
            </span>
            <select
              value={authType}
              onChange={(e) => setAuthType(e.target.value === "global" ? "global" : "bearer")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-3 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              <option value="bearer">{t("freekit.cf.authBearer")}</option>
              <option value="global">{t("freekit.cf.authGlobal")}</option>
            </select>
          </label>

          <label className="block space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">
              {t("freekit.mirror.keyNamePlaceholder")}
            </span>
            <input
              type="text"
              value={keyName}
              onChange={(e) => setKeyName(e.target.value)}
              placeholder="cf-personal"
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-3 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
        </div>

        {authType === "global" && (
          <label className="block space-y-1">
            <span className="block text-xs font-medium text-[var(--text-2)]">
              {t("freekit.cf.emailLabel")}
            </span>
            <input
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="you@example.com"
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-3 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
        )}

        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("freekit.cf.tokenLabel")}
          </span>
          <input
            type="password"
            value={apiKey}
            onChange={(e) => setApiKey(e.target.value)}
            placeholder={t("freekit.cf.tokenPlaceholder")}
            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-3 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
          />
        </label>

        {error && (
          <div role="alert" className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
            {error}
          </div>
        )}

        {searched && accounts.length > 0 && (
          <div className="space-y-2">
            <div className="text-xs font-medium text-[var(--text-2)]">
              {t("freekit.cf.foundTitle", formatNumber(accounts.length, locale))}
            </div>
            <div className="divide-y divide-[var(--border-1)] rounded-[var(--r-md)] border border-[var(--border-1)]">
              {accounts.map((acc) => (
                <div
                  key={acc.id}
                  className="flex items-center justify-between gap-2 px-3 py-2 text-xs"
                >
                  <div className="min-w-0">
                    <div className="font-medium text-[var(--text-1)] truncate">{acc.name}</div>
                    <div className="font-mono text-[11px] text-[var(--text-3)]">{acc.id}</div>
                  </div>
                  <button
                    type="button"
                    disabled={savingId !== ""}
                    onClick={() => void handleSaveWithAccount(acc)}
                    className="btn-primary inline-flex h-7 shrink-0 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
                  >
                    <Check className="h-3.5 w-3.5" strokeWidth={1.75} />
                    <span>
                      {onSelectAccount
                        ? t("freekit.cf.applyAccount")
                        : t("freekit.cf.useAccount")}
                    </span>
                  </button>
                </div>
              ))}
            </div>
          </div>
        )}
      </form>
    </Modal>
  );
}
