import { describe, expect, it } from "vitest";
import {
  formatUnassignedLabel,
  planProxyAssignmentPreview,
  type ProxyAssignAccountItem,
} from "../proxyAssign";
import type { SharedProxyProfile } from "../types";

const makeProxy = (
  id: string,
  overrides: Partial<SharedProxyProfile> = {},
): SharedProxyProfile => ({
  id,
  name: id.toUpperCase(),
  url: `http://10.0.0.1:8080`,
  masked_url: `http://10.0.0.1:8080`,
  enabled: true,
  paused: false,
  assigned_count: 0,
  ...overrides,
});

const makeAccount = (
  providerId: ProxyAssignAccountItem["providerId"],
  accountId: string,
  currentProxyId = "",
): ProxyAssignAccountItem => ({
  providerId,
  accountId,
  accountName: `${providerId}-${accountId}`,
  currentProxyId,
  currentProxyName: currentProxyId ? currentProxyId.toUpperCase() : "",
});

describe("planProxyAssignmentPreview", () => {
  it("one_to_one prefers empty proxies and keeps excess accounts untouched", () => {
    const accounts = [
      makeAccount("gemini", "1"),
      makeAccount("gemini", "2"),
      makeAccount("gemini", "3"),
    ];
    const proxies = [
      makeProxy("px-busy", { assigned_count: 2 }),
      makeProxy("px-empty", { assigned_count: 0 }),
    ];

    const res = planProxyAssignmentPreview(accounts, proxies, {
      mode: "one_to_one",
      onlyUnassigned: true,
      skipUnhealthy: true,
    });

    expect(res.plannedCount).toBe(2);
    expect(res.skippedCount).toBe(1);
    expect(res.items[0]?.newProxyId).toBe("px-empty");
    expect(res.items[1]?.newProxyId).toBe("px-busy");
    expect(res.items[2]?.status).toBe("skipped");
    expect(res.items[2]?.reason).toBe("no_proxy_left");
    expect(res.items[2]?.newProxyId).toBe("");
  });

  it("balanced uses least-loaded with input-order tie-breaking", () => {
    const accounts = [
      makeAccount("nvidia-nim", "k1"),
      makeAccount("nvidia-nim", "k2"),
      makeAccount("nvidia-nim", "k3"),
      makeAccount("nvidia-nim", "k4"),
    ];
    const proxies = [
      makeProxy("px-a", { assigned_count: 2 }),
      makeProxy("px-b", { assigned_count: 1 }),
      makeProxy("px-c", { assigned_count: 1 }),
    ];

    const res = planProxyAssignmentPreview(accounts, proxies, {
      mode: "balanced",
    });

    expect(res.items.map((i) => i.newProxyId)).toEqual(["px-b", "px-c", "px-a", "px-b"]);
    expect(res.proxyLoadsAfter).toEqual({ "px-a": 3, "px-b": 3, "px-c": 2 });
  });

  it("single assigns all eligible targets and warns when Gemini accounts per proxy exceed 3", () => {
    const accounts = [
      makeAccount("gemini", "1"),
      makeAccount("gemini", "2"),
      makeAccount("gemini", "3"),
      makeAccount("gemini", "4"),
      makeAccount("claude", "a@example.com", "px-old"),
    ];
    const proxies = [
      makeProxy("px-1", { assigned_count: 0 }),
      makeProxy("px-2", { assigned_count: 1 }),
    ];

    const res = planProxyAssignmentPreview(accounts, proxies, {
      mode: "single",
      targetProxyId: "px-1",
      onlyUnassigned: true,
    });

    expect(res.plannedCount).toBe(4);
    expect(res.skippedCount).toBe(1);
    expect(res.items[4]?.status).toBe("skipped");
    expect(res.items[4]?.reason).toBe("already_assigned");
    expect(res.geminiOverloadWarnings).toEqual([
      { proxyId: "px-1", proxyName: "PX-1", geminiCountAfter: 4 },
    ]);
  });

  it("unassign ignores onlyUnassigned and labels Gemini based on Gemini pool presence", () => {
    const accounts = [
      makeAccount("gemini", "1", "px-1"),
      makeAccount("claude", "b@example.com", "px-1"),
      makeAccount("nvidia-nim", "k1", ""),
    ];
    const proxies = [makeProxy("px-1", { assigned_count: 2 })];

    const resWithPool = planProxyAssignmentPreview(
      accounts,
      proxies,
      {
        mode: "unassign",
        onlyUnassigned: true,
        geminiPoolHasProxies: true,
      },
      "vi",
    );

    expect(resWithPool.plannedCount).toBe(2);
    expect(resWithPool.skippedCount).toBe(1);
    expect(resWithPool.items[0]?.status).toBe("planned");
    expect(resWithPool.items[0]?.newProxyLabel).toBe("Tự động chọn (pool)");
    expect(resWithPool.items[1]?.status).toBe("planned");
    expect(resWithPool.items[1]?.newProxyLabel).toBe("Direct");
    expect(resWithPool.items[2]?.status).toBe("skipped");
    expect(resWithPool.items[2]?.reason).toBe("already_unassigned");

    expect(formatUnassignedLabel("gemini", false, "vi")).toBe("Direct");
    expect(formatUnassignedLabel("gemini", true, "en")).toBe("Auto-pick (pool)");
  });

  it("skips unhealthy proxies and deduplicates targets preserving first-seen order", () => {
    const accounts = [
      makeAccount("openrouter", "k1"),
      makeAccount("openrouter", "k1"),
      makeAccount("cloudflare", "k1"),
    ];
    const proxies = [
      makeProxy("px-disabled", { enabled: false }),
      makeProxy("px-paused", { paused: true }),
      makeProxy("px-failed", { consecutive_failures: 2 }),
      makeProxy("px-good", { enabled: true }),
    ];

    const res = planProxyAssignmentPreview(accounts, proxies, {
      mode: "one_to_one",
      skipUnhealthy: true,
    });

    expect(res.deduplicatedCount).toBe(1);
    expect(res.items).toHaveLength(2);
    expect(res.items[0]?.newProxyId).toBe("px-good");
    expect(res.items[1]?.status).toBe("skipped");
    expect(res.items[1]?.reason).toBe("no_proxy_left");
  });

  it("never assigns trashed proxies even when skipUnhealthy is false or targeted directly", () => {
    const accounts = [makeAccount("codebuddy", "cb-1")];
    const proxies = [
      makeProxy("px-trash", { enabled: true, paused: false, trashed: true }),
    ];

    const oneToOne = planProxyAssignmentPreview(accounts, proxies, {
      mode: "one_to_one",
      skipUnhealthy: false,
    });
    expect(oneToOne.plannedCount).toBe(0);
    expect(oneToOne.items[0]?.status).toBe("skipped");

    const single = planProxyAssignmentPreview(accounts, proxies, {
      mode: "single",
      targetProxyId: "px-trash",
      skipUnhealthy: false,
    });
    expect(single.plannedCount).toBe(0);
    expect(single.items[0]?.status).toBe("skipped");
  });
});
