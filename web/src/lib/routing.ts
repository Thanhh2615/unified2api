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

const HUB_TABS = new Set(["overview", "keys", "playground", "access", "settings"]);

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

  if (first === "claude" && second === "pool") {
    return {
      section: "claude",
      tab: "mirror",
      query: { ...query, pool: query["pool"] ?? "1" },
    };
  }

  const mod = modules.find((m) => m.id === first);
  if (mod) {
    const tabExists = Boolean(second && mod.tabs.some((tb) => tb.id === second));
    return {
      section: mod.id,
      tab: tabExists && second ? second : mod.defaultTab,
      query,
    };
  }

  return { section: "hub", tab: "overview", query };
}
