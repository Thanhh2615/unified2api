import { useEffect, useState } from "react";
import {
  CheckCircle2,
  ExternalLink,
  Eye,
  Globe,
  LifeBuoy,
  Play,
  RefreshCw,
  RotateCw,
  Save,
  ScrollText,
  Search,
  Trash2,
  Wifi,
} from "lucide-react";
import { Badge } from "../../../components/Badge";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import {
  formatNumber,
  formatPercent,
  formatProxyDisplay,
  formatShortDate,
  isMaskedProxyUrl,
  findUniqueProxyMatch,
} from "../../../lib/format";
import { formatIPv6CompatibilityWarning, formatProxyIntelCompact } from "../../../lib/proxyIntel";
import { formatClaudePlan } from "../../claude/helpers";
import type { ClaudeAccount } from "../../claude/types";
import type { GeminiCookieAccount, GeminiProxyItem } from "../../gemini/types";
import type { CodeBuddyAccount, CodeBuddyRegion } from "../../codebuddy/types";
import type { ChatGPTAccount } from "../../chatgpt/types";
import { isCodeBuddyRestrictedAccount, summarizeCodeBuddyQuota } from "../../codebuddy/helpers";
import { formatChatGPTPlanLabel } from "../../chatgpt/helpers";
import { formatCooldownCountdown, formatPortalHost, getFreeProviderMeta } from "./helpers";
import { useFreeKitI18n } from "./i18n";
import { formatClaudeQuotaWindow } from "./overviewMetrics";
import { freekitStatusTone, getFreeKitStatusKey, getProviderMark } from "./ProviderTabBar";
import type {
  FreeKitKeyPatch,
  FreeKitKeyTestResult,
  FreeKitKeyView,
  FreeMirrorProviderId,
  SharedProxyProfile,
} from "./types";

export interface UnifiedKeyItem {
  uid: string;
  providerId: FreeMirrorProviderId;
  id: string;
  name: string;
  masked: string;
  group: string;
  status: string;
  usageText: string;
  usageCritical?: boolean;
  proxyLabel?: string;
  resetLabel?: string;
  cooldownUntil?: string;
  cooldownSec?: number;
  freeKey?: FreeKitKeyView;
  claudeAccount?: ClaudeAccount;
  geminiAccount?: GeminiCookieAccount;
  codebuddyAccount?: CodeBuddyAccount;
  chatgptAccount?: ChatGPTAccount;
}

const GEMINI_AUTHUSER_SLOTS = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9] as const;

const decodeCharCodes = (codes: number[]) => String.fromCharCode(...codes);

const LEGACY_SYNC_NOTE = decodeCharCodes([0x7531, 0x6d4f, 0x89c8, 0x5668, 0x6269, 0x5c55, 0x540c, 0x6b65]);
const LEGACY_MIGRATED_NOTE = decodeCharCodes([0x4ece, 0x300c, 0x8bbe, 0x7f6e, 0x300d, 0x9875, 0x8fc1, 0x5165]);
const LEGACY_COOKIE_FILE_NOTE = `${decodeCharCodes([0x6765, 0x81ea])} --cookie-file`;

function normalizeGeminiNoteDisplay(note: string | undefined): string {
  const trimmed = (note ?? "").trim();
  if (trimmed === LEGACY_SYNC_NOTE) return "Synced via browser extension";
  if (trimmed === LEGACY_MIGRATED_NOTE) return "Migrated from Settings";
  if (trimmed === LEGACY_COOKIE_FILE_NOTE) return "Imported from --cookie-file";
  return note ?? "";
}

export interface GeminiAccountPatch {
  label?: string;
  note?: string;
  authuser?: number;
  proxy_id?: number;
  status?: string;
}

export function KeyDetailPane({
  item,
  proxies,
  geminiProxies = [],
  nowMs,
  busyAction,
  lastTestResult,
  onSavePatch,
  onSaveGemini,
  onCheckGemini,
  onRotateGemini,
  onRevealSecret,
  onTestKey,
  onClearCooldown,
  onDeleteKey,
  onRefreshClaude,
  onSaveClaudeProxy,
  onSaveCodeBuddy,
  onRefreshCodeBuddy,
  onRefreshQuotaCodeBuddy,
  onCheckinCodeBuddy,
  onAppealCodeBuddy,
  onSaveChatGPT,
  onRefreshChatGPT,
  onOpenDetectCloudflare,
  onJumpMirror,
  onJumpLogs,
  onJumpWorkspace,
}: {
  item: UnifiedKeyItem | null;
  proxies: readonly SharedProxyProfile[];
  geminiProxies?: readonly GeminiProxyItem[];
  nowMs: number;
  busyAction: string;
  lastTestResult?: FreeKitKeyTestResult;
  onSavePatch: (providerId: FreeMirrorProviderId, keyId: string, patch: FreeKitKeyPatch) => Promise<void>;
  onSaveGemini?: (id: number, patch: GeminiAccountPatch) => Promise<void>;
  onCheckGemini?: (acc: GeminiCookieAccount) => Promise<void>;
  onRotateGemini?: (acc: GeminiCookieAccount) => Promise<void>;
  onRevealSecret: (item: UnifiedKeyItem) => void;
  onTestKey: (item: UnifiedKeyItem) => Promise<void>;
  onClearCooldown: (item: UnifiedKeyItem) => Promise<void>;
  onDeleteKey: (item: UnifiedKeyItem) => void;
  onRefreshClaude: (email: string) => Promise<void>;
  onSaveClaudeProxy?: (email: string, proxyId: string) => Promise<void>;
  onSaveCodeBuddy?: (
    id: string,
    patch: { name?: string; region?: CodeBuddyRegion; enabled?: boolean; proxy?: string; proxyPoolId?: string },
  ) => Promise<void>;
  onRefreshCodeBuddy?: (id: string) => Promise<void>;
  onRefreshQuotaCodeBuddy?: (id: string) => Promise<void>;
  onCheckinCodeBuddy?: (id: string) => Promise<void>;
  onAppealCodeBuddy?: (acc: CodeBuddyAccount) => void;
  onSaveChatGPT?: (
    id: string,
    patch: { name?: string; proxy?: string; proxyPoolId?: string; enabled?: boolean },
  ) => Promise<void>;
  onRefreshChatGPT?: (id: string) => Promise<void>;
  onOpenDetectCloudflare: () => void;
  onJumpMirror: (providerId: FreeMirrorProviderId, email?: string) => void;
  onJumpLogs?: (providerId: FreeMirrorProviderId) => void;
  onJumpWorkspace?: (section: "codebuddy" | "chatgpt", tab?: string) => void;
}) {
  const { t, lang, locale } = useFreeKitI18n();
  const formatSharedProxyOption = (px: SharedProxyProfile): string => {
    const meta = formatProxyIntelCompact(px, lang);
    const trashTag = px.trashed ? (lang === "en" ? " [Trash]" : " [Thùng rác]") : "";
    return `${px.name} (${formatProxyDisplay(px.masked_url ?? px.url)})${meta ? ` · ${meta}` : ""}${trashTag}`;
  };
  const formatGeminiProxyOption = (px: GeminiProxyItem): string => {
    const meta = formatProxyIntelCompact(px.intel, lang);
    const trashTag = px.trashed ? (lang === "en" ? " [Trash]" : " [Thùng rác]") : "";
    return `${px.name} (${formatProxyDisplay(px.url)})${meta ? ` · ${meta}` : ""}${trashTag}`;
  };
  const [quotaGroup, setQuotaGroup] = useState("");
  const [accountId, setAccountId] = useState("");
  const [authType, setAuthType] = useState("bearer");
  const [email, setEmail] = useState("");
  const [proxyId, setProxyId] = useState("");
  const [weight, setWeight] = useState("1");
  const [note, setNote] = useState("");
  const [enabled, setEnabled] = useState(true);

  const [geminiLabel, setGeminiLabel] = useState("");
  const [geminiAuthuser, setGeminiAuthuser] = useState(0);
  const [geminiProxyId, setGeminiProxyId] = useState(0);
  const [geminiNote, setGeminiNote] = useState("");
  const [geminiEnabled, setGeminiEnabled] = useState(true);
  const [claudeProxyId, setClaudeProxyId] = useState("");
  const [cbName, setCbName] = useState("");
  const [cbRegion, setCbRegion] = useState<CodeBuddyRegion>("intl");
  const [cbProxy, setCbProxy] = useState("");
  const [cbProxyPoolId, setCbProxyPoolId] = useState("");
  const [cbEnabled, setCbEnabled] = useState(true);
  const [cgName, setCgName] = useState("");
  const [cgProxy, setCgProxy] = useState("");
  const [cgProxyPoolId, setCgProxyPoolId] = useState("");
  const [cgEnabled, setCgEnabled] = useState(true);

  useEffect(() => {
    if (!item?.freeKey) return;
    const k = item.freeKey;
    setQuotaGroup(k.quota_group ?? "");
    setAccountId(k.account_id ?? "");
    setAuthType(k.auth_type || "bearer");
    setEmail(k.email ?? "");
    setProxyId(k.proxy_id ?? "");
    setWeight(String(k.weight || 1));
    setNote(k.note ?? "");
    setEnabled(k.enabled);
  }, [item?.uid, item?.freeKey]);

  useEffect(() => {
    if (!item?.geminiAccount) return;
    const acc = item.geminiAccount;
    setGeminiLabel(acc.label);
    setGeminiAuthuser(acc.authuser ?? 0);
    setGeminiProxyId(acc.proxy_id ?? 0);
    setGeminiNote(normalizeGeminiNoteDisplay(acc.note));
    setGeminiEnabled(acc.status !== "disabled");
  }, [item?.uid, item?.geminiAccount]);

  useEffect(() => {
    if (!item?.claudeAccount) return;
    setClaudeProxyId(item.claudeAccount.proxy_id ?? "");
  }, [item?.uid, item?.claudeAccount]);

  useEffect(() => {
    if (item?.codebuddyAccount) {
      const proxyRaw = item.codebuddyAccount.proxy ?? "";
      const matched = findUniqueProxyMatch(proxyRaw, proxies)?.id ?? "";
      setCbName(item.codebuddyAccount.name);
      setCbRegion(item.codebuddyAccount.region);
      setCbProxy(proxyRaw);
      setCbProxyPoolId(matched);
      setCbEnabled(item.codebuddyAccount.enabled);
    }
    if (item?.chatgptAccount) {
      const proxyRaw = item.chatgptAccount.proxy ?? "";
      const matched = findUniqueProxyMatch(proxyRaw, proxies)?.id ?? "";
      setCgName(item.chatgptAccount.name);
      setCgProxy(proxyRaw);
      setCgProxyPoolId(matched);
      setCgEnabled(item.chatgptAccount.enabled);
    }
  }, [item?.uid, item?.codebuddyAccount, item?.chatgptAccount, proxies]);

  if (!item) {
    return (
      <div className="panel-surface flex-1 min-h-[240px] flex items-center justify-center p-8 text-xs text-[var(--text-3)]">
        {t("freekit.keys.selectHint")}
      </div>
    );
  }

  const meta = getFreeProviderMeta(item.providerId);
  const portalHost = formatPortalHost(meta.portalUrl);
  const Mark = getProviderMark(item.providerId);

  if (item.providerId === "claude" && item.claudeAccount) {
    const acc = item.claudeAccount;
    const win5h = acc.usage?.windows?.["5h"];
    const win7d = acc.usage?.windows?.["7d"];
    const q5h = formatClaudeQuotaWindow(win5h, nowMs);
    const q7d = formatClaudeQuotaWindow(win7d, nowMs);
    return (
      <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-3">
          <div className="flex min-w-0 items-center gap-2">
            <Mark className="h-4 w-4 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
            <h2 className="truncate text-sm font-medium text-[var(--text-1)] font-mono">
              {acc.email}
            </h2>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <Badge tone="neutral">{formatClaudePlan(acc.subscription_plan)}</Badge>
            <Badge tone={freekitStatusTone(acc.status || "unknown")}>
              {t(`claude.accounts.status.${acc.status || "unknown"}`)}
            </Badge>
            {(q5h.isCapped || q7d.isCapped) && (
              <Badge tone="bad">{t("freekit.status.capped")}</Badge>
            )}
          </div>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
          <div className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-1.5 text-xs">
            <div className="flex min-w-0 items-center gap-2">
              <span className="shrink-0 text-[11px] font-medium text-[var(--text-3)]">
                {t("freekit.keys.orgIdLabel")}
              </span>
              <span
                className="font-mono text-[11.5px] text-[var(--text-2)] truncate"
                title={acc.org_uuid || "Claude.ai Session"}
              >
                {acc.org_uuid || "Claude.ai Session"}
              </span>
            </div>
            <span
              className={`shrink-0 text-[11.5px] font-medium ${
                acc.has_session === false ? "text-[var(--bad)]" : "text-[var(--ok)]"
              }`}
            >
              {acc.has_session === false
                ? t("claude.accounts.sessionMissing")
                : t("claude.accounts.sessionOk")}
            </span>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            {[
              { key: "5h", win: win5h, formatted: q5h },
              { key: "7d", win: win7d, formatted: q7d },
            ].map(({ key, win, formatted }) => {
              const pctToneClass =
                formatted.tone === "bad"
                  ? "text-[var(--bad)]"
                  : formatted.tone === "warn"
                    ? "text-[var(--warn)]"
                    : formatted.tone === "pending"
                      ? "text-[var(--text-3)]"
                      : "text-[var(--text-1)]";
              const pctTitle =
                formatted.overagePercent > 0 && formatted.rawUtilization !== null
                  ? `${formatPercent(formatted.rawUtilization)} (+${formatted.overagePercent}%)`
                  : formatted.isResetPending && formatted.rawUtilization !== null
                    ? formatPercent(formatted.rawUtilization)
                    : undefined;
              return (
                <div
                  key={key}
                  className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2 space-y-1.5"
                >
                  <div className="flex items-baseline justify-between gap-2 tabular-nums">
                    <span className="text-[11px] font-medium text-[var(--text-3)]">{key}</span>
                    <span
                      className={`font-mono text-xs font-semibold ${pctToneClass}`}
                      title={pctTitle}
                    >
                      {formatted.displayUtilization !== null
                        ? formatPercent(formatted.displayUtilization)
                        : "—"}
                    </span>
                  </div>
                  <SegmentedMeter
                    value={formatted.barRatio}
                    max={1}
                    segments={8}
                    tone={formatted.tone}
                    size="xs"
                    ariaLabel={key}
                  />
                  <div className="font-mono text-[10.5px] text-[var(--text-3)] tabular-nums truncate">
                    {win?.resets_at
                      ? t("freekit.keys.quotaResetAt", formatShortDate(win.resets_at, locale))
                      : "—"}
                  </div>
                </div>
              );
            })}
          </div>

          <label className="block space-y-1">
            <span className="block text-xs text-[var(--text-2)]">{t("freekit.keys.detail.proxy")}</span>
            <select
              value={claudeProxyId}
              onChange={(e) => setClaudeProxyId(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              <option value="">{t("freekit.keys.claudeProxyDefault")}</option>
              {proxies
                .filter((px) => !px.trashed || claudeProxyId === px.id)
                .map((px) => (
                  <option key={px.id} value={px.id}>
                    {formatSharedProxyOption(px)}
                  </option>
                ))}
            </select>
          </label>

          <p className="text-xs text-[var(--text-3)]">{t("freekit.keys.claudeActionsNote")}</p>

          <div className="flex flex-wrap items-center gap-2 border-t border-[var(--border-1)] pt-3">
            {onSaveClaudeProxy && (
              <button
                type="button"
                disabled={claudeProxyId === (acc.proxy_id ?? "") || busyAction !== ""}
                onClick={() => void onSaveClaudeProxy(acc.email, claudeProxyId)}
                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{busyAction === "save" ? t("freekit.common.saving") : t("freekit.common.save")}</span>
              </button>
            )}
            <button
              type="button"
              disabled={busyAction !== ""}
              onClick={() => void onRefreshClaude(acc.email)}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${busyAction === "refresh" ? "animate-spin" : ""}`}
                strokeWidth={1.5}
              />
              <span>{t("freekit.keys.claudeRefresh")}</span>
            </button>
            <button
              type="button"
              onClick={() => onJumpMirror("claude", acc.email)}
              className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Globe className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.overview.jumpMirror")}</span>
            </button>
            <a
              href={meta.portalUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{portalHost}</span>
            </a>
            <button
              type="button"
              disabled={busyAction !== ""}
              onClick={() => onDeleteKey(item)}
              className="btn-danger ml-auto inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.delete")}</span>
            </button>
          </div>
        </div>
      </section>
    );
  }

  if (item.providerId === "codebuddy" && item.codebuddyAccount) {
    const acc = item.codebuddyAccount;
    const quota = summarizeCodeBuddyQuota(acc.quota);
    const currentCbPoolId = findUniqueProxyMatch(acc.proxy ?? "", proxies)?.id ?? "";
    const dirty =
      cbName !== acc.name ||
      cbRegion !== acc.region ||
      cbEnabled !== acc.enabled ||
      cbProxyPoolId !== currentCbPoolId ||
      cbProxy !== (acc.proxy ?? "");

    const handleSaveCodeBuddyClick = () => {
      if (!onSaveCodeBuddy) return;
      const patch: {
        name?: string;
        region?: CodeBuddyRegion;
        enabled?: boolean;
        proxy?: string;
        proxyPoolId?: string;
      } = {
        name: cbName,
        region: cbRegion,
        ...(cbEnabled !== acc.enabled ? { enabled: cbEnabled } : {}),
      };
      if (cbProxyPoolId !== currentCbPoolId) {
        if (cbProxyPoolId) {
          patch.proxyPoolId = cbProxyPoolId;
        } else if (!cbProxy.trim()) {
          patch.proxyPoolId = "__unassign__";
        } else if (!(isMaskedProxyUrl(cbProxy) && cbProxy.trim() === (acc.proxy ?? "").trim())) {
          patch.proxy = cbProxy.trim();
        }
      } else if (cbProxy !== (acc.proxy ?? "")) {
        if (!(isMaskedProxyUrl(cbProxy) && cbProxy.trim() === (acc.proxy ?? "").trim())) {
          patch.proxy = cbProxy.trim();
        }
      }
      void onSaveCodeBuddy(acc.id, patch);
    };

    return (
      <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-3">
          <div className="flex min-w-0 items-center gap-2">
            <Mark className="h-4 w-4 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
            <h2 className="truncate text-sm font-medium text-[var(--text-1)] font-mono">
              {acc.name || acc.email || acc.id}
            </h2>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <Badge tone="neutral">{acc.region === "cn" ? "CN" : "INTL"}</Badge>
            <Badge tone={freekitStatusTone(item.status)}>{t(getFreeKitStatusKey(item.status))}</Badge>
          </div>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3 text-xs">
          <dl className="grid grid-cols-3 gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">{t("freekit.keys.detail.authType")}</dt>
              <dd className="font-mono text-[var(--text-1)] truncate">{acc.auth_kind}</dd>
            </div>
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">{t("common.requests")}</dt>
              <dd className="font-mono font-medium tabular-nums text-[var(--text-1)]">
                {formatNumber(acc.total_requests, locale)}
              </dd>
            </div>
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">{t("freekit.keys.detail.proxy")}</dt>
              <dd className="truncate font-mono text-[var(--text-2)]">
                {acc.proxy ? formatProxyDisplay(acc.proxy) : t("freekit.keys.detail.proxyDirect")}
              </dd>
            </div>
          </dl>

          {quota.hasData && (
            <div className="panel-subtle p-3 space-y-1.5">
              <div className="flex items-center justify-between text-[11px] font-mono tabular-nums">
                <span className="text-[var(--text-2)]">{t("codebuddy.accounts.quotaSection")}</span>
                <span className="text-[var(--text-1)]">
                  {quota.total > 0
                    ? `${formatNumber(quota.remaining, locale)} / ${formatNumber(quota.total, locale)}`
                    : `${quota.pct}%`}
                </span>
              </div>
              <SegmentedMeter value={quota.pct} max={100} segments={10} tone={quota.meterTone} size="sm" />
            </div>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <label className="space-y-1">
              <span className="text-[11px] text-[var(--text-2)]">{t("codebuddy.accounts.fieldName")}</span>
              <input
                type="text"
                value={cbName}
                onChange={(e) => setCbName(e.target.value)}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </label>
            <label className="space-y-1">
              <span className="text-[11px] text-[var(--text-2)]">{t("codebuddy.accounts.fieldRegion")}</span>
              <select
                value={cbRegion}
                onChange={(e) => setCbRegion(e.target.value === "cn" ? "cn" : "intl")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="intl">INTL</option>
                <option value="cn">CN</option>
              </select>
            </label>
          </div>

          <div className="space-y-1">
            <span className="text-[11px] text-[var(--text-2)]">{t("freekit.keys.detail.proxy")}</span>
            {proxies.length > 0 && (
              <select
                value={cbProxyPoolId}
                onChange={(e) => {
                  const nextId = e.target.value;
                  setCbProxyPoolId(nextId);
                  if (!nextId) {
                    setCbProxy("");
                  }
                }}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="">{t("freekit.keys.codebuddyProxyDefault")}</option>
                {proxies
                  .filter((px) => !px.trashed || cbProxyPoolId === px.id)
                  .map((px) => (
                    <option key={px.id} value={px.id}>
                      {formatSharedProxyOption(px)}
                    </option>
                  ))}
              </select>
            )}
            {(() => {
              const picked = proxies.find((px) => px.id === cbProxyPoolId);
              if (!picked || (picked.ip_version ?? "").toLowerCase() !== "ipv6") return null;
              return (
                <div className="rounded-[var(--r-sm)] border border-[var(--warn-border)] bg-[var(--warn-bg)] px-2.5 py-1.5 text-[11px] text-[var(--warn)]">
                  {formatIPv6CompatibilityWarning(lang)}
                </div>
              );
            })()}
            <input
              type="text"
              value={cbProxyPoolId ? "" : cbProxy}
              disabled={Boolean(cbProxyPoolId)}
              onChange={(e) => {
                setCbProxyPoolId("");
                setCbProxy(e.target.value);
              }}
              placeholder={cbProxyPoolId ? t("codebuddy.accounts.proxySharedHint") : t("freekit.keys.codebuddyProxyDefault")}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)] disabled:opacity-60"
            />
          </div>

          <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
            <input
              type="checkbox"
              className="u-checkbox"
              checked={cbEnabled}
              onChange={(e) => setCbEnabled(e.target.checked)}
            />
            <span>{t("freekit.keys.detail.enabled")}</span>
          </label>

          {lastTestResult && (
            <div
              className={`rounded-[var(--r-md)] border px-2.5 py-2 font-mono text-[11px] break-all ${
                lastTestResult.ok
                  ? "border-[var(--ok-border)] bg-[var(--ok-bg)] text-[var(--ok)]"
                  : "border-[var(--bad-border)] bg-[var(--bad-bg)] text-[var(--bad)]"
              }`}
            >
              {lastTestResult.ok
                ? lastTestResult.status !== undefined
                  ? t("freekit.keys.detail.testOk", lastTestResult.status, lastTestResult.latency_ms)
                  : t("freekit.keys.detail.updated")
                : t("freekit.keys.detail.testFail", lastTestResult.error || t("status.error"))}
            </div>
          )}

          {acc.last_error && (
            <div className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-2.5 py-2 space-y-1.5 text-[var(--bad)]">
              {onAppealCodeBuddy && isCodeBuddyRestrictedAccount(acc) && (
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] font-semibold">{t("codebuddy.accounts.status.restricted")}</span>
                  <button
                    type="button"
                    onClick={() => onAppealCodeBuddy(acc)}
                    className="inline-flex h-6 items-center gap-1 rounded-[var(--r-sm)] border border-[var(--bad)]/40 bg-[var(--surface)] px-2 text-[11px] font-semibold text-[var(--bad)] hover:bg-[var(--bad)]/10 transition-colors"
                  >
                    <LifeBuoy className="h-3 w-3" strokeWidth={1.75} />
                    <span>{t("codebuddy.accounts.actionAppeal")}</span>
                  </button>
                </div>
              )}
              <div className="font-mono text-[11px] break-all">{acc.last_error}</div>
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2 pt-3 border-t border-[var(--border-1)]">
            {onSaveCodeBuddy && (
              <button
                type="button"
                disabled={!dirty || busyAction !== ""}
                onClick={handleSaveCodeBuddyClick}
                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.common.save")}</span>
              </button>
            )}
            <button
              type="button"
              disabled={busyAction !== ""}
              onClick={() => void onTestKey(item)}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <CheckCircle2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.test")}</span>
            </button>
            {onCheckinCodeBuddy && (
              <button
                type="button"
                disabled={busyAction !== ""}
                onClick={() => void onCheckinCodeBuddy(acc.id)}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <span>{t("freekit.keys.codebuddyCheckin")}</span>
              </button>
            )}
            {onAppealCodeBuddy && (
              <button
                type="button"
                disabled={busyAction !== ""}
                onClick={() => onAppealCodeBuddy(acc)}
                className={`inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50 ${
                  isCodeBuddyRestrictedAccount(acc) ? "btn-danger" : "btn-secondary"
                }`}
              >
                <LifeBuoy className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("codebuddy.accounts.actionAppeal")}</span>
              </button>
            )}
            {onRefreshQuotaCodeBuddy && (
              <button
                type="button"
                disabled={busyAction !== ""}
                onClick={() => void onRefreshQuotaCodeBuddy(acc.id)}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <RefreshCw className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.keys.codebuddyRefreshQuota")}</span>
              </button>
            )}
            {acc.has_refresh_token && onRefreshCodeBuddy && (
              <button
                type="button"
                disabled={busyAction !== ""}
                onClick={() => void onRefreshCodeBuddy(acc.id)}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <RotateCw className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("codebuddy.accounts.actionRefresh")}</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => onRevealSecret(item)}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Eye className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.reveal")}</span>
            </button>
            <button
              type="button"
              onClick={() => onJumpMirror("codebuddy", acc.email || acc.name)}
              className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Play className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.overview.jumpPlayground")}</span>
            </button>
            {onJumpWorkspace && (
              <button
                type="button"
                onClick={() => onJumpWorkspace("codebuddy", "accounts")}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
              >
                <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.keys.codebuddyOpenWorkspace")}</span>
              </button>
            )}
            <button
              type="button"
              disabled={busyAction !== ""}
              onClick={() => onDeleteKey(item)}
              className="btn-danger ml-auto inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.delete")}</span>
            </button>
          </div>
        </div>
      </section>
    );
  }

  if (item.providerId === "chatgpt" && item.chatgptAccount) {
    const acc = item.chatgptAccount;
    const currentCgPoolId = findUniqueProxyMatch(acc.proxy ?? "", proxies)?.id ?? "";
    const dirty =
      cgName !== acc.name ||
      cgEnabled !== acc.enabled ||
      cgProxyPoolId !== currentCgPoolId ||
      cgProxy !== (acc.proxy ?? "");

    const handleSaveChatGPTClick = () => {
      if (!onSaveChatGPT) return;
      const patch: {
        name?: string;
        proxy?: string;
        proxyPoolId?: string;
        enabled?: boolean;
      } = {
        name: cgName,
        ...(cgEnabled !== acc.enabled ? { enabled: cgEnabled } : {}),
      };
      if (cgProxyPoolId !== currentCgPoolId) {
        if (cgProxyPoolId) {
          patch.proxyPoolId = cgProxyPoolId;
        } else if (!cgProxy.trim()) {
          patch.proxyPoolId = "__unassign__";
        } else if (!(isMaskedProxyUrl(cgProxy) && cgProxy.trim() === (acc.proxy ?? "").trim())) {
          patch.proxy = cgProxy.trim();
        }
      } else if (cgProxy !== (acc.proxy ?? "")) {
        if (!(isMaskedProxyUrl(cgProxy) && cgProxy.trim() === (acc.proxy ?? "").trim())) {
          patch.proxy = cgProxy.trim();
        }
      }
      void onSaveChatGPT(acc.id, patch);
    };

    return (
      <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-3">
          <div className="flex min-w-0 items-center gap-2">
            <Mark className="h-4 w-4 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
            <h2 className="truncate text-sm font-medium text-[var(--text-1)] font-mono">
              {acc.email || acc.name || acc.id}
            </h2>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <Badge tone="accent">{formatChatGPTPlanLabel(acc.plan)}</Badge>
            <Badge tone={freekitStatusTone(item.status)}>{t(getFreeKitStatusKey(item.status))}</Badge>
          </div>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3 text-xs">
          <dl className="grid grid-cols-3 gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">{t("common.requests")}</dt>
              <dd className="font-mono font-medium tabular-nums text-[var(--text-1)]">
                {formatNumber(acc.total_requests, locale)}
              </dd>
            </div>
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">{t("freekit.keys.detail.token")}</dt>
              <dd className="truncate font-mono text-[var(--text-2)]">{acc.token_masked}</dd>
            </div>
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">{t("freekit.keys.detail.proxy")}</dt>
              <dd className="truncate font-mono text-[var(--text-2)]">
                {acc.proxy ? formatProxyDisplay(acc.proxy) : t("freekit.keys.detail.proxyDirect")}
              </dd>
            </div>
          </dl>

          <div className="space-y-2.5">
            <label className="block space-y-1">
              <span className="text-[11px] text-[var(--text-2)]">{t("chatgpt.accounts.fieldName")}</span>
              <input
                type="text"
                value={cgName}
                onChange={(e) => setCgName(e.target.value)}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </label>

            <div className="space-y-1">
              <span className="text-[11px] text-[var(--text-2)]">{t("freekit.keys.detail.proxy")}</span>
              {proxies.length > 0 && (
                <select
                  value={cgProxyPoolId}
                  onChange={(e) => {
                    const nextId = e.target.value;
                    setCgProxyPoolId(nextId);
                    if (!nextId) {
                      setCgProxy("");
                    }
                  }}
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="">{t("freekit.keys.chatgptProxyDefault")}</option>
                  {proxies
                    .filter((px) => !px.trashed || cgProxyPoolId === px.id)
                    .map((px) => (
                      <option key={px.id} value={px.id}>
                        {formatSharedProxyOption(px)}
                      </option>
                    ))}
                </select>
              )}
              <input
                type="text"
                value={cgProxyPoolId ? "" : cgProxy}
                disabled={Boolean(cgProxyPoolId)}
                onChange={(e) => {
                  setCgProxyPoolId("");
                  setCgProxy(e.target.value);
                }}
                placeholder={cgProxyPoolId ? t("chatgpt.accounts.proxySharedHint") : t("freekit.keys.chatgptProxyDefault")}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)] disabled:opacity-60"
              />
            </div>
          </div>

          <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
            <input
              type="checkbox"
              className="u-checkbox"
              checked={cgEnabled}
              onChange={(e) => setCgEnabled(e.target.checked)}
            />
            <span>{t("freekit.keys.detail.enabled")}</span>
          </label>

          {lastTestResult && (
            <div
              className={`rounded-[var(--r-md)] border px-2.5 py-2 font-mono text-[11px] break-all ${
                lastTestResult.ok
                  ? "border-[var(--ok-border)] bg-[var(--ok-bg)] text-[var(--ok)]"
                  : "border-[var(--bad-border)] bg-[var(--bad-bg)] text-[var(--bad)]"
              }`}
            >
              {lastTestResult.ok
                ? lastTestResult.status !== undefined
                  ? t("freekit.keys.detail.testOk", lastTestResult.status, lastTestResult.latency_ms)
                  : t("freekit.keys.detail.updated")
                : t("freekit.keys.detail.testFail", lastTestResult.error || t("status.error"))}
            </div>
          )}

          {acc.last_error && (
            <div className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-2.5 py-2 font-mono text-[11px] text-[var(--bad)] break-all">
              {acc.last_error}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2 pt-3 border-t border-[var(--border-1)]">
            {onSaveChatGPT && (
              <button
                type="button"
                disabled={!dirty || busyAction !== ""}
                onClick={handleSaveChatGPTClick}
                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.common.save")}</span>
              </button>
            )}
            <button
              type="button"
              disabled={busyAction !== ""}
              onClick={() => void onTestKey(item)}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <CheckCircle2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.test")}</span>
            </button>
            {acc.has_refresh_token && onRefreshChatGPT && (
              <button
                type="button"
                disabled={busyAction !== ""}
                onClick={() => void onRefreshChatGPT(acc.id)}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <RotateCw className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("chatgpt.accounts.refresh")}</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => onRevealSecret(item)}
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Eye className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.reveal")}</span>
            </button>
            <button
              type="button"
              onClick={() => onJumpMirror("chatgpt", acc.email || acc.name)}
              className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Play className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.overview.jumpPlayground")}</span>
            </button>
            {onJumpWorkspace && (
              <button
                type="button"
                onClick={() => onJumpWorkspace("chatgpt", "accounts")}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
              >
                <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("freekit.keys.chatgptOpenWorkspace")}</span>
              </button>
            )}
            <button
              type="button"
              disabled={busyAction !== ""}
              onClick={() => onDeleteKey(item)}
              className="btn-danger ml-auto inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.delete")}</span>
            </button>
          </div>
        </div>
      </section>
    );
  }

  if (item.providerId === "gemini" && item.geminiAccount) {
    const acc = item.geminiAccount;
    const isDisabled = acc.status === "disabled";
    const headerTone = isDisabled ? "disabled" : acc.health === "ok" ? "ok" : acc.health === "dead" ? "error" : "unknown";
    const normalizedNote = normalizeGeminiNoteDisplay(acc.note);
    const geminiDirty =
      geminiLabel.trim() !== acc.label ||
      geminiAuthuser !== (acc.authuser ?? 0) ||
      geminiProxyId !== (acc.proxy_id ?? 0) ||
      geminiNote !== normalizedNote ||
      geminiEnabled !== !isDisabled;

    const handleSaveGeminiClick = () => {
      if (!onSaveGemini) return;
      void onSaveGemini(acc.id, {
        label: geminiLabel.trim() || acc.label,
        authuser: geminiAuthuser,
        proxy_id: geminiProxyId,
        note: geminiNote.trim(),
        status: geminiEnabled ? "enabled" : "disabled",
      });
    };

    return (
      <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-3">
          <div className="flex min-w-0 items-center gap-2">
            <Mark className="h-4 w-4 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
            <h2 className="truncate text-sm font-medium text-[var(--text-1)] font-mono">{acc.label}</h2>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
              /u/{acc.authuser ?? 0}/
            </span>
            <Badge tone={freekitStatusTone(headerTone)}>{t(getFreeKitStatusKey(headerTone))}</Badge>
          </div>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3 text-xs">
          <dl className="grid grid-cols-4 gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">Cookies</dt>
              <dd className="font-mono font-medium tabular-nums text-[var(--text-1)]">{acc.cookie_count}</dd>
            </div>
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">SAPISID</dt>
              <dd className="truncate font-mono text-[var(--text-2)]">{acc.sapisid_tail ? `…${acc.sapisid_tail}` : "—"}</dd>
            </div>
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">Health</dt>
              <dd className="font-mono text-[var(--text-1)]">{acc.health || "—"}</dd>
            </div>
            <div className="space-y-0.5 min-w-0">
              <dt className="text-[11px] text-[var(--text-3)]">Fail count</dt>
              <dd className="font-mono tabular-nums text-[var(--text-1)]">{acc.fail_count}</dd>
            </div>
          </dl>

          {acc.last_error ? (
            <p className="break-words rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 text-[var(--bad)]">
              {acc.last_error}
            </p>
          ) : null}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <label className="block space-y-1">
              <span className="block text-xs text-[var(--text-2)]">{t("gemini.accounts.labelField")}</span>
              <input
                type="text"
                value={geminiLabel}
                onChange={(e) => setGeminiLabel(e.target.value)}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </label>

            <label className="block space-y-1">
              <span className="block text-xs text-[var(--text-2)]">{t("gemini.accounts.slotField")}</span>
              <select
                value={geminiAuthuser}
                onChange={(e) => setGeminiAuthuser(Number(e.target.value))}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                {GEMINI_AUTHUSER_SLOTS.map((slot) => (
                  <option key={slot} value={slot}>
                    /u/{slot}/
                  </option>
                ))}
              </select>
            </label>

            <label className="block space-y-1">
              <span className="block text-xs text-[var(--text-2)]">{t("freekit.keys.detail.proxy")}</span>
              <select
                value={geminiProxyId}
                onChange={(e) => setGeminiProxyId(Number(e.target.value))}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value={0}>{t("freekit.keys.detail.proxyDirect")}</option>
                {geminiProxies
                  .filter((px) => !px.trashed || geminiProxyId === px.id)
                  .map((px) => (
                    <option key={px.id} value={px.id}>
                      {formatGeminiProxyOption(px)}
                    </option>
                  ))}
              </select>
            </label>

            <label className="block space-y-1">
              <span className="block text-xs text-[var(--text-2)]">{t("freekit.keys.detail.note")}</span>
              <input
                type="text"
                value={geminiNote}
                onChange={(e) => setGeminiNote(e.target.value)}
                className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </label>
          </div>

          <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
            <input
              type="checkbox"
              className="u-checkbox"
              checked={geminiEnabled}
              onChange={(e) => setGeminiEnabled(e.target.checked)}
            />
            <span>{t("freekit.keys.detail.enabled")}</span>
          </label>

          <p className="text-[var(--text-3)]">{t("freekit.keys.quotaNote.gemini")}</p>

          <div className="flex flex-wrap items-center gap-2 border-t border-[var(--border-1)] pt-3">
            {onSaveGemini && (
              <button
                type="button"
                disabled={!geminiDirty || busyAction !== ""}
                onClick={handleSaveGeminiClick}
                className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{busyAction === "save" ? t("freekit.common.saving") : t("freekit.common.save")}</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => onJumpMirror("gemini")}
              className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <Play className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.overview.jumpPlayground")}</span>
            </button>
            <a
              href={meta.portalUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
            >
              <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{portalHost}</span>
            </a>
            {onCheckGemini && (
              <button
                type="button"
                disabled={busyAction !== ""}
                onClick={() => void onCheckGemini(acc)}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <CheckCircle2 className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{busyAction === "gemini-check" ? t("freekit.keys.detail.testing") : t("freekit.keys.detail.test")}</span>
              </button>
            )}
            {onRotateGemini && (
              <button
                type="button"
                disabled={busyAction !== ""}
                onClick={() => void onRotateGemini(acc)}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
              >
                <RotateCw
                  className={`h-3.5 w-3.5 ${busyAction === "gemini-rotate" ? "animate-spin" : ""}`}
                  strokeWidth={1.5}
                />
                <span>{t("gemini.accounts.rotate")}</span>
              </button>
            )}
            {onJumpLogs && (
              <button
                type="button"
                onClick={() => onJumpLogs("gemini")}
                className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
              >
                <ScrollText className="h-3.5 w-3.5" strokeWidth={1.5} />
                <span>{t("gemini.nav.logs")}</span>
              </button>
            )}
            <button
              type="button"
              disabled={busyAction !== ""}
              onClick={() => onDeleteKey(item)}
              className="btn-danger ml-auto inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
            >
              <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
              <span>{t("freekit.keys.detail.delete")}</span>
            </button>
          </div>
        </div>
      </section>
    );
  }

  const fk = item.freeKey;
  if (!fk) return null;

  const isCloudflare = item.providerId === "cloudflare";
  const cdText = formatCooldownCountdown(fk.cooldown_until ?? fk.cooldown_remaining_sec, nowMs);
  const parsedWeight = Number(weight);
  const hasChanges =
    quotaGroup !== (fk.quota_group ?? "") ||
    accountId !== (fk.account_id ?? "") ||
    authType !== (fk.auth_type || "bearer") ||
    email !== (fk.email ?? "") ||
    proxyId !== (fk.proxy_id ?? "") ||
    (Number.isFinite(parsedWeight) ? parsedWeight : 1) !== (fk.weight || 1) ||
    note !== (fk.note ?? "") ||
    enabled !== fk.enabled;

  const handleSave = () => {
    const w = Number.isFinite(parsedWeight) && parsedWeight >= 1 ? Math.round(parsedWeight) : 1;
    void onSavePatch(item.providerId, fk.id, {
      quota_group: quotaGroup.trim(),
      ...(isCloudflare ? { account_id: accountId.trim(), auth_type: authType, email: email.trim() } : {}),
      proxy_id: proxyId,
      weight: w,
      note: note.trim(),
      enabled,
    });
  };

  return (
    <section className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
      <div className="shrink-0 flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-4 py-3">
        <div className="flex min-w-0 items-center gap-2">
          <Mark className="h-4 w-4 shrink-0 text-[var(--text-2)]" strokeWidth={1.5} />
          <h2 className="truncate text-sm font-medium text-[var(--text-1)]">{fk.name}</h2>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {cdText !== "—" && (
            <Badge tone="warn" className="font-mono tabular-nums">
              {cdText}
            </Badge>
          )}
          <Badge tone={freekitStatusTone(fk.status)}>
            {t(getFreeKitStatusKey(fk.status))}
          </Badge>
        </div>
      </div>

      <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
        <div className="flex items-center justify-between gap-2 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
          <span className="font-mono text-xs text-[var(--text-1)] truncate">{fk.masked_key}</span>
          <button
            type="button"
            onClick={() => onRevealSecret(item)}
            className="inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[var(--r-sm)] px-2 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface)] hover:text-[var(--text-1)]"
          >
            <Eye className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.keys.detail.reveal")}</span>
          </button>
        </div>

        {lastTestResult && (
          <div
            role="status"
            className={`rounded-[var(--r-md)] border px-3 py-2 text-xs ${
              lastTestResult.ok
                ? "border-[var(--ok-border)] bg-[var(--ok-bg)] text-[var(--ok)]"
                : "border-[var(--bad-border)] bg-[var(--bad-bg)] text-[var(--bad)]"
            }`}
          >
            {lastTestResult.ok
              ? t(
                  "freekit.keys.detail.testOk",
                  lastTestResult.status ?? 200,
                  formatNumber(lastTestResult.latency_ms, locale),
                )
              : t(
                  "freekit.keys.detail.testFail",
                  lastTestResult.error || `HTTP ${lastTestResult.status ?? 0}`,
                )}
          </div>
        )}

        {fk.last_error && (
          <div className="rounded-[var(--r-md)] border border-[var(--bad-border)] bg-[var(--bad-bg)] px-3 py-2 font-mono text-xs text-[var(--bad)] break-words">
            {fk.last_error}
          </div>
        )}

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <label className="block space-y-1">
            <span className="block text-xs text-[var(--text-2)]">{t("freekit.keys.detail.provider")}</span>
            <input
              type="text"
              readOnly
              value={meta.name}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2.5 text-xs text-[var(--text-2)]"
            />
          </label>

          <label className="block space-y-1">
            <span className="block text-xs text-[var(--text-2)]">
              {t("freekit.keys.detail.quotaGroup")}
            </span>
            <input
              type="text"
              value={quotaGroup}
              onChange={(e) => setQuotaGroup(e.target.value)}
              placeholder="default"
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>

          {isCloudflare && (
            <>
              <div className="space-y-1">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs text-[var(--text-2)]">
                    {t("freekit.keys.detail.accountId")}
                  </span>
                  <button
                    type="button"
                    onClick={onOpenDetectCloudflare}
                    className="inline-flex items-center gap-1 text-[11px] font-medium text-[var(--accent-text)] hover:underline"
                  >
                    <Search className="h-3 w-3" strokeWidth={1.5} />
                    <span>{t("freekit.keys.cfDetectBtn")}</span>
                  </button>
                </div>
                <input
                  type="text"
                  value={accountId}
                  onChange={(e) => setAccountId(e.target.value)}
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                />
              </div>

              <label className="block space-y-1">
                <span className="block text-xs text-[var(--text-2)]">
                  {t("freekit.keys.detail.authType")}
                </span>
                <select
                  value={authType}
                  onChange={(e) => setAuthType(e.target.value)}
                  className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                >
                  <option value="bearer">{t("freekit.cf.authBearer")}</option>
                  <option value="global">{t("freekit.cf.authGlobal")}</option>
                </select>
              </label>

              {authType === "global" && (
                <label className="block space-y-1 sm:col-span-2">
                  <span className="block text-xs text-[var(--text-2)]">
                    {t("freekit.keys.detail.email")}
                  </span>
                  <input
                    type="email"
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
                  />
                </label>
              )}
            </>
          )}

          <label className="block space-y-1">
            <span className="block text-xs text-[var(--text-2)]">{t("freekit.keys.detail.proxy")}</span>
            <select
              value={proxyId}
              onChange={(e) => setProxyId(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            >
              <option value="">{t("freekit.keys.detail.proxyDirect")}</option>
              {proxies
                .filter((px) => !px.trashed || proxyId === px.id)
                .map((px) => (
                  <option key={px.id} value={px.id}>
                    {formatSharedProxyOption(px)}
                  </option>
                ))}
            </select>
          </label>

          <label className="block space-y-1">
            <span className="block text-xs text-[var(--text-2)]">{t("freekit.keys.detail.weight")}</span>
            <input
              type="number"
              min={1}
              max={100}
              value={weight}
              onChange={(e) => setWeight(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 font-mono text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
            />
          </label>

          <label className="block space-y-1 sm:col-span-2">
            <span className="block text-xs text-[var(--text-2)]">{t("freekit.keys.detail.note")}</span>
            <input
              type="text"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
          </label>
        </div>

        <label className="inline-flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
          <input
            type="checkbox"
            className="u-checkbox"
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
          />
          <span>{t("freekit.keys.detail.enabled")}</span>
        </label>

        <div className="flex flex-wrap items-center gap-2 border-t border-[var(--border-1)] pt-3">
          <button
            type="button"
            disabled={!hasChanges || busyAction !== ""}
            onClick={handleSave}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{busyAction === "save" ? t("freekit.common.saving") : t("freekit.common.save")}</span>
          </button>
          <button
            type="button"
            disabled={busyAction !== ""}
            onClick={() => void onTestKey(item)}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
          >
            <Wifi className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{busyAction === "test" ? t("freekit.keys.detail.testing") : t("freekit.keys.detail.test")}</span>
          </button>
          <button
            type="button"
            disabled={busyAction !== ""}
            onClick={() => void onClearCooldown(item)}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
          >
            <span>{t("freekit.keys.detail.clearCooldown")}</span>
          </button>
          <button
            type="button"
            onClick={() => onJumpMirror(item.providerId)}
            className="btn-soft-blue inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Play className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.overview.jumpPlayground")}</span>
          </button>
          <a
            href={meta.portalUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{portalHost}</span>
          </a>
          <button
            type="button"
            disabled={busyAction !== ""}
            onClick={() => onDeleteKey(item)}
            className="btn-danger ml-auto inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium disabled:opacity-50"
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("freekit.keys.detail.delete")}</span>
          </button>
        </div>
      </div>
    </section>
  );
}
