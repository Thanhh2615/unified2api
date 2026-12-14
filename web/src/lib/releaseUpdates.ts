import { ApiError } from "./api";
import { formatVersionBadge } from "./format";
import type {
  AdminHealthzResponse,
  ReleaseApplyResponse,
  ReleaseAsset,
  ReleaseChannel,
  UpstreamRepoStatus,
} from "../types/hub";

const DEFAULT_NOTES_LIMIT = 8000;
const CONFLICTING_AMD64_ARCH_TOKENS = [
  "arm64",
  "aarch64",
  "armv",
  "arm",
  "386",
  "i386",
  "i686",
  "x86",
  "win32",
] as const;

export function isSafeExternalUrl(url: string | undefined): url is string {
  const trimmed = (url ?? "").trim();
  if (!/^https?:\/\//i.test(trimmed)) return false;
  try {
    const parsed = new URL(trimmed);
    return (
      (parsed.protocol === "https:" || parsed.protocol === "http:") &&
      parsed.hostname.length > 0
    );
  } catch {
    return false;
  }
}

export function isUnstampedVersion(version: string | undefined): boolean {
  const norm = (version ?? "").trim().toLowerCase();
  return norm === "" || norm === "dev" || norm.startsWith("dev-") || norm.startsWith("dev.");
}

function isArchBoundary(ch: string | undefined): boolean {
  return ch === undefined || ch === "-" || ch === "_" || ch === "." || ch === " " || ch === "/";
}

function containsArchSegment(lowerName: string, token: string): boolean {
  let offset = 0;
  while (offset < lowerName.length) {
    const idx = lowerName.indexOf(token, offset);
    if (idx < 0) return false;
    const before = idx > 0 ? lowerName[idx - 1] : undefined;
    const after = idx + token.length < lowerName.length ? lowerName[idx + token.length] : undefined;
    if (isArchBoundary(before) && isArchBoundary(after)) {
      return true;
    }
    offset = idx + 1;
  }
  return false;
}

function hasConflictingArch(lowerName: string, targetArch: string): boolean {
  const stripped = lowerName.replaceAll("x86_64", "");
  const allArchTokens: readonly string[] =
    targetArch === "amd64"
      ? CONFLICTING_AMD64_ARCH_TOKENS
      : ["amd64", "x64", "arm64", "aarch64", "armv", "arm", "386", "i386", "i686", "x86", "win32"];

  for (const tok of allArchTokens) {
    if (tok === targetArch) continue;
    if (containsArchSegment(stripped, tok)) {
      return true;
    }
  }
  return false;
}

export function pickPrimaryAsset(
  assets: readonly ReleaseAsset[] | undefined,
  os = "windows",
  arch = "amd64",
): ReleaseAsset | null {
  if (!assets || assets.length === 0) return null;
  const targetOs = os.trim().toLowerCase();
  const targetArch = arch.trim().toLowerCase();
  const archTokens =
    targetArch === "amd64" ? ["amd64", "x86_64", "x64"] : [targetArch];

  const isChecksumFile = (name: string) =>
    name === "sha256sums.txt" || name.endsWith(".sha256") || name.endsWith(".sig");

  let osFallback: ReleaseAsset | null = null;
  for (const asset of assets) {
    const lower = asset.name.trim().toLowerCase();
    if (!lower || isChecksumFile(lower)) continue;
    if (targetOs === "windows" && !lower.endsWith(".exe")) continue;
    if (!lower.includes(targetOs)) continue;
    if (archTokens.some((tok) => lower.includes(tok))) {
      return asset;
    }
    if (!osFallback && !hasConflictingArch(lower, targetArch)) {
      osFallback = asset;
    }
  }
  return osFallback;
}

export function formatReleaseNotes(
  notes: string | undefined,
  limit = DEFAULT_NOTES_LIMIT,
): string {
  const normalized = (notes ?? "").replace(/\r\n?/g, "\n").trim();
  if (normalized === "") return "";
  if (limit <= 0 || normalized.length <= limit) return normalized;
  return `${normalized.slice(0, limit)}…`;
}

export function isApplyAvailable(
  item: UpstreamRepoStatus | null | undefined,
  channel: ReleaseChannel | undefined,
  currentVersion?: string,
): boolean {
  if (!item || channel !== "production") return false;
  if (item.check_failed || !item.update_available || !item.apply_supported) return false;
  const effectiveVersion = currentVersion ?? item.embedded_version;
  if (isUnstampedVersion(effectiveVersion)) return false;
  return true;
}

export type ReleaseStatusKind = "failed" | "update" | "unstamped" | "upToDate";

export function deriveReleaseStatus(
  item: UpstreamRepoStatus | null | undefined,
  unstamped: boolean,
): { kind: ReleaseStatusKind; tone: "ok" | "warn" | "bad" } {
  if (item?.check_failed) {
    return { kind: "failed", tone: "bad" };
  }
  if (item?.update_available) {
    return { kind: "update", tone: "warn" };
  }
  if (unstamped) {
    return { kind: "unstamped", tone: "warn" };
  }
  return { kind: "upToDate", tone: "ok" };
}

export type ReleaseApplyOutcome =
  | { phase: "manual"; version: string }
  | { phase: "restarting"; version: string }
  | { phase: "manualRestart"; version: string }
  | { phase: "failed"; code: string };

export function resolveReleaseApplyOutcome(
  res: ReleaseApplyResponse,
  fallbackVersion: string,
): ReleaseApplyOutcome {
  const version = (res.version || fallbackVersion).trim();
  if (res.manual) {
    return { phase: "manual", version };
  }
  if (res.applied) {
    if (res.restarting) {
      return { phase: "restarting", version };
    }
    return { phase: "manualRestart", version };
  }
  return { phase: "failed", code: "apply_incomplete" };
}

export type ReleaseApplyErrorOutcome =
  | { phase: "manualRestart"; version: string }
  | { phase: "failed"; code: string; message: string };

export function resolveReleaseApplyError(
  err: unknown,
  fallbackVersion: string,
  fallbackMessage: string,
): ReleaseApplyErrorOutcome {
  if (err instanceof ApiError) {
    if (err.code === "update_restart_pending") {
      return { phase: "manualRestart", version: fallbackVersion.trim() };
    }
    return { phase: "failed", code: err.code, message: err.message };
  }
  return {
    phase: "failed",
    code: "network_error",
    message: err instanceof Error ? err.message : fallbackMessage,
  };
}

export function isRestartedToExpectedVersion(
  health: Partial<AdminHealthzResponse> | null | undefined,
  expectedVersion: string,
  previousVersion: string,
): boolean {
  if (!health || health.status !== "ok") return false;
  const rawLive = typeof health.version === "string" ? health.version.trim() : "";
  if (rawLive === "" || isUnstampedVersion(rawLive)) return false;

  const liveVersion = formatVersionBadge(rawLive).toLowerCase();
  const normalizedExpected = formatVersionBadge(expectedVersion).toLowerCase();
  const normalizedPrevious = formatVersionBadge(previousVersion).toLowerCase();
  if (liveVersion === normalizedExpected) return true;
  if (!isUnstampedVersion(previousVersion) && liveVersion !== normalizedPrevious) {
    return true;
  }
  return false;
}

export interface RestartHealthPollOptions {
  expectedVersion: string;
  previousVersion: string;
  intervalMs?: number;
  timeoutMs?: number;
  requestTimeoutMs?: number;
  fetchImpl?: typeof fetch;
  now?: () => number;
  onApplied: (liveVersion: string) => void;
  onTimeout: () => void;
}

/**
 * Sequentially polls same-origin GET /api/hub/healthz until the restarted binary
 * reports the updated stamped version or the overall timeout elapses.
 * Returns a stop() function that cancels timers and aborts any in-flight fetch.
 */
export function startRestartHealthPoll(opts: RestartHealthPollOptions): () => void {
  const intervalMs = opts.intervalMs ?? 2000;
  const timeoutMs = opts.timeoutMs ?? 60000;
  const requestTimeoutMs = opts.requestTimeoutMs ?? Math.min(intervalMs, 5000);
  const fetchFn = opts.fetchImpl ?? globalThis.fetch;
  const nowFn = opts.now ?? Date.now;
  const startedAt = nowFn();

  let stopped = false;
  let timerId: ReturnType<typeof setTimeout> | null = null;
  let activeController: AbortController | null = null;

  const stop = () => {
    stopped = true;
    if (timerId !== null) {
      clearTimeout(timerId);
      timerId = null;
    }
    if (activeController !== null) {
      activeController.abort();
      activeController = null;
    }
  };

  const scheduleNext = () => {
    if (stopped) return;
    const elapsed = nowFn() - startedAt;
    if (elapsed >= timeoutMs) {
      stop();
      opts.onTimeout();
      return;
    }
    const waitMs = Math.min(intervalMs, Math.max(0, timeoutMs - elapsed));
    timerId = setTimeout(() => {
      timerId = null;
      void tick();
    }, waitMs);
  };

  const tick = async () => {
    if (stopped) return;
    if (nowFn() - startedAt >= timeoutMs) {
      stop();
      opts.onTimeout();
      return;
    }

    const controller = new AbortController();
    activeController = controller;
    const reqTimer = setTimeout(() => controller.abort(), requestTimeoutMs);

    try {
      const res = await fetchFn("/api/hub/healthz", {
        cache: "no-store",
        credentials: "same-origin",
        signal: controller.signal,
      });
      if (stopped) return;
      if (res.ok) {
        const data = (await res.json()) as Partial<AdminHealthzResponse>;
        if (stopped) return;
        if (
          isRestartedToExpectedVersion(
            data,
            opts.expectedVersion,
            opts.previousVersion,
          )
        ) {
          stop();
          opts.onApplied(
            typeof data.version === "string" && data.version.trim() !== ""
              ? data.version.trim()
              : opts.expectedVersion,
          );
          return;
        }
      }
    } catch {
      // Expected while the service process is exiting or restarting.
    } finally {
      clearTimeout(reqTimer);
      if (activeController === controller) {
        activeController = null;
      }
    }

    scheduleNext();
  };

  scheduleNext();
  return stop;
}

export function isRestartedToNewBoot(
  health: Partial<AdminHealthzResponse> | null | undefined,
  previousBootId: string,
): boolean {
  if (!health || health.status !== "ok") return false;
  const liveBoot = typeof health.boot_id === "string" ? health.boot_id.trim() : "";
  if (liveBoot === "") return false;
  const prev = previousBootId.trim();
  if (prev !== "" && liveBoot === prev) return false;
  return true;
}

export interface BootRestartPollOptions {
  previousBootId: string;
  intervalMs?: number;
  timeoutMs?: number;
  requestTimeoutMs?: number;
  fetchImpl?: typeof fetch;
  now?: () => number;
  onRestarted: (newBootId: string) => void;
  onTimeout: () => void;
}

/**
 * Sequentially polls same-origin GET /api/hub/healthz until a new process boot_id
 * responds with status "ok" or the overall timeout elapses.
 */
export function startBootRestartPoll(opts: BootRestartPollOptions): () => void {
  const intervalMs = opts.intervalMs ?? 1500;
  const timeoutMs = opts.timeoutMs ?? 45000;
  const requestTimeoutMs = opts.requestTimeoutMs ?? Math.min(intervalMs, 5000);
  const fetchFn = opts.fetchImpl ?? globalThis.fetch;
  const nowFn = opts.now ?? Date.now;
  const startedAt = nowFn();

  let stopped = false;
  let timerId: ReturnType<typeof setTimeout> | null = null;
  let activeController: AbortController | null = null;

  const stop = () => {
    stopped = true;
    if (timerId !== null) {
      clearTimeout(timerId);
      timerId = null;
    }
    if (activeController !== null) {
      activeController.abort();
      activeController = null;
    }
  };

  const scheduleNext = () => {
    if (stopped) return;
    const elapsed = nowFn() - startedAt;
    if (elapsed >= timeoutMs) {
      stop();
      opts.onTimeout();
      return;
    }
    const waitMs = Math.min(intervalMs, Math.max(0, timeoutMs - elapsed));
    timerId = setTimeout(() => {
      timerId = null;
      void tick();
    }, waitMs);
  };

  const tick = async () => {
    if (stopped) return;
    if (nowFn() - startedAt >= timeoutMs) {
      stop();
      opts.onTimeout();
      return;
    }

    const controller = new AbortController();
    activeController = controller;
    const reqTimer = setTimeout(() => controller.abort(), requestTimeoutMs);

    try {
      const res = await fetchFn("/api/hub/healthz", {
        cache: "no-store",
        credentials: "same-origin",
        signal: controller.signal,
      });
      if (stopped) return;
      if (res.ok) {
        const data = (await res.json()) as Partial<AdminHealthzResponse>;
        if (stopped) return;
        if (isRestartedToNewBoot(data, opts.previousBootId)) {
          stop();
          opts.onRestarted(typeof data.boot_id === "string" ? data.boot_id.trim() : "");
          return;
        }
      }
    } catch {
      // Expected while the service process is exiting or restarting.
    } finally {
      clearTimeout(reqTimer);
      if (activeController === controller) {
        activeController = null;
      }
    }

    scheduleNext();
  };

  scheduleNext();
  return stop;
}
