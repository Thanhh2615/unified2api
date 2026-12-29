import type { APIKeyView, ProviderKeyScope, ProviderKeyScopeMode } from "../types/hub";
import { formatClaudePlan } from "./format";
import { formatCmdCodePlan } from "../providers/cmdcode/helpers";

export interface ClaudeScopeAccountOption {
  email: string;
  status: string;
  subscription_plan?: string;
}

export interface CmdCodeScopeAccountOption {
  id: string;
  name: string;
  key_masked: string;
  status: string;
  enabled: boolean;
  plan?: string;
}

export interface CodeBuddyScopeAccountOption {
  id: string;
  name: string;
  subtitle?: string;
  status: string;
  enabled: boolean;
  plan?: string;
  plans?: string[];
}

export interface ChatGPTScopeAccountOption {
  id: string;
  name: string;
  subtitle?: string;
  status: string;
  enabled: boolean;
  plan?: string;
}

export interface ProviderScopeDraft {
  mode: ProviderKeyScopeMode;
  accounts: string[];
  plans: string[];
}

export type ClaudeScopeDraft = ProviderScopeDraft;
export type CmdCodeScopeDraft = ProviderScopeDraft;
export type CodeBuddyScopeDraft = ProviderScopeDraft;
export type ChatGPTScopeDraft = ProviderScopeDraft;

export type ClaudeScopeSummary =
  | { mode: "accounts"; count: number; singleEmail?: string; title: string }
  | { mode: "plans"; formattedPlans: string; title: string };

export type CmdCodeScopeSummary =
  | { mode: "accounts"; count: number; singleAccountId?: string; title: string }
  | { mode: "plans"; formattedPlans: string; title: string };

export type CodeBuddyScopeSummary = CmdCodeScopeSummary;
export type ChatGPTScopeSummary = CmdCodeScopeSummary;

export function formatCodeBuddyPlan(plan: string | undefined, fallback = ""): string {
  const raw = (plan ?? "").trim();
  if (!raw) return fallback;
  switch (raw.toLowerCase()) {
    case "intl":
      return "International";
    case "cn":
      return "China";
    case "oauth":
      return "OAuth";
    case "api_key":
      return "API Key";
    default:
      return raw;
  }
}

export function formatChatGPTPlan(plan: string | undefined, fallback = ""): string {
  const raw = (plan ?? "").trim();
  if (!raw) return fallback;
  switch (raw.toLowerCase()) {
    case "free":
      return "Free";
    case "plus":
      return "Plus";
    case "pro":
      return "Pro";
    case "team":
      return "Team";
    case "enterprise":
      return "Enterprise";
    case "edu":
      return "Edu";
    case "go":
      return "Go";
    case "self_serve_business_prolite":
      return "Business Pro Lite";
    default:
      return raw;
  }
}

function emptyScopeDraft(): ProviderScopeDraft {
  return { mode: "all", accounts: [], plans: [] };
}

export function emptyClaudeScopeDraft(): ClaudeScopeDraft {
  return emptyScopeDraft();
}

export function emptyCmdCodeScopeDraft(): CmdCodeScopeDraft {
  return emptyScopeDraft();
}

export function emptyCodeBuddyScopeDraft(): CodeBuddyScopeDraft {
  return emptyScopeDraft();
}

export function emptyChatGPTScopeDraft(): ChatGPTScopeDraft {
  return emptyScopeDraft();
}

function cleanScopeList(items: readonly string[] | undefined): string[] {
  if (!items || items.length === 0) return [];
  const out: string[] = [];
  const seen = new Set<string>();
  for (const raw of items) {
    const trimmed = raw.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

function extractProviderScopeDraft(
  providerScopes: Record<string, ProviderKeyScope> | undefined,
  providerId: string,
): ProviderScopeDraft {
  const scope = providerScopes?.[providerId];
  if (!scope) return emptyScopeDraft();
  const mode = scope.mode === "accounts" || scope.mode === "plans" ? scope.mode : "all";
  return {
    mode,
    accounts: mode === "accounts" ? cleanScopeList(scope.accounts) : [],
    plans: mode === "plans" ? cleanScopeList(scope.plans) : [],
  };
}

export function extractClaudeScopeDraft(
  providerScopes: Record<string, ProviderKeyScope> | undefined,
): ClaudeScopeDraft {
  return extractProviderScopeDraft(providerScopes, "claude");
}

export function extractCmdCodeScopeDraft(
  providerScopes: Record<string, ProviderKeyScope> | undefined,
): CmdCodeScopeDraft {
  return extractProviderScopeDraft(providerScopes, "cmdcode");
}

export function extractCodeBuddyScopeDraft(
  providerScopes: Record<string, ProviderKeyScope> | undefined,
): CodeBuddyScopeDraft {
  return extractProviderScopeDraft(providerScopes, "codebuddy");
}

export function extractChatGPTScopeDraft(
  providerScopes: Record<string, ProviderKeyScope> | undefined,
): ChatGPTScopeDraft {
  return extractProviderScopeDraft(providerScopes, "chatgpt");
}

export function allowsProvider(scopes: readonly string[], providerId: string): boolean {
  return scopes.includes("*") || scopes.includes(providerId);
}

function validateProviderScopeDraft(
  scopes: readonly string[],
  providerId: string,
  draft: ProviderScopeDraft,
): "accounts_required" | "plans_required" | null {
  if (!allowsProvider(scopes, providerId)) return null;
  if (draft.mode === "accounts" && cleanScopeList(draft.accounts).length === 0) {
    return "accounts_required";
  }
  if (draft.mode === "plans" && cleanScopeList(draft.plans).length === 0) {
    return "plans_required";
  }
  return null;
}

export function validateClaudeScopeDraft(
  scopes: readonly string[],
  draft: ClaudeScopeDraft,
): "accounts_required" | "plans_required" | null {
  return validateProviderScopeDraft(scopes, "claude", draft);
}

export function validateCmdCodeScopeDraft(
  scopes: readonly string[],
  draft: CmdCodeScopeDraft,
): "accounts_required" | "plans_required" | null {
  return validateProviderScopeDraft(scopes, "cmdcode", draft);
}

export function validateCodeBuddyScopeDraft(
  scopes: readonly string[],
  draft: CodeBuddyScopeDraft,
): "accounts_required" | "plans_required" | null {
  return validateProviderScopeDraft(scopes, "codebuddy", draft);
}

export function validateChatGPTScopeDraft(
  scopes: readonly string[],
  draft: ChatGPTScopeDraft,
): "accounts_required" | "plans_required" | null {
  return validateProviderScopeDraft(scopes, "chatgpt", draft);
}

export function buildMultiProviderScopesPayload(
  scopes: readonly string[],
  drafts: {
    claude?: ProviderScopeDraft;
    cmdcode?: ProviderScopeDraft;
    codebuddy?: ProviderScopeDraft;
    chatgpt?: ProviderScopeDraft;
  },
  includeReset = false,
  existing?: Record<string, ProviderKeyScope>,
): Record<string, ProviderKeyScope> | undefined {
  const next: Record<string, ProviderKeyScope> = {};
  if (existing) {
    for (const [providerId, scope] of Object.entries(existing)) {
      if (providerId in drafts) continue;
      if (!allowsProvider(scopes, providerId)) continue;
      next[providerId] = scope;
    }
  }
  for (const [providerId, draft] of Object.entries(drafts)) {
    if (!draft || !allowsProvider(scopes, providerId)) continue;
    if (draft.mode === "accounts") {
      next[providerId] = { mode: "accounts", accounts: cleanScopeList(draft.accounts) };
    } else if (draft.mode === "plans") {
      next[providerId] = { mode: "plans", plans: cleanScopeList(draft.plans) };
    }
  }
  if (Object.keys(next).length > 0) {
    return next;
  }
  return includeReset ? {} : undefined;
}

export function buildProviderScopesPayload(
  scopes: readonly string[],
  draft: ClaudeScopeDraft,
  includeReset = false,
  existing?: Record<string, ProviderKeyScope>,
): Record<string, ProviderKeyScope> | undefined {
  return buildMultiProviderScopesPayload(scopes, { claude: draft }, includeReset, existing);
}

export function summarizeClaudeScope(
  row: Pick<APIKeyView, "scopes" | "provider_scopes">,
): ClaudeScopeSummary | null {
  if (!allowsProvider(row.scopes, "claude")) return null;
  const scope = row.provider_scopes?.claude;
  if (!scope) return null;
  if (scope.mode === "accounts") {
    const accounts = cleanScopeList(scope.accounts);
    if (accounts.length === 0) return null;
    return {
      mode: "accounts",
      count: accounts.length,
      singleEmail: accounts.length === 1 ? accounts[0] : undefined,
      title: accounts.join(", "),
    };
  }
  if (scope.mode === "plans") {
    const plans = cleanScopeList(scope.plans);
    if (plans.length === 0) return null;
    return {
      mode: "plans",
      formattedPlans: plans.map((p) => formatClaudePlan(p, p)).join(", "),
      title: plans.join(", "),
    };
  }
  return null;
}

function summarizeAccountProviderScope(
  row: Pick<APIKeyView, "scopes" | "provider_scopes">,
  providerId: string,
  planFormatter: (plan: string, fallback: string) => string,
): CmdCodeScopeSummary | null {
  if (!allowsProvider(row.scopes, providerId)) return null;
  const scope = row.provider_scopes?.[providerId];
  if (!scope) return null;
  if (scope.mode === "accounts") {
    const accounts = cleanScopeList(scope.accounts);
    if (accounts.length === 0) return null;
    return {
      mode: "accounts",
      count: accounts.length,
      singleAccountId: accounts.length === 1 ? accounts[0] : undefined,
      title: accounts.join(", "),
    };
  }
  if (scope.mode === "plans") {
    const plans = cleanScopeList(scope.plans);
    if (plans.length === 0) return null;
    return {
      mode: "plans",
      formattedPlans: plans.map((p) => planFormatter(p, p)).join(", "),
      title: plans.join(", "),
    };
  }
  return null;
}

export function summarizeCmdCodeScope(
  row: Pick<APIKeyView, "scopes" | "provider_scopes">,
): CmdCodeScopeSummary | null {
  return summarizeAccountProviderScope(row, "cmdcode", formatCmdCodePlan);
}

export function summarizeCodeBuddyScope(
  row: Pick<APIKeyView, "scopes" | "provider_scopes">,
): CodeBuddyScopeSummary | null {
  return summarizeAccountProviderScope(row, "codebuddy", formatCodeBuddyPlan);
}

export function summarizeChatGPTScope(
  row: Pick<APIKeyView, "scopes" | "provider_scopes">,
): ChatGPTScopeSummary | null {
  return summarizeAccountProviderScope(row, "chatgpt", formatChatGPTPlan);
}

function matchesProviderScopeQuery(
  scope: ProviderKeyScope | undefined,
  q: string,
  planFormatter: (plan: string) => string,
): boolean {
  if (!scope) return false;
  if (scope.accounts?.some((a) => a.toLowerCase().includes(q))) {
    return true;
  }
  if (
    scope.plans?.some(
      (p) => p.toLowerCase().includes(q) || planFormatter(p).toLowerCase().includes(q),
    )
  ) {
    return true;
  }
  return false;
}

export function matchesKeySearch(row: APIKeyView, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  if (
    row.name.toLowerCase().includes(q) ||
    row.masked_key.toLowerCase().includes(q) ||
    row.scopes.some((s) => s.toLowerCase().includes(q))
  ) {
    return true;
  }
  if (
    matchesProviderScopeQuery(row.provider_scopes?.claude, q, (p) => formatClaudePlan(p, p)) ||
    matchesProviderScopeQuery(row.provider_scopes?.cmdcode, q, (p) => formatCmdCodePlan(p, p)) ||
    matchesProviderScopeQuery(row.provider_scopes?.codebuddy, q, (p) => formatCodeBuddyPlan(p, p)) ||
    matchesProviderScopeQuery(row.provider_scopes?.chatgpt, q, (p) => formatChatGPTPlan(p, p))
  ) {
    return true;
  }
  return false;
}
