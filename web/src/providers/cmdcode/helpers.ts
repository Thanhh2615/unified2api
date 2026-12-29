import { isZeroGoTime } from "../../lib/format";
import type {
  CmdCodeAccount,
  CmdCodeAccountStatus,
  CmdCodeAccountZDR,
  CmdCodeAddAccountPayload,
  CmdCodeLogEntry,
  CmdCodeModelItem,
  CmdCodeMoatCredits,
  CmdCodeQuotaSnapshot,
  CmdCodeSettings,
  CmdCodeUpdateAccountPayload,
} from "./types";

export type CmdCodeHealthBucket = "ok" | "issue" | "disabled";
export type CmdCodeAccountFilter = "all" | CmdCodeHealthBucket;
export type CmdCodeQuotaTone = "ok" | "accent" | "warn" | "bad";

export const CMDCODE_SELECTED_ACCOUNT_STORAGE_KEY = "u2a.cc.selectedAccountId";
export const CMDCODE_OPEN_DETAIL_STORAGE_KEY = "u2a.cc.openDetailMobile";

export const CMDCODE_CAPABILITY_KEYS: Record<string, string> = {
  openai_chat: "cc.card.cap.openai_chat",
  openai_responses: "cc.card.cap.openai_responses",
  anthropic_messages: "cc.card.cap.anthropic_messages",
  web_tools: "cc.card.cap.web_tools",
  web_search: "cc.card.cap.web_search",
  web_fetch: "cc.card.cap.web_fetch",
  oauth: "cc.card.cap.oauth",
};

export function replaceAccountInList(
  accounts: readonly CmdCodeAccount[],
  originalId: string,
  updated: CmdCodeAccount,
): CmdCodeAccount[] {
  let replaced = false;
  const next = accounts.map((item) => {
    if (!replaced && (item.id === originalId || item.id === updated.id)) {
      replaced = true;
      return updated;
    }
    return item;
  });
  return replaced ? next : [...next, updated];
}

const PLAN_LABELS: Record<string, string> = {
  "individual-go": "Go",
  "individual-go-v1": "Go",
  "individual-goat": "GOAT",
  "individual-pro": "Pro",
  "individual-pro-v1": "Pro",
  "individual-provider": "Provider",
  "individual-max": "Max",
  "individual-ultra": "Ultra",
  "teams-pro": "Teams Pro",
};

const PLAN_PREFIX_ORDER = Object.keys(PLAN_LABELS).sort((a, b) => b.length - a.length);

export function formatCmdCodePlan(raw: string | undefined | null, fallback = "—"): string {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) return fallback;
  const normalized = trimmed.toLowerCase().replace(/_/g, "-");
  if (PLAN_LABELS[normalized]) return PLAN_LABELS[normalized];
  for (const key of PLAN_PREFIX_ORDER) {
    if (normalized === key || normalized.startsWith(`${key}-`)) {
      return PLAN_LABELS[key] ?? trimmed;
    }
  }
  return trimmed;
}

export function accountHasIssue(account: CmdCodeAccount): boolean {
  if (!account.enabled || account.status === "disabled") return false;
  if (
    account.status === "rate_limited" ||
    account.status === "paused" ||
    account.status === "auth_error"
  ) {
    return true;
  }
  const q = account.quota;
  if (!q) return false;
  return Boolean(q.exceeded || q.low_balance || q.last_error);
}

export function classifyAccountHealth(account: CmdCodeAccount): CmdCodeHealthBucket {
  if (!account.enabled || account.status === "disabled") {
    return "disabled";
  }
  if (accountHasIssue(account)) {
    return "issue";
  }
  return "ok";
}

export function accountStatusTone(status: CmdCodeAccountStatus | string): "ok" | "warn" | "bad" | "neutral" {
  switch (status) {
    case "ok":
      return "ok";
    case "rate_limited":
    case "paused":
      return "warn";
    case "auth_error":
      return "bad";
    default:
      return "neutral";
  }
}

export function filterAccounts(
  accounts: readonly CmdCodeAccount[],
  criteria: { filter: CmdCodeAccountFilter; query: string },
): CmdCodeAccount[] {
  const q = criteria.query.trim().toLowerCase();
  return accounts.filter((acc) => {
    if (criteria.filter !== "all" && classifyAccountHealth(acc) !== criteria.filter) {
      return false;
    }
    if (!q) return true;
    const planRaw = acc.quota?.plan ?? "";
    const planLabel = formatCmdCodePlan(planRaw, "");
    const haystack = [acc.name, acc.id, acc.key_masked, planRaw, planLabel, acc.status]
      .join(" ")
      .toLowerCase();
    return haystack.includes(q);
  });
}

export function quotaProgressTone(pct: number | undefined | null): CmdCodeQuotaTone {
  if (pct === undefined || pct === null || !Number.isFinite(pct) || pct < 50) {
    return "ok";
  }
  if (pct < 75) {
    return "accent";
  }
  if (pct < 90) {
    return "warn";
  }
  return "bad";
}

export type CmdCodeMoatMembership = "none" | "with-plan" | "moat-only";

export function accountHasMoat(account: CmdCodeAccount | null | undefined): boolean {
  const quota = account?.quota;
  if (!quota) return false;
  if (quota.moat) return true;
  return typeof quota.plan === "string" && /moat/i.test(quota.plan);
}

export function accountHasActivePlan(account: CmdCodeAccount | null | undefined): boolean {
  const plan = account?.quota?.plan;
  if (typeof plan !== "string" || !plan.trim()) return false;
  const status = (account?.quota?.plan_status ?? "").trim().toLowerCase();
  return !status || status === "active" || status === "trialing" || status === "past_due";
}

export function accountMoatMembership(account: CmdCodeAccount | null | undefined): CmdCodeMoatMembership {
  if (!accountHasMoat(account)) return "none";
  return accountHasActivePlan(account) ? "with-plan" : "moat-only";
}

export function hasUpstreamUsageError(quota: CmdCodeQuotaSnapshot | null | undefined): boolean {
  if (!quota) return false;
  if (quota.last_error) return true;
  if (Array.isArray(quota.failures)) {
    return quota.failures.some((f) => typeof f === "string" && f.includes("usage/summary"));
  }
  return false;
}

export interface CmdCodeCurrentCycle {
  period_start: string;
  period_end: string;
  first_recorded_at: string;
  last_recorded_at: string;
  requests: number;
  prompt_tokens: number;
  completion_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export function resolveCurrentCycle(account: CmdCodeAccount | null | undefined): CmdCodeCurrentCycle {
  const cur = account?.billing_cycles?.current ?? null;
  return {
    period_start: cur?.period_start || account?.quota?.billing_period_start || "",
    period_end: cur?.period_end || account?.quota?.billing_period_end || "",
    first_recorded_at: cur?.first_recorded_at || "",
    last_recorded_at: cur?.last_recorded_at || "",
    requests: Number(cur?.requests ?? 0) || 0,
    prompt_tokens: Number(cur?.prompt_tokens ?? 0) || 0,
    completion_tokens: Number(cur?.completion_tokens ?? 0) || 0,
    cache_read_tokens: Number(cur?.cache_read_tokens ?? 0) || 0,
    cache_write_tokens: Number(cur?.cache_write_tokens ?? 0) || 0,
  };
}

export function formatCmdCodeShortDate(iso: string | null | undefined, locale = "en-US"): string {
  if (!iso || isZeroGoTime(iso)) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleDateString(locale, { year: "numeric", month: "2-digit", day: "2-digit" });
}

export interface CmdCodePeriodRangeLabels {
  from: (shortDate: string) => string;
  until: (shortDate: string) => string;
  historyFallback: string;
  unavailable: string;
  unsynced: string;
}

export function formatCmdCodePeriodRange(
  startIso: string | null | undefined,
  endIso: string | null | undefined,
  hasQuota: boolean,
  fallbackIso: string | null | undefined,
  labels: CmdCodePeriodRangeLabels,
  locale = "en-US",
  formatTitle: (iso: string) => string = (iso) => iso,
): { label: string; title: string; anchored: boolean } {
  const start = formatCmdCodeShortDate(startIso, locale);
  const end = formatCmdCodeShortDate(endIso, locale);
  const titleParts: string[] = [];
  if (startIso && start) titleParts.push(formatTitle(startIso));
  if (endIso && end) titleParts.push(formatTitle(endIso));
  if (start && end) {
    return { label: `${start} – ${end}`, title: titleParts.join(" – "), anchored: true };
  }
  if (start) {
    return { label: labels.from(start), title: titleParts[0] ?? "", anchored: true };
  }
  if (end) {
    return { label: labels.until(end), title: titleParts[titleParts.length - 1] ?? "", anchored: true };
  }
  if (fallbackIso) {
    const fallback = formatCmdCodeShortDate(fallbackIso, locale);
    if (fallback) {
      return {
        label: `${labels.historyFallback} · ${fallback}`,
        title: formatTitle(fallbackIso),
        anchored: false,
      };
    }
  }
  return { label: hasQuota ? labels.unavailable : labels.unsynced, title: "", anchored: false };
}

export function computeMonthlyWindowUsage(quota: CmdCodeQuotaSnapshot | null | undefined): {
  pct: number;
  used: number;
  cap: number;
} | null {
  if (!quota) return null;
  const cap = quota.monthly_allowance;
  if (cap === undefined || cap === null || !Number.isFinite(cap) || cap <= 0) {
    return null;
  }
  const spent = quota.usage_total_credits;
  const remaining = quota.monthly_credits;
  let used: number | null = null;
  if (spent !== undefined && spent !== null && Number.isFinite(spent)) {
    used = Math.max(0, spent);
  } else if (remaining !== undefined && remaining !== null && Number.isFinite(remaining)) {
    used = Math.max(0, cap - remaining);
  }
  if (used === null) return null;
  return {
    pct: (used / cap) * 100,
    used,
    cap,
  };
}

export function formatResetCountdown(
  iso: string | undefined | null,
  labels: { d: string; h: string; m: string; ready: string; unknown: string },
  nowMs = Date.now(),
): string {
  if (isZeroGoTime(iso) || typeof iso !== "string") return labels.unknown;
  const target = Date.parse(iso);
  if (!Number.isFinite(target)) return labels.unknown;
  const diffSec = Math.floor((target - nowMs) / 1000);
  if (diffSec <= 0) return labels.ready;
  const d = Math.floor(diffSec / 86400);
  const h = Math.floor((diffSec % 86400) / 3600);
  const m = Math.floor((diffSec % 3600) / 60);
  if (d > 0) return `${d}${labels.d} ${h}${labels.h}`;
  if (h > 0) return `${h}${labels.h} ${m}${labels.m}`;
  return `${Math.max(1, m)}${labels.m}`;
}

export function formatQuotaResetDisplay(
  iso: string | undefined | null,
  labels: {
    d: string;
    h: string;
    m: string;
    resetIn: (countdown: string) => string;
    ready: string;
    unknown: string;
  },
  nowMs = Date.now(),
): string {
  const raw = formatResetCountdown(iso, labels, nowMs);
  if (raw === labels.unknown || raw === labels.ready) {
    return raw;
  }
  return labels.resetIn(raw);
}

export function formatUSD(value: number | undefined | null, locale = "en-US"): string {
  if (value === undefined || value === null || !Number.isFinite(value)) return "—";
  return `$${new Intl.NumberFormat(locale, {
    minimumFractionDigits: 0,
    maximumFractionDigits: 2,
  }).format(value)}`;
}

export function formatCreditValue(value: number | undefined | null, locale = "en-US"): string {
  if (value === undefined || value === null || !Number.isFinite(value)) return "—";
  return new Intl.NumberFormat(locale, {
    minimumFractionDigits: 0,
    maximumFractionDigits: 2,
  }).format(value);
}

const VENDOR_MAP: Record<string, string> = {
  anthropic: "Claude",
  claude: "Claude",
  openai: "OpenAI",
  google: "Google",
  deepseek: "DeepSeek",
  "x-ai": "xAI",
  xai: "xAI",
  qwen: "Qwen",
  moonshot: "Kimi",
  moonshotai: "Kimi",
  zhipu: "GLM",
  zai: "GLM",
  "z-ai": "GLM",
  "zai-org": "GLM",
  minimax: "MiniMax",
  minimaxai: "MiniMax",
  meta: "Meta",
  "meta-llama": "Meta",
  mistral: "Mistral",
  mistralai: "Mistral",
};

export function getRawModelVendor(id: string): string {
  const trimmed = id.trim();
  const slashIdx = trimmed.indexOf("/");
  if (slashIdx > 0) {
    const prefix = trimmed.slice(0, slashIdx).toLowerCase();
    return VENDOR_MAP[prefix] ?? trimmed.slice(0, slashIdx);
  }
  const low = trimmed.toLowerCase();
  if (low.startsWith("claude")) return "Claude";
  if (/^(gpt|o1|o3|o4|chatgpt)(-|$)/.test(low)) return "OpenAI";
  if (/^(gemini|gemma)/.test(low)) return "Google";
  if (low.startsWith("deepseek")) return "DeepSeek";
  if (low.startsWith("glm")) return "GLM";
  if (low.startsWith("kimi") || low.startsWith("moonshot")) return "Kimi";
  if (low.startsWith("grok")) return "xAI";
  if (low.startsWith("qwen")) return "Qwen";
  if (low.startsWith("minimax")) return "MiniMax";
  if (low.startsWith("llama")) return "Meta";
  if (/^(mistral|codestral|pixtral)/.test(low)) return "Mistral";
  if (low.startsWith("ling")) return "Ling";
  if (low.startsWith("fugu")) return "Fugu";
  if (low.startsWith("inkling")) return "Inkling";
  return "__other__";
}

export interface ModelVendorGroup {
  key: string;
  label: string;
  models: CmdCodeModelItem[];
}

export function buildVendorResolver(
  catalog: readonly CmdCodeModelItem[],
  minGroupSize = 5,
): (modelId: string) => string {
  const counts = new Map<string, number>();
  for (const m of catalog) {
    const raw = getRawModelVendor(m.id);
    counts.set(raw, (counts.get(raw) ?? 0) + 1);
  }
  return (modelId: string) => {
    const raw = getRawModelVendor(modelId);
    if (raw === "__other__" || (counts.get(raw) ?? 0) < minGroupSize) {
      return "__other__";
    }
    return raw;
  };
}

export function groupModelsByVendor(
  models: readonly CmdCodeModelItem[],
  otherLabel = "Other",
  minGroupSize = 5,
  fullCatalog: readonly CmdCodeModelItem[] = models,
): ModelVendorGroup[] {
  const resolveVendor = buildVendorResolver(fullCatalog, minGroupSize);
  const grouped = new Map<string, CmdCodeModelItem[]>();
  for (const model of models) {
    const key = resolveVendor(model.id);
    const list = grouped.get(key);
    if (list) list.push(model);
    else grouped.set(key, [model]);
  }
  return Array.from(grouped.entries())
    .sort(([a], [b]) => {
      if (a === "__other__") return 1;
      if (b === "__other__") return -1;
      return a.localeCompare(b);
    })
    .map(([key, items]) => ({
      key,
      label: key === "__other__" ? otherLabel : key,
      models: items,
    }));
}

export function coerceNonNegativeNumber(
  raw: string | number,
): { ok: true; value: number } | { ok: false; value: 0 } {
  if (typeof raw === "number") {
    if (Number.isFinite(raw) && raw >= 0) {
      return { ok: true, value: raw };
    }
    return { ok: false, value: 0 };
  }
  const trimmed = raw.trim();
  if (trimmed === "") {
    return { ok: true, value: 0 };
  }
  const coerced = Number(trimmed);
  if (!Number.isFinite(coerced) || coerced < 0) {
    return { ok: false, value: 0 };
  }
  return { ok: true, value: coerced };
}

export function isValidBaseUrl(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  try {
    const parsed = new URL(trimmed);
    return (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      parsed.hostname !== "" &&
      parsed.username === "" &&
      parsed.password === "" &&
      parsed.search === "" &&
      parsed.hash === ""
    );
  } catch {
    return false;
  }
}

export function buildAddAccountPayload(draft: {
  name: string;
  apiKey: string;
  pauseBelowCredits: string | number;
  zdr: CmdCodeAccountZDR;
}):
  | { ok: true; payload: CmdCodeAddAccountPayload }
  | { ok: false; error: "api_key_required" | "invalid_pause" } {
  const apiKey = draft.apiKey.trim();
  if (!apiKey) {
    return { ok: false, error: "api_key_required" };
  }
  const pause = coerceNonNegativeNumber(draft.pauseBelowCredits);
  if (!pause.ok) {
    return { ok: false, error: "invalid_pause" };
  }
  const payload: CmdCodeAddAccountPayload = {
    name: draft.name.trim(),
    api_key: apiKey,
  };
  if (pause.value > 0) {
    payload.pause_below_credits = pause.value;
  }
  if (draft.zdr !== "inherit") {
    payload.zdr = draft.zdr;
  }
  return { ok: true, payload };
}

export function buildUpdateAccountPayload(
  account: CmdCodeAccount,
  draft: {
    name: string;
    apiKey: string;
    pauseBelowCredits: string | number;
    zdr: CmdCodeAccountZDR;
    moatCredits?: CmdCodeMoatCredits;
  },
): { ok: true; payload: CmdCodeUpdateAccountPayload } | { ok: false; error: "invalid_pause" } {
  const pause = coerceNonNegativeNumber(draft.pauseBelowCredits);
  if (!pause.ok) {
    return { ok: false, error: "invalid_pause" };
  }
  const payload: CmdCodeUpdateAccountPayload = {};
  const trimmedName = draft.name.trim();
  if (trimmedName !== account.name) {
    payload.name = trimmedName;
  }
  const trimmedKey = draft.apiKey.trim();
  if (trimmedKey !== "") {
    payload.api_key = trimmedKey;
  }
  if (pause.value !== account.pause_below_credits) {
    payload.pause_below_credits = pause.value;
  }
  if (draft.zdr !== account.zdr) {
    payload.zdr = draft.zdr;
  }
  if (
    draft.moatCredits !== undefined &&
    draft.moatCredits !== (account.moat_credits ?? "inherit")
  ) {
    payload.moat_credits = draft.moatCredits;
  }
  return { ok: true, payload };
}

export function validateOAuthCallbackInput(
  raw: string,
): { ok: true; url: string } | { ok: false; reason: "empty" | "invalid_url" | "missing_params" } {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { ok: false, reason: "empty" };
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return { ok: false, reason: "invalid_url" };
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return { ok: false, reason: "invalid_url" };
  }
  const params = parsed.searchParams;
  const hasError = Boolean(params.get("error")?.trim());
  const hasKeyAndState = Boolean(params.get("apiKey")?.trim() && params.get("state")?.trim());
  if (!hasKeyAndState && !hasError) {
    return { ok: false, reason: "missing_params" };
  }
  return { ok: true, url: trimmed };
}

export interface QuotaWindowItemSummary {
  pct: number;
  used?: number | null;
  cap?: number | null;
  tone: CmdCodeQuotaTone;
  resetText: string;
}

export interface QuotaSummaryView {
  fiveHour: QuotaWindowItemSummary | null;
  daily: QuotaWindowItemSummary | null;
  weekly: QuotaWindowItemSummary | null;
  monthly: (QuotaWindowItemSummary & { used: number; cap: number }) | null;
  exceeded: string;
  lowBalance: boolean;
}

export function summarizeQuotaWindow(
  quota: CmdCodeQuotaSnapshot | null | undefined,
  labels: { d: string; h: string; m: string; ready: string; unknown: string },
  nowMs = Date.now(),
): QuotaSummaryView | null {
  if (!quota) return null;

  const fiveHour =
    quota.five_hour_pct !== undefined &&
    quota.five_hour_pct !== null &&
    Number.isFinite(quota.five_hour_pct)
      ? {
          pct: quota.five_hour_pct,
          used: quota.five_hour_used ?? null,
          cap: quota.five_hour_limit ?? null,
          tone: quotaProgressTone(quota.five_hour_pct),
          resetText: formatResetCountdown(quota.five_hour_resets_at, labels, nowMs),
        }
      : null;

  const daily =
    quota.daily_pct !== undefined &&
    quota.daily_pct !== null &&
    Number.isFinite(quota.daily_pct)
      ? {
          pct: quota.daily_pct,
          used: quota.daily_used ?? null,
          cap: quota.daily_limit ?? null,
          tone: quotaProgressTone(quota.daily_pct),
          resetText: formatResetCountdown(quota.daily_resets_at, labels, nowMs),
        }
      : null;

  const weekly =
    quota.weekly_pct !== undefined && quota.weekly_pct !== null && Number.isFinite(quota.weekly_pct)
      ? {
          pct: quota.weekly_pct,
          used: quota.weekly_used ?? null,
          cap: quota.weekly_limit ?? null,
          tone: quotaProgressTone(quota.weekly_pct),
          resetText: formatResetCountdown(quota.weekly_resets_at, labels, nowMs),
        }
      : null;

  const monthlyCalc = computeMonthlyWindowUsage(quota);
  const monthly = monthlyCalc
    ? {
        pct: monthlyCalc.pct,
        used: monthlyCalc.used,
        cap: monthlyCalc.cap,
        tone: quotaProgressTone(monthlyCalc.pct),
        resetText: formatResetCountdown(quota.billing_period_end, labels, nowMs),
      }
    : null;

  return {
    fiveHour,
    daily,
    weekly,
    monthly,
    exceeded: quota.exceeded ?? "",
    lowBalance: Boolean(quota.low_balance),
  };
}

export function mergeLogEntries(
  existing: readonly CmdCodeLogEntry[],
  incoming: readonly CmdCodeLogEntry[],
  maxSize = 1200,
): CmdCodeLogEntry[] {
  if (incoming.length === 0 && existing.length <= maxSize) {
    return [...existing];
  }
  const bySeq = new Map<number, CmdCodeLogEntry>();
  for (const item of existing) {
    bySeq.set(item.seq, item);
  }
  for (const item of incoming) {
    bySeq.set(item.seq, item);
  }
  const sorted = Array.from(bySeq.values()).sort((a, b) => a.seq - b.seq);
  if (sorted.length > maxSize) {
    return sorted.slice(sorted.length - maxSize);
  }
  return sorted;
}

export function computeAllTimeTokens(
  account: Pick<CmdCodeAccount, "prompt_tokens" | "completion_tokens">,
): number {
  const prompt = Number(account.prompt_tokens ?? 0);
  const completion = Number(account.completion_tokens ?? 0);
  return (Number.isFinite(prompt) ? prompt : 0) + (Number.isFinite(completion) ? completion : 0);
}

export function formatCmdCodeDateTimeWithYear(
  iso: string | null | undefined,
  locale?: string,
): string {
  if (!iso || isZeroGoTime(iso)) return "";
  const dt = new Date(iso);
  if (Number.isNaN(dt.getTime())) return "";
  try {
    return new Intl.DateTimeFormat(locale || undefined, {
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }).format(dt);
  } catch {
    return dt.toISOString();
  }
}

export function formatCmdCodePlanStatusTone(
  status?: string | null,
): "ok" | "warn" | "bad" | "neutral" {
  switch ((status ?? "").trim().toLowerCase()) {
    case "active":
    case "trialing":
      return "ok";
    case "past_due":
    case "paused":
      return "warn";
    case "canceled":
    case "unpaid":
      return "bad";
    default:
      return "neutral";
  }
}

export function computeSettingsDirtyCount(
  snapshot: CmdCodeSettings | null,
  draft: CmdCodeSettings | null,
): number {
  if (!snapshot || !draft) return 0;
  let dirty = 0;
  if (draft.base_url.trim() !== snapshot.base_url.trim()) dirty += 1;
  if (draft.new_models_default !== snapshot.new_models_default) dirty += 1;
  if (draft.zdr !== snapshot.zdr) dirty += 1;
  if (draft.moat_credits !== snapshot.moat_credits) dirty += 1;
  if (draft.disable_session_identity !== snapshot.disable_session_identity) dirty += 1;
  if (draft.debug !== snapshot.debug) dirty += 1;
  return dirty;
}

export type CmdCodeModelStatusFilter = "all" | "exposed" | "hidden";

export function filterModelsByQueryAndVendor(
  models: readonly CmdCodeModelItem[],
  criteria: {
    query: string;
    status: CmdCodeModelStatusFilter;
    vendor: string;
    fullCatalog?: readonly CmdCodeModelItem[];
    minGroupSize?: number;
  },
): CmdCodeModelItem[] {
  const resolveVendor = buildVendorResolver(
    criteria.fullCatalog ?? models,
    criteria.minGroupSize ?? 5,
  );
  const q = criteria.query.trim().toLowerCase();
  return models.filter((m) => {
    if (criteria.status === "exposed" && !m.exposed) return false;
    if (criteria.status === "hidden" && m.exposed) return false;
    const vendor = resolveVendor(m.id);
    if (criteria.vendor !== "all" && vendor !== criteria.vendor) return false;
    if (!q) return true;
    const rawVendor = getRawModelVendor(m.id);
    const haystack = [
      m.id,
      m.name ?? "",
      m.category ?? "",
      m.minimum_plan ?? "",
      rawVendor === "__other__" ? "other" : rawVendor,
      vendor === "__other__" ? "other" : vendor,
      m.vision ? "vision" : "",
      m.thinking ? "thinking" : "",
      m.zdr === true ? "zdr" : "",
      m.exposed ? "exposed" : "hidden",
    ]
      .join(" ")
      .toLowerCase();
    return haystack.includes(q);
  });
}

export interface EnrichedAccountModel {
  id: string;
  name?: string;
  category?: string;
  contextWindow?: number;
  maxOutputTokens?: number;
  vision: boolean;
  thinking: boolean;
}

/**
 * Enrich account-scoped available_models with optional metadata from the catalog
 * without ever expanding availability beyond the account's own list.
 */
export function enrichAndFilterAccountModels(
  availableModelIds: readonly string[],
  catalogById: ReadonlyMap<string, CmdCodeModelItem>,
  query: string,
): EnrichedAccountModel[] {
  const q = query.trim().toLowerCase();
  const out: EnrichedAccountModel[] = [];

  for (const id of availableModelIds) {
    const meta = catalogById.get(id);
    const entry: EnrichedAccountModel = {
      id,
      ...(meta?.name ? { name: meta.name } : {}),
      ...(meta?.category ? { category: meta.category } : {}),
      ...(meta?.context_window !== undefined && meta.context_window > 0
        ? { contextWindow: meta.context_window }
        : {}),
      ...(meta?.max_output_tokens !== undefined && meta.max_output_tokens > 0
        ? { maxOutputTokens: meta.max_output_tokens }
        : {}),
      vision: Boolean(meta?.vision),
      thinking: Boolean(meta?.thinking),
    };

    if (q) {
      const hay = `${entry.id} ${entry.name ?? ""} ${entry.category ?? ""}`.toLowerCase();
      if (!hay.includes(q)) continue;
    }
    out.push(entry);
  }

  return out;
}
