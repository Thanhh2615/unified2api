import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AccountDetailModal } from "../components/AccountDetailModal";
import { nextClaudeQuotaResetMs } from "../helpers";
import type { ClaudeAccount } from "../types";

interface EffectEntry {
  deps: readonly unknown[] | undefined;
  cleanup: void | (() => void);
}

const stateSlots: unknown[] = [];
const effectEntries: EffectEntry[] = [];
let cursor = 0;
let effectCursor = 0;
let pendingFlush: Array<() => void> = [];

function depsChanged(prev: readonly unknown[] | undefined, next: readonly unknown[] | undefined): boolean {
  if (!prev || !next) return true;
  if (prev.length !== next.length) return true;
  return next.some((v, idx) => !Object.is(v, prev[idx]));
}

vi.mock("react", async (importOriginal) => {
  const original = await importOriginal<typeof import("react")>();
  return {
    ...original,
    useState: (initial: unknown) => {
      const slot = cursor++;
      if (!(slot in stateSlots)) {
        stateSlots[slot] = typeof initial === "function" ? (initial as () => unknown)() : initial;
      }
      return [
        stateSlots[slot],
        (next: unknown) => {
          stateSlots[slot] = typeof next === "function" ? (next as (prev: unknown) => unknown)(stateSlots[slot]) : next;
        },
      ];
    },
    useMemo: (compute: () => unknown) => compute(),
    useCallback: (cb: unknown) => cb,
    useEffect: (effect: () => void | (() => void), deps?: readonly unknown[]) => {
      const slot = effectCursor++;
      const existing = effectEntries[slot];
      if (!existing || depsChanged(existing.deps, deps)) {
        pendingFlush.push(() => {
          if (typeof existing?.cleanup === "function") {
            existing.cleanup();
          }
          const cleanup = effect();
          effectEntries[slot] = { deps, cleanup };
        });
      }
    },
  };
});

vi.mock("../../../i18n", () => ({
  useI18n: () => ({ locale: "en", t: (key: string) => key }),
}));

vi.mock("../api", () => ({
  claudeApi: {
    getUsage: vi.fn(async () => ({
      usage: {
        summary: { requests: 0, errors: 0, input_tokens: 0, output_tokens: 0, thinking_tokens: 0 },
        groups: [],
        endpoints: [],
      },
    })),
  },
}));

function renderModal(account: ClaudeAccount | null) {
  cursor = 0;
  effectCursor = 0;
  pendingFlush = [];
  const tree = AccountDetailModal({ account, onClose: vi.fn() });
  const queue = pendingFlush.splice(0);
  for (const run of queue) run();
  return tree;
}

function collectText(node: React.ReactNode): string[] {
  if (typeof node === "string" || typeof node === "number") return [String(node)];
  if (Array.isArray(node)) return node.flatMap(collectText);
  if (!React.isValidElement<Record<string, unknown>>(node)) return [];
  if (typeof node.type === "function" && node.type.name === "UsageDetailRow") {
    return collectText((node.type as (props: Record<string, unknown>) => React.ReactNode)(node.props));
  }
  const own = Object.values(node.props).flatMap((v) =>
    typeof v === "string" || typeof v === "number" || React.isValidElement(v) || Array.isArray(v) ? collectText(v) : [],
  );
  return own;
}

function makeTestAccount(
  email: string,
  windows: NonNullable<ClaudeAccount["usage"]>["windows"],
): ClaudeAccount {
  return {
    email,
    status: "active",
    org_uuid: "org-test",
    subscription_plan: "claude_pro",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-16T09:00:00Z",
    models: [],
    usage: { windows },
  };
}

describe("Claude quota automatic time reset", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(Date.UTC(2026, 11, 16, 10, 0, 0));
  });

  afterEach(() => {
    for (const entry of effectEntries) {
      if (typeof entry?.cleanup === "function") entry.cleanup();
    }
    effectEntries.length = 0;
    stateSlots.length = 0;
    pendingFlush = [];
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  it("finds earliest future reset across seconds and milliseconds windows", () => {
    const nowMs = Date.UTC(2026, 11, 16, 10, 0, 0);
    const pastSec = Math.floor((nowMs - 30_000) / 1000);
    const futureSoonMs = nowMs + 12_000;
    const futureLaterSec = Math.floor((nowMs + 120_000) / 1000);

    const accounts: ClaudeAccount[] = [
      makeTestAccount("a@example.com", {
        "5h": { status: "active", resets_at: pastSec, utilization: 0.9 },
        "7d": { status: "active", resets_at: futureLaterSec, utilization: 0.4 },
      }),
      makeTestAccount("b@example.com", {
        "5h": { status: "active", resets_at: futureSoonMs, utilization: 0.5 },
      }),
    ];

    expect(nextClaudeQuotaResetMs(accounts, nowMs)).toBe(futureSoonMs);
    expect(nextClaudeQuotaResetMs([accounts[0]!], nowMs)).toBe(futureLaterSec * 1000);
    expect(nextClaudeQuotaResetMs([], nowMs)).toBeNull();
  });

  it("updates AccountDetailModal from active utilization to pending reset once resets_at passes", () => {
    const baseMs = Date.now();
    const account = makeTestAccount("quota@example.com", {
      "5h": { status: "active", resets_at: Math.floor((baseMs + 10_000) / 1000), utilization: 0.85 },
      "7d": { status: "active", resets_at: Math.floor((baseMs + 3_600_000) / 1000), utilization: 0.25 },
    });

    const initialTexts = collectText(renderModal(account)).join(" ");
    expect(initialTexts).toContain("85.0%");
    expect(initialTexts).not.toContain("claude.accounts.pendingReset");

    vi.advanceTimersByTime(10_100);

    const refreshedTexts = collectText(renderModal(account)).join(" ");
    expect(refreshedTexts).toContain("0.0%");
    expect(refreshedTexts).toContain("claude.accounts.pendingReset");
  });
});
