export interface ParsedRoute {
  section: string;
  tab: string;
  query: Record<string, string>;
}

export interface RouteModuleMeta {
  readonly id: string;
  readonly defaultTab: string;
  readonly tabs: ReadonlyArray<{ readonly id: string }>;
}

const HUB_TABS = new Set(["overview", "keys", "playground", "access", "logs", "settings", "compression"]);

export const FREE_TABS = new Set(["overview", "keys", "mirror", "models", "pool", "logs", "config"]);

export const FREE_MIRROR_PROVIDER_IDS = [
  "claude",
  "openrouter",
  "cloudflare",
  "nvidia-nim",
  "gemini",
  "codebuddy",
  "chatgpt",
] as const;

export const WEB_MIRROR_PROVIDER_IDS = ["claude", "gemini"] as const;
export type WebMirrorProviderId = (typeof WEB_MIRROR_PROVIDER_IDS)[number];

const FREE_MIRROR_PROVIDER_SET = new Set<string>(FREE_MIRROR_PROVIDER_IDS);
const WEB_MIRROR_PROVIDER_SET = new Set<string>(WEB_MIRROR_PROVIDER_IDS);

export function isFreeMirrorProviderId(id: string): boolean {
  return FREE_MIRROR_PROVIDER_SET.has(id);
}

export function isWebMirrorProviderId(id: string): id is WebMirrorProviderId {
  return WEB_MIRROR_PROVIDER_SET.has(id);
}

export const OPENROUTER_OAUTH_CALLBACK_PATH = "/oauth/openrouter/callback";

export function isOpenRouterOAuthCallbackPath(pathname: string): boolean {
  const normalized = pathname.trim().replace(/\/+$/, "") || "/";
  return normalized === OPENROUTER_OAUTH_CALLBACK_PATH;
}

const LEGACY_TOP_ALIASES: Record<string, { section: string; tab: string }> = {
  guide: { section: "hub", tab: "access" },
  usage: { section: "opencode", tab: "overview" },
  playground: { section: "hub", tab: "playground" },
  logs: { section: "opencode", tab: "diagnostics" },
  availability: { section: "opencode", tab: "quotas" },
};

export function readHashQuery(hash: string): Record<string, string> {
  const cleaned = hash.replace(/^#/, "");
  const qIdx = cleaned.indexOf("?");
  if (qIdx < 0) return {};
  const params = new URLSearchParams(cleaned.slice(qIdx + 1));
  const out: Record<string, string> = {};
  params.forEach((value, key) => {
    out[key] = value;
  });
  return out;
}

export function buildHash(
  section: string,
  tab: string,
  query?: Record<string, string | undefined>,
): string {
  const base = `#${section}/${tab}`;
  if (!query) return base;
  const params = new URLSearchParams();
  for (const [k, v] of Object.entries(query)) {
    if (v !== undefined && v !== "") {
      params.set(k, v);
    }
  }
  const qs = params.toString();
  return qs ? `${base}?${qs}` : base;
}

/**
 * Returns the canonical hash for legacy alias or redirected routes, or null
 * when the current hash already targets its resolved section and tab.
 */
export function canonicalizeRedirectHash(rawHash: string, parsed: ParsedRoute): string | null {
  if (!rawHash || rawHash === "#") return null;
  const trimmed = rawHash.startsWith("#") ? rawHash.slice(1) : rawHash;
  const qIdx = trimmed.indexOf("?");
  const pathPart = qIdx >= 0 ? trimmed.slice(0, qIdx) : trimmed;
  const slashIdx = pathPart.indexOf("/");
  const rawSection = slashIdx >= 0 ? pathPart.slice(0, slashIdx) : pathPart;
  const rawTab = slashIdx >= 0 ? pathPart.slice(slashIdx + 1) : "";
  const isRedirected = rawSection !== parsed.section || (rawTab !== "" && rawTab !== parsed.tab);
  if (!isRedirected) return null;
  const canonical = buildHash(parsed.section, parsed.tab, parsed.query);
  return rawHash !== canonical ? canonical : null;
}

export function parseDashboardHash(
  hash: string,
  modules: readonly RouteModuleMeta[],
): ParsedRoute {
  const cleaned = hash.replace(/^#/, "");
  const qIdx = cleaned.indexOf("?");
  const pathPart = qIdx >= 0 ? cleaned.slice(0, qIdx) : cleaned;
  const query = readHashQuery(hash);
  const parts = pathPart.split("/").filter(Boolean);
  const first = parts[0] ?? "hub";
  const second = parts[1];

  const legacyTop = LEGACY_TOP_ALIASES[first];
  if (legacyTop) {
    return { section: legacyTop.section, tab: legacyTop.tab, query };
  }

  if (first === "hub") {
    const resolvedTab = second && HUB_TABS.has(second) ? second : "overview";
    return { section: "hub", tab: resolvedTab, query };
  }

  if (first === "free") {
    const resolvedTab = second && FREE_TABS.has(second) ? second : "overview";
    if (resolvedTab === "mirror") {
      const targetProvider = query["provider"] ?? query["tab"];
      if (targetProvider && isFreeMirrorProviderId(targetProvider) && !query["provider"]) {
        return {
          section: "free",
          tab: "mirror",
          query: { ...query, provider: targetProvider },
        };
      }
    }
    return { section: "free", tab: resolvedTab, query };
  }

  if (first === "claude" && second === "pool") {
    return {
      section: "claude",
      tab: "mirror",
      query: { ...query, pool: query["pool"] ?? "1" },
    };
  }

  if (first === "cmdcode" && second === "logs") {
    return {
      section: "cmdcode",
      tab: "config",
      query: { ...query, focus: query["focus"] ?? "logs" },
    };
  }

  const mod = modules.find((m) => m.id === first);
  if (
    isFreeMirrorProviderId(first) &&
    second === "mirror" &&
    (!mod || !mod.tabs.some((tb) => tb.id === "mirror"))
  ) {
    return {
      section: "free",
      tab: "mirror",
      query: { ...query, provider: first },
    };
  }

  if (mod) {
    const mappedTab = second === "keys" && mod.tabs.some((tb) => tb.id === "accounts") ? "accounts" : second;
    const tabExists = Boolean(mappedTab && mod.tabs.some((tb) => tb.id === mappedTab));
    return {
      section: mod.id,
      tab: tabExists && mappedTab ? mappedTab : mod.defaultTab,
      query,
    };
  }

  return { section: "hub", tab: "overview", query };
}
