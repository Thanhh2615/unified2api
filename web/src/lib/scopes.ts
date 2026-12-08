import type { APIKeyView, ProviderKeyScope, ProviderKeyScopeMode } from "../types/hub";
import { formatClaudePlan } from "./format";

export interface ClaudeScopeAccountOption {
  email: string;
  status: string;
  subscription_plan?: string;
}

export interface ClaudeScopeDraft {
  mode: ProviderKeyScopeMode;
  accounts: string[];
  plans: string[];
}

export type ClaudeScopeSummary =
  | { mode: "accounts"; count: number; singleEmail?: string; title: string }
  | { mode: "plans"; formattedPlans: string; title: string };

export function emptyClaudeScopeDraft(): ClaudeScopeDraft {
  return { mode: "all", accounts: [], plans: [] };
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

export function extractClaudeScopeDraft(
  providerScopes: Record<string, ProviderKeyScope> | undefined,
): ClaudeScopeDraft {
  const scope = providerScopes?.claude;
  if (!scope) return emptyClaudeScopeDraft();
  const mode = scope.mode === "accounts" || scope.mode === "plans" ? scope.mode : "all";
  return {
    mode,
    accounts: mode === "accounts" ? cleanScopeList(scope.accounts) : [],
    plans: mode === "plans" ? cleanScopeList(scope.plans) : [],
  };
}

export function allowsProvider(scopes: readonly string[], providerId: string): boolean {
  return scopes.includes("*") || scopes.includes(providerId);
}

export function validateClaudeScopeDraft(
  scopes: readonly string[],
  draft: ClaudeScopeDraft,
): "accounts_required" | "plans_required" | null {
  if (!allowsProvider(scopes, "claude")) return null;
  if (draft.mode === "accounts" && cleanScopeList(draft.accounts).length === 0) {
    return "accounts_required";
  }
  if (draft.mode === "plans" && cleanScopeList(draft.plans).length === 0) {
    return "plans_required";
  }
  return null;
}

export function buildProviderScopesPayload(
  scopes: readonly string[],
  draft: ClaudeScopeDraft,
  includeReset = false,
  existing?: Record<string, ProviderKeyScope>,
): Record<string, ProviderKeyScope> | undefined {
  const next: Record<string, ProviderKeyScope> = {};
  if (existing) {
    for (const [providerId, scope] of Object.entries(existing)) {
      if (providerId === "claude") continue;
      if (!allowsProvider(scopes, providerId)) continue;
      next[providerId] = scope;
    }
  }
  if (allowsProvider(scopes, "claude")) {
    if (draft.mode === "accounts") {
      next.claude = { mode: "accounts", accounts: cleanScopeList(draft.accounts) };
    } else if (draft.mode === "plans") {
      next.claude = { mode: "plans", plans: cleanScopeList(draft.plans) };
    }
  }
  if (Object.keys(next).length > 0) {
    return next;
  }
  return includeReset ? {} : undefined;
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
  const claudeScope = row.provider_scopes?.claude;
  if (!claudeScope) return false;
  if (claudeScope.accounts?.some((a) => a.toLowerCase().includes(q))) {
    return true;
  }
  if (
    claudeScope.plans?.some(
      (p) => p.toLowerCase().includes(q) || formatClaudePlan(p, p).toLowerCase().includes(q),
    )
  ) {
    return true;
  }
  return false;
}
