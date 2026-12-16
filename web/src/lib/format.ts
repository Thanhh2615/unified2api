export function formatNumber(value: number | undefined | null, locale = "vi-VN"): string {
  if (value === undefined || value === null || !Number.isFinite(value)) return "0";
  return new Intl.NumberFormat(locale).format(value);
}

export function formatCompact(value: number | undefined | null, locale = "vi-VN"): string {
  if (value === undefined || value === null || !Number.isFinite(value)) return "0";
  return new Intl.NumberFormat(locale, {
    notation: "compact",
    maximumFractionDigits: 1,
  }).format(value);
}

export function formatDurationMs(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms) || ms <= 0) return "—";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(2)} s`;
}

export function formatDurationSeconds(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || !Number.isFinite(ms) || ms <= 0) return "—";
  return `${(ms / 1000).toFixed(2)} s`;
}

export function formatPercent(ratio: number | undefined | null, isFraction = true): string {
  if (ratio === undefined || ratio === null || !Number.isFinite(ratio)) return "—";
  const pct = isFraction ? ratio * 100 : ratio;
  return `${pct.toFixed(1)}%`;
}

export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || !Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB"];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx += 1;
  }
  return `${val.toFixed(idx === 0 ? 0 : 1)} ${units[idx] ?? "B"}`;
}

export function isZeroGoTime(iso: string | number | undefined | null): boolean {
  if (iso === undefined || iso === null || iso === "") return true;
  if (typeof iso === "number") {
    if (!Number.isFinite(iso) || iso <= 0) return true;
    const d = new Date(iso * 1000);
    return Number.isNaN(d.getTime()) || d.getUTCFullYear() <= 1;
  }
  const trimmed = iso.trim();
  if (trimmed === "" || trimmed.startsWith("0001-01-01") || trimmed.startsWith("0000-00-00")) {
    return true;
  }
  const d = new Date(trimmed);
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() <= 1;
}

function toValidDate(iso: string | number | undefined | null): Date | null {
  if (isZeroGoTime(iso)) return null;
  const d = typeof iso === "number" ? new Date(iso * 1000) : new Date(String(iso));
  if (Number.isNaN(d.getTime()) || d.getUTCFullYear() <= 1) return null;
  return d;
}

export function formatDateTime(iso: string | number | undefined | null, locale = "vi-VN"): string {
  const d = toValidDate(iso);
  if (!d) return "—";
  return d.toLocaleString(locale, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

export function formatShortDate(iso: string | number | undefined | null, locale = "vi-VN"): string {
  const d = toValidDate(iso);
  if (!d) return "—";
  return d.toLocaleString(locale, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

export function formatTimeOnly(iso: string | number | undefined | null, locale = "vi-VN"): string {
  const d = toValidDate(iso);
  if (!d) return "—";
  return d.toLocaleTimeString(locale, {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

export function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "0s";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = Math.floor(seconds % 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

export function formatSurvived(
  iso: string | undefined | null,
  labels: { d: string; h: string; m: string; s: string },
  nowMs = Date.now(),
): string {
  if (isZeroGoTime(iso) || typeof iso !== "string") return "—";
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return "—";
  const sec = Math.max(0, Math.floor((nowMs - parsed) / 1000));
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}${labels.d} ${h}${labels.h}`;
  if (h > 0) return `${h}${labels.h} ${m}${labels.m}`;
  if (m > 0) return `${m}${labels.m}`;
  return `${sec}${labels.s}`;
}

export function formatVersionBadge(version: string | undefined): string {
  const trimmed = (version ?? "").trim();
  if (trimmed === "" || trimmed.toLowerCase() === "dev") return "dev";
  if (trimmed.toLowerCase().startsWith("dev")) return trimmed;
  if (trimmed.startsWith("v") || trimmed.startsWith("V")) {
    return `v${trimmed.slice(1)}`;
  }
  return `v${trimmed}`;
}

export function shortCommit(sha: string | undefined, len = 7): string {
  const trimmed = (sha ?? "").trim();
  if (!trimmed) return "";
  return trimmed.slice(0, Math.max(1, len));
}

export function formatProxyDisplay(raw: string): string {
  return raw
    .replace(/:\/\/%2a%2a%2a@/gi, "://***@")
    .replace(/:\/\/\[redacted\]@/gi, "://***@");
}

export function isMaskedProxyUrl(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  return /:\/\/(?:\*\*\*|%2a%2a%2a|\[redacted\])(?:@|:)/i.test(trimmed);
}

export function normalizeProxyMatchUrl(raw: string): string {
  let clean = raw.trim();
  if (!clean) return "";
  if (clean.toLowerCase().startsWith("pool+")) {
    clean = clean.slice(5).trim();
  }
  if (clean.toLowerCase().endsWith("#pool")) {
    clean = clean.slice(0, -5).trim();
  }
  clean = formatProxyDisplay(clean)
    .replace(/^(https?|socks5h?|socks):\/\//i, (m) => m.toLowerCase())
    .replace(/^socks(?:5)?:\/\//i, "socks5h://");
  return clean;
}

export function findUniqueProxyMatch<T extends { url: string; masked_url?: string }>(raw: string, proxies: readonly T[]): T | undefined {
  const normalized = normalizeProxyMatchUrl(raw);
  if (!normalized) return undefined;
  const matches = proxies.filter((proxy) =>
    [proxy.url, proxy.masked_url ?? ""].some((value) => normalizeProxyMatchUrl(value) === normalized),
  );
  return matches.length === 1 ? matches[0] : undefined;
}

export function copyText(text: string): Promise<boolean> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    return navigator.clipboard.writeText(text).then(
      () => true,
      () => false,
    );
  }
  return Promise.resolve(false);
}

export type MarkdownInlineToken =
  | { type: "text"; value: string }
  | { type: "code"; value: string }
  | { type: "bold"; value: string }
  | { type: "link"; label: string; href: string }
  | { type: "br" };

export type MarkdownBlock =
  | { type: "codeblock"; lang: string; code: string }
  | { type: "paragraph"; tokens: MarkdownInlineToken[] };

function isSafeHttpUrl(raw: string): boolean {
  const trimmed = raw.trim();
  if (!/^https?:\/\//i.test(trimmed)) return false;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

function pushTextToken(tokens: MarkdownInlineToken[], value: string): void {
  if (!value) return;
  const last = tokens[tokens.length - 1];
  if (last && last.type === "text") {
    last.value += value;
  } else {
    tokens.push({ type: "text", value });
  }
}

function parseInlineTokens(segment: string): MarkdownInlineToken[] {
  const tokens: MarkdownInlineToken[] = [];
  const pattern = /(`[^`\n]+`)|(\[[^\]\n]+\]\([^)\s\n]+\))|(\*\*[^*\n]+\*\*)|(\n)/g;
  let lastIndex = 0;

  for (const match of segment.matchAll(pattern)) {
    const idx = match.index ?? 0;
    if (idx > lastIndex) {
      pushTextToken(tokens, segment.slice(lastIndex, idx));
    }

    const full = match[0];
    if (match[1]) {
      tokens.push({ type: "code", value: full.slice(1, -1) });
    } else if (match[2]) {
      const sep = full.indexOf("](");
      const label = full.slice(1, sep);
      const href = full.slice(sep + 2, -1);
      if (isSafeHttpUrl(href)) {
        tokens.push({ type: "link", label, href });
      } else {
        pushTextToken(tokens, full);
      }
    } else if (match[3]) {
      tokens.push({ type: "bold", value: full.slice(2, -2) });
    } else if (match[4]) {
      tokens.push({ type: "br" });
    }

    lastIndex = idx + full.length;
  }

  if (lastIndex < segment.length) {
    pushTextToken(tokens, segment.slice(lastIndex));
  }
  return tokens;
}

function pushParagraphs(out: MarkdownBlock[], prose: string): void {
  const chunks = prose.split(/\n{2,}/);
  for (const rawChunk of chunks) {
    const trimmed = rawChunk.replace(/^\n+|\n+$/g, "");
    if (!trimmed) continue;
    const tokens = parseInlineTokens(trimmed);
    if (tokens.length > 0) {
      out.push({ type: "paragraph", tokens });
    }
  }
}

export function parseMarkdownBlocks(text: string): MarkdownBlock[] {
  if (!text) return [];
  const normalized = text.replace(/\r\n?/g, "\n");
  const blocks: MarkdownBlock[] = [];
  const fenceRe = /```([A-Za-z0-9_+-]*)[ \t]*\n?([\s\S]*?)```/g;
  let lastIndex = 0;

  for (const match of normalized.matchAll(fenceRe)) {
    const idx = match.index ?? 0;
    if (idx > lastIndex) {
      pushParagraphs(blocks, normalized.slice(lastIndex, idx));
    }
    const lang = (match[1] ?? "").trim();
    const code = (match[2] ?? "").replace(/\n$/, "");
    blocks.push({ type: "codeblock", lang, code });
    lastIndex = idx + match[0].length;
  }

  if (lastIndex < normalized.length) {
    pushParagraphs(blocks, normalized.slice(lastIndex));
  }
  return blocks;
}

const KNOWN_CLAUDE_PLANS: Record<string, string> = {
  claude_free: "Free",
  claude_pro: "Pro",
  claude_max: "Max",
  claude_max_5x: "Max 5x",
  claude_max_20x: "Max 20x",
  claude_team: "Team",
  claude_enterprise: "Enterprise",
  api_team: "API Team",
};

const CLAUDE_PLAN_ACRONYMS = new Set(["api", "ai", "pro", "max"]);

export function formatClaudePlan(plan: string | undefined | null, unknownLabel = "—"): string {
  const raw = (plan ?? "").trim();
  if (!raw) return unknownLabel;
  const lower = raw.toLowerCase();
  if (KNOWN_CLAUDE_PLANS[lower]) return KNOWN_CLAUDE_PLANS[lower];

  const tokens = lower.split(/[_\s-]+/).filter(Boolean);
  const trimmed = tokens.length > 1 && tokens[0] === "claude" ? tokens.slice(1) : tokens;
  return trimmed
    .map((tok) => {
      if (tok === "api") return "API";
      if (/^\d+x$/i.test(tok)) return tok.toLowerCase();
      if (CLAUDE_PLAN_ACRONYMS.has(tok) && tok.length <= 2) return tok.toUpperCase();
      return tok.charAt(0).toUpperCase() + tok.slice(1);
    })
    .join(" ");
}
