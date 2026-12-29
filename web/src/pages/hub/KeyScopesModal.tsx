import { useEffect, useMemo, useState } from "react";
import { Shield } from "lucide-react";
import { useI18n } from "../../i18n";
import type { HubTranslationKey } from "../../i18n/vi";
import {
  allowsProvider,
  formatChatGPTPlan,
  formatCodeBuddyPlan,
  summarizeChatGPTScope,
  summarizeClaudeScope,
  summarizeCmdCodeScope,
  summarizeCodeBuddyScope,
  validateChatGPTScopeDraft,
  validateClaudeScopeDraft,
  validateCmdCodeScopeDraft,
  validateCodeBuddyScopeDraft,
  type ChatGPTScopeAccountOption,
  type ChatGPTScopeDraft,
  type ClaudeScopeAccountOption,
  type ClaudeScopeDraft,
  type CmdCodeScopeAccountOption,
  type CmdCodeScopeDraft,
  type CodeBuddyScopeAccountOption,
  type CodeBuddyScopeDraft,
  type ProviderScopeDraft,
} from "../../lib/scopes";
import { Badge } from "../../components/Badge";
import { Modal } from "../../components/Modal";
import { StatusBar } from "../../components/StatusIndicator";
import { useToast } from "../../components/Toast";
import { ClaudeScopePicker } from "./ClaudeScopePicker";
import { CmdCodeScopePicker } from "./CmdCodeScopePicker";
import { ProviderAccountScopePicker } from "./ProviderAccountScopePicker";
import type { APIKeyView, ProviderSummary } from "../../types/hub";
import type {
  CompressionCombo,
  KeyCompressionMode,
  KeyCompressionOverride,
} from "../../types/compression";
import {
  normalizeKeyCompressionOverride,
  validateKeyCompressionOverride,
} from "../compression/helpers";

export type AccountScopedProviderId = "claude" | "cmdcode" | "codebuddy" | "chatgpt";

const SCOPED_PROVIDER_ORDER: readonly AccountScopedProviderId[] = [
  "claude",
  "cmdcode",
  "codebuddy",
  "chatgpt",
];

const DEFAULT_SCOPED_PROVIDER_NAMES: Record<AccountScopedProviderId, string> = {
  claude: "Claude",
  cmdcode: "Command Code",
  codebuddy: "CodeBuddy",
  chatgpt: "ChatGPT",
};

export interface KeyScopesDraftValue {
  scopes: string[];
  claude: ClaudeScopeDraft;
  cmdcode: CmdCodeScopeDraft;
  codebuddy: CodeBuddyScopeDraft;
  chatgpt: ChatGPTScopeDraft;
  compression?: KeyCompressionOverride;
}

export function toggleScopeList(current: readonly string[], target: string): string[] {
  if (target === "*") {
    return ["*"];
  }
  const specifics = current.filter((s) => s !== "*");
  if (specifics.includes(target)) {
    const next = specifics.filter((s) => s !== target);
    return next.length > 0 ? next : ["*"];
  }
  return [...specifics, target];
}

function cloneScopeDraft(draft: ProviderScopeDraft): ProviderScopeDraft {
  return {
    mode: draft.mode,
    accounts: [...draft.accounts],
    plans: [...draft.plans],
  };
}

function cloneKeyScopesDraft(value: KeyScopesDraftValue): KeyScopesDraftValue {
  const normCompression = normalizeKeyCompressionOverride(value.compression);
  return {
    scopes: value.scopes.length > 0 ? [...value.scopes] : ["*"],
    claude: cloneScopeDraft(value.claude),
    cmdcode: cloneScopeDraft(value.cmdcode),
    codebuddy: cloneScopeDraft(value.codebuddy),
    chatgpt: cloneScopeDraft(value.chatgpt),
    compression:
      normCompression.mode === "combo"
        ? { mode: "combo", combo_id: normCompression.combo_id }
        : { mode: normCompression.mode },
  };
}

export function validateKeyScopesDraft(
  draft: KeyScopesDraftValue,
  availableProviderIds: ReadonlySet<string>,
): { provider: AccountScopedProviderId; messageKey: HubTranslationKey } | null {
  if (availableProviderIds.has("claude")) {
    const err = validateClaudeScopeDraft(draft.scopes, draft.claude);
    if (err === "accounts_required") {
      return { provider: "claude", messageKey: "hub.keys.claudeScopeAccountsRequired" };
    }
    if (err === "plans_required") {
      return { provider: "claude", messageKey: "hub.keys.claudeScopePlansRequired" };
    }
  }
  if (availableProviderIds.has("cmdcode")) {
    const err = validateCmdCodeScopeDraft(draft.scopes, draft.cmdcode);
    if (err === "accounts_required") {
      return { provider: "cmdcode", messageKey: "hub.keys.cmdcodeScopeAccountsRequired" };
    }
    if (err === "plans_required") {
      return { provider: "cmdcode", messageKey: "hub.keys.cmdcodeScopePlansRequired" };
    }
  }
  if (availableProviderIds.has("codebuddy")) {
    const err = validateCodeBuddyScopeDraft(draft.scopes, draft.codebuddy);
    if (err === "accounts_required") {
      return { provider: "codebuddy", messageKey: "hub.keys.codebuddyScopeAccountsRequired" };
    }
    if (err === "plans_required") {
      return { provider: "codebuddy", messageKey: "hub.keys.codebuddyScopePlansRequired" };
    }
  }
  if (availableProviderIds.has("chatgpt")) {
    const err = validateChatGPTScopeDraft(draft.scopes, draft.chatgpt);
    if (err === "accounts_required") {
      return { provider: "chatgpt", messageKey: "hub.keys.chatgptScopeAccountsRequired" };
    }
    if (err === "plans_required") {
      return { provider: "chatgpt", messageKey: "hub.keys.chatgptScopePlansRequired" };
    }
  }
  return null;
}

export function ScopeSummaryBadges({
  row,
  cmdcodeAccountNameMap,
  codebuddyAccountNameMap,
  chatgptAccountNameMap,
  compressionComboNameMap,
}: {
  row: Pick<APIKeyView, "scopes" | "provider_scopes" | "compression">;
  cmdcodeAccountNameMap: ReadonlyMap<string, string>;
  codebuddyAccountNameMap: ReadonlyMap<string, string>;
  chatgptAccountNameMap: ReadonlyMap<string, string>;
  compressionComboNameMap?: ReadonlyMap<string, string>;
}) {
  const { t } = useI18n();
  const claudeSummary = summarizeClaudeScope(row);
  const cmdcodeSummary = summarizeCmdCodeScope(row);
  const codebuddySummary = summarizeCodeBuddyScope(row);
  const chatgptSummary = summarizeChatGPTScope(row);
  const compressionNorm = normalizeKeyCompressionOverride(row.compression);
  const compressionComboLabel =
    compressionNorm.mode === "combo"
      ? compressionComboNameMap?.get(compressionNorm.combo_id) || compressionNorm.combo_id
      : "";

  const singleCmdCodeLabel =
    cmdcodeSummary?.mode === "accounts" && cmdcodeSummary.singleAccountId
      ? cmdcodeAccountNameMap.get(cmdcodeSummary.singleAccountId) || cmdcodeSummary.singleAccountId
      : "";
  const singleCodeBuddyLabel =
    codebuddySummary?.mode === "accounts" && codebuddySummary.singleAccountId
      ? codebuddyAccountNameMap.get(codebuddySummary.singleAccountId) ||
        codebuddySummary.singleAccountId
      : "";
  const singleChatGPTLabel =
    chatgptSummary?.mode === "accounts" && chatgptSummary.singleAccountId
      ? chatgptAccountNameMap.get(chatgptSummary.singleAccountId) || chatgptSummary.singleAccountId
      : "";

  return (
    <div className="flex flex-wrap gap-1">
      {row.scopes.map((s) => (
        <Badge key={s} tone={s === "*" ? "accent" : "neutral"}>
          {s === "*" ? t("hub.keys.scopeAll") : s}
        </Badge>
      ))}
      {claudeSummary && (
        <span title={claudeSummary.title} className="inline-flex">
          <Badge tone="warn">
            {claudeSummary.mode === "accounts"
              ? claudeSummary.singleEmail
                ? `Claude: ${claudeSummary.singleEmail}`
                : t("hub.keys.claudeScopeBadgeAccounts", claudeSummary.count)
              : t("hub.keys.claudeScopeBadgePlans", claudeSummary.formattedPlans)}
          </Badge>
        </span>
      )}
      {cmdcodeSummary && (
        <span title={cmdcodeSummary.title} className="inline-flex">
          <Badge tone="warn">
            {cmdcodeSummary.mode === "accounts"
              ? singleCmdCodeLabel
                ? `CmdCode: ${singleCmdCodeLabel}`
                : t("hub.keys.cmdcodeScopeBadgeAccounts", cmdcodeSummary.count)
              : t("hub.keys.cmdcodeScopeBadgePlans", cmdcodeSummary.formattedPlans)}
          </Badge>
        </span>
      )}
      {codebuddySummary && (
        <span title={codebuddySummary.title} className="inline-flex">
          <Badge tone="warn">
            {codebuddySummary.mode === "accounts"
              ? singleCodeBuddyLabel
                ? `CodeBuddy: ${singleCodeBuddyLabel}`
                : t("hub.keys.codebuddyScopeBadgeAccounts", codebuddySummary.count)
              : t("hub.keys.codebuddyScopeBadgePlans", codebuddySummary.formattedPlans)}
          </Badge>
        </span>
      )}
      {chatgptSummary && (
        <span title={chatgptSummary.title} className="inline-flex">
          <Badge tone="warn">
            {chatgptSummary.mode === "accounts"
              ? singleChatGPTLabel
                ? `ChatGPT: ${singleChatGPTLabel}`
                : t("hub.keys.chatgptScopeBadgeAccounts", chatgptSummary.count)
              : t("hub.keys.chatgptScopeBadgePlans", chatgptSummary.formattedPlans)}
          </Badge>
        </span>
      )}
      {compressionNorm.mode !== "inherit" && (
        <Badge tone={compressionNorm.mode === "off" ? "neutral" : "accent"} dot={false}>
          {compressionNorm.mode === "off"
            ? t("hub.keys.compressionBadgeOff")
            : compressionNorm.mode === "safe"
              ? t("hub.keys.compressionBadgeSafe")
              : t("hub.keys.compressionBadgeCombo", compressionComboLabel)}
        </Badge>
      )}
    </div>
  );
}

export interface KeyScopesModalProps {
  open: boolean;
  title: string;
  subtitle?: string;
  confirmLabel: string;
  busy?: boolean;
  initialValue: KeyScopesDraftValue;
  providers: readonly ProviderSummary[];
  claudeAccounts: readonly ClaudeScopeAccountOption[];
  cmdcodeAccounts: readonly CmdCodeScopeAccountOption[];
  codebuddyAccounts: readonly CodeBuddyScopeAccountOption[];
  chatgptAccounts: readonly ChatGPTScopeAccountOption[];
  compressionCombos?: readonly CompressionCombo[];
  onClose: () => void;
  onConfirm: (next: KeyScopesDraftValue) => Promise<void> | void;
}

export function KeyScopesModal({
  open,
  title,
  subtitle,
  confirmLabel,
  busy = false,
  initialValue,
  providers,
  claudeAccounts,
  cmdcodeAccounts,
  codebuddyAccounts,
  chatgptAccounts,
  compressionCombos = [],
  onClose,
  onConfirm,
}: KeyScopesModalProps) {
  const { t } = useI18n();
  const { pushToast } = useToast();

  const [draft, setDraft] = useState<KeyScopesDraftValue>(() => cloneKeyScopesDraft(initialValue));
  const [activeProvider, setActiveProvider] = useState<AccountScopedProviderId>("claude");
  const [validationError, setValidationError] = useState("");

  const availableProviderIds = useMemo(
    () => new Set(providers.map((p) => p.id)),
    [providers],
  );
  const providerNameMap = useMemo(
    () => new Map(providers.map((p) => [p.id, p.name])),
    [providers],
  );
  const scopedProviders = useMemo(
    () => SCOPED_PROVIDER_ORDER.filter((id) => availableProviderIds.has(id)),
    [availableProviderIds],
  );

  useEffect(() => {
    if (!open) return;
    const cloned = cloneKeyScopesDraft(initialValue);
    setDraft(cloned);
    setValidationError("");
    const firstAllowed =
      scopedProviders.find((id) => allowsProvider(cloned.scopes, id)) ??
      scopedProviders[0] ??
      "claude";
    setActiveProvider(firstAllowed);
  }, [open, initialValue, scopedProviders]);

  const codebuddyScopeLabels = useMemo(
    () => ({
      title: t("hub.keys.codebuddyScope"),
      allLabel: t("hub.keys.codebuddyScopeAll"),
      accountsLabel: t("hub.keys.codebuddyScopeAccounts"),
      plansLabel: t("hub.keys.codebuddyScopePlans"),
      accountsHint: t("hub.keys.codebuddyScopeAccountsHint"),
      plansHint: t("hub.keys.codebuddyScopePlansHint"),
      searchPlaceholder: t("hub.keys.codebuddyScopeSearch"),
      noAccounts: t("hub.keys.codebuddyScopeNoAccounts"),
    }),
    [t],
  );

  const chatgptScopeLabels = useMemo(
    () => ({
      title: t("hub.keys.chatgptScope"),
      allLabel: t("hub.keys.chatgptScopeAll"),
      accountsLabel: t("hub.keys.chatgptScopeAccounts"),
      plansLabel: t("hub.keys.chatgptScopePlans"),
      accountsHint: t("hub.keys.chatgptScopeAccountsHint"),
      plansHint: t("hub.keys.chatgptScopePlansHint"),
      searchPlaceholder: t("hub.keys.chatgptScopeSearch"),
      noAccounts: t("hub.keys.chatgptScopeNoAccounts"),
    }),
    [t],
  );

  const isScopedProvider = (id: string): id is AccountScopedProviderId =>
    id === "claude" || id === "cmdcode" || id === "codebuddy" || id === "chatgpt";

  const handleToggleProvider = (target: string) => {
    setValidationError("");
    setDraft((prev) => {
      const nextScopes = toggleScopeList(prev.scopes, target);
      if (isScopedProvider(target) && allowsProvider(nextScopes, target)) {
        setActiveProvider(target);
      } else if (!allowsProvider(nextScopes, activeProvider)) {
        const fallback = scopedProviders.find((id) => allowsProvider(nextScopes, id));
        if (fallback) setActiveProvider(fallback);
      }
      return { ...prev, scopes: nextScopes };
    });
  };

  const handleConfirm = async () => {
    const err = validateKeyScopesDraft(draft, availableProviderIds);
    if (err) {
      const message = t(err.messageKey);
      setActiveProvider(err.provider);
      setValidationError(message);
      pushToast(message, "bad");
      return;
    }
    const compErr = validateKeyCompressionOverride(draft.compression);
    if (compErr) {
      const message = t(compErr);
      setValidationError(message);
      pushToast(message, "bad");
      return;
    }
    setValidationError("");
    await onConfirm(cloneKeyScopesDraft(draft));
  };

  const activeProviderName =
    providerNameMap.get(activeProvider) ?? DEFAULT_SCOPED_PROVIDER_NAMES[activeProvider];
  const activeProviderAllowed = allowsProvider(draft.scopes, activeProvider);
  const isWildcard = draft.scopes.includes("*");
  const normCompression = normalizeKeyCompressionOverride(draft.compression);
  const hasSelectedComboInList =
    normCompression.combo_id !== "" &&
    compressionCombos.some((c) => c.id === normCompression.combo_id);

  return (
    <Modal
      open={open}
      onClose={() => {
        if (!busy) onClose();
      }}
      title={title}
      subtitle={subtitle}
      maxWidth="max-w-5xl"
      footer={
        <>
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium disabled:opacity-50"
          >
            {t("common.cancel")}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => void handleConfirm()}
            className="btn-primary inline-flex h-8 items-center px-3.5 text-xs font-medium disabled:opacity-50"
          >
            {busy ? t("common.saving") : confirmLabel}
          </button>
        </>
      }
    >
      <div className="space-y-3">
        {validationError !== "" && (
          <div
            role="alert"
            className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]"
          >
            {validationError}
          </div>
        )}

        <div className="grid grid-cols-1 md:grid-cols-[320px_1fr] lg:grid-cols-[340px_1fr] gap-4 items-start">
          <div className="space-y-1.5">
            <span className="block text-xs font-medium text-[var(--text-2)]">
              {t("hub.keys.scopeProvidersCol")}
            </span>
            <div className="space-y-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3">
              <label className="flex w-full items-center gap-2.5 rounded-[var(--r-sm)] px-2 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  checked={isWildcard}
                  onChange={() => handleToggleProvider("*")}
                />
                <span className="min-w-0 flex-1">
                  {t("hub.keys.scopeAllLabel")}{" "}
                  <span className="font-mono text-[11px] font-normal text-[var(--text-3)]">(*)</span>
                </span>
              </label>

              {isWildcard && (
                <p className="px-2 pb-1 text-[11px] text-[var(--text-3)]">
                  {t("hub.keys.scopeAllActiveHint")}
                </p>
              )}

              <div className="max-h-[420px] overflow-y-auto border-t border-[var(--border-1)] pt-1.5 space-y-1">
                {providers.map((p) => {
                  const checked = !isWildcard && draft.scopes.includes(p.id);
                  const allowed = allowsProvider(draft.scopes, p.id);
                  const scopedSubMode = isScopedProvider(p.id) ? draft[p.id].mode : "all";
                  return (
                    <label
                      key={p.id}
                      className={`flex w-full items-center gap-2 rounded-[var(--r-sm)] px-2 py-1.5 text-xs text-[var(--text-1)] hover:bg-[var(--surface)] transition-colors cursor-pointer ${
                        isWildcard ? "opacity-70 hover:opacity-100" : ""
                      }`}
                    >
                      <input
                        type="checkbox"
                        className="u-checkbox shrink-0"
                        checked={checked}
                        onChange={() => handleToggleProvider(p.id)}
                      />
                      <span className="min-w-0 flex-1 truncate">
                        {p.name}{" "}
                        <span className="font-mono text-[11px] text-[var(--text-3)]">({p.id})</span>
                      </span>
                      {allowed && scopedSubMode !== "all" && (
                        <Badge tone="warn">{t("hub.keys.scopeRestrictedBadge")}</Badge>
                      )}
                    </label>
                  );
                })}
              </div>
            </div>
          </div>

          <div className="min-w-0 space-y-1.5">
            <span className="block text-xs font-medium text-[var(--text-2)]">
              {t("hub.keys.scopeAccountsCol")}
            </span>

            {scopedProviders.length === 0 ? (
              <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-4 text-center text-xs text-[var(--text-3)]">
                {t("hub.keys.scopeNoScopedProviders")}
              </div>
            ) : (
              <div className="space-y-2">
                <div
                  role="tablist"
                  aria-label={t("hub.keys.scopeAccountsCol")}
                  className="seg-track inline-flex w-full flex-wrap gap-1 rounded-[var(--r-md)] p-1"
                >
                  {scopedProviders.map((pid) => {
                    const selected = activeProvider === pid;
                    const allowed = allowsProvider(draft.scopes, pid);
                    const restricted = allowed && draft[pid].mode !== "all";
                    const label = providerNameMap.get(pid) ?? DEFAULT_SCOPED_PROVIDER_NAMES[pid];
                    return (
                      <button
                        key={pid}
                        type="button"
                        role="tab"
                        aria-selected={selected}
                        onClick={() => {
                          setValidationError("");
                          setActiveProvider(pid);
                        }}
                        className={`inline-flex h-7 items-center gap-1.5 rounded-[var(--r-sm)] px-2.5 text-xs transition-colors ${
                          selected ? "seg-tab-active font-semibold" : "seg-tab"
                        } ${!allowed ? "opacity-55" : ""}`}
                      >
                        {restricted && <StatusBar tone="warn" size="xs" />}
                        <span>{label}</span>
                      </button>
                    );
                  })}
                </div>

                {!activeProviderAllowed ? (
                  <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-4 text-center space-y-2.5">
                    <Shield className="mx-auto h-4 w-4 text-[var(--text-3)]" strokeWidth={1.75} />
                    <p className="text-xs text-[var(--text-2)]">
                      {t("hub.keys.scopeProviderDisabledHint", activeProviderName)}
                    </p>
                    <button
                      type="button"
                      onClick={() => handleToggleProvider(activeProvider)}
                      className="btn-soft-blue inline-flex h-7 items-center gap-1.5 px-2.5 text-xs font-medium"
                    >
                      {t("hub.keys.scopeEnableProvider", activeProviderName)}
                    </button>
                  </div>
                ) : (
                  <>
                    {activeProvider === "claude" && (
                      <ClaudeScopePicker
                        draft={draft.claude}
                        onChange={(next) => {
                          setValidationError("");
                          setDraft((prev) => ({ ...prev, claude: next }));
                        }}
                        accounts={claudeAccounts}
                      />
                    )}
                    {activeProvider === "cmdcode" && (
                      <CmdCodeScopePicker
                        draft={draft.cmdcode}
                        onChange={(next) => {
                          setValidationError("");
                          setDraft((prev) => ({ ...prev, cmdcode: next }));
                        }}
                        accounts={cmdcodeAccounts}
                      />
                    )}
                    {activeProvider === "codebuddy" && (
                      <ProviderAccountScopePicker
                        draft={draft.codebuddy}
                        onChange={(next) => {
                          setValidationError("");
                          setDraft((prev) => ({ ...prev, codebuddy: next }));
                        }}
                        accounts={codebuddyAccounts}
                        labels={codebuddyScopeLabels}
                        formatPlan={formatCodeBuddyPlan}
                        presetPlans={["intl", "cn"]}
                      />
                    )}
                    {activeProvider === "chatgpt" && (
                      <ProviderAccountScopePicker
                        draft={draft.chatgpt}
                        onChange={(next) => {
                          setValidationError("");
                          setDraft((prev) => ({ ...prev, chatgpt: next }));
                        }}
                        accounts={chatgptAccounts}
                        labels={chatgptScopeLabels}
                        formatPlan={formatChatGPTPlan}
                        presetPlans={["free", "plus", "pro", "team", "self_serve_business_prolite"]}
                      />
                    )}
                  </>
                )}
              </div>
            )}
          </div>
        </div>

        {/* Per-API-Key Context Compression Override */}
        <div className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 space-y-2">
          <div className="space-y-0.5">
            <span className="block text-xs font-medium text-[var(--text-1)]">
              {t("hub.keys.compression")}
            </span>
            <p className="text-[11px] text-[var(--text-3)]">{t("hub.keys.compressionHint")}</p>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <label className="space-y-1">
              <span className="block text-[11px] text-[var(--text-2)]">
                {t("hub.keys.compression")}
              </span>
              <select
                value={normCompression.mode}
                onChange={(e) => {
                  const nextMode = e.target.value as KeyCompressionMode;
                  setValidationError("");
                  setDraft((prev) => ({
                    ...prev,
                    compression:
                      nextMode === "combo"
                        ? {
                            mode: "combo",
                            combo_id:
                              normCompression.combo_id || compressionCombos[0]?.id || "",
                          }
                        : { mode: nextMode },
                  }));
                }}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="inherit">{t("hub.keys.compressionMode.inherit")}</option>
                <option value="off">{t("hub.keys.compressionMode.off")}</option>
                <option value="safe">{t("hub.keys.compressionMode.safe")}</option>
                <option value="combo">{t("hub.keys.compressionMode.combo")}</option>
              </select>
            </label>

            {normCompression.mode === "combo" && (
              <label className="space-y-1">
                <span className="block text-[11px] text-[var(--text-2)]">
                  {t("hub.keys.compressionCombo")}
                </span>
                <select
                  value={normCompression.combo_id}
                  onChange={(e) => {
                    setValidationError("");
                    setDraft((prev) => ({
                      ...prev,
                      compression: { mode: "combo", combo_id: e.target.value },
                    }));
                  }}
                  className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="">{t("hub.keys.compressionComboPlaceholder")}</option>
                  {!hasSelectedComboInList && normCompression.combo_id !== "" && (
                    <option value={normCompression.combo_id}>{normCompression.combo_id}</option>
                  )}
                  {compressionCombos.map((combo) => (
                    <option key={combo.id} value={combo.id}>
                      {combo.name} ({combo.id})
                    </option>
                  ))}
                </select>
              </label>
            )}
          </div>
        </div>
      </div>
    </Modal>
  );
}
