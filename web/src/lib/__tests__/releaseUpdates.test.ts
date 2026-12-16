import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "../../i18n";
import { ReleaseUpdateModal } from "../../components/ReleaseUpdateModal";
import { ProcessRestartModal } from "../../components/ProcessRestartModal";
import { ApiError } from "../api";
import {
  deriveReleaseStatus,
  formatReleaseNotes,
  isApplyAvailable,
  isRestartedToExpectedVersion,
  isRestartedToNewBoot,
  isSafeExternalUrl,
  isUnstampedVersion,
  pickPrimaryAsset,
  resolveReleaseApplyError,
  resolveReleaseApplyOutcome,
  startBootRestartPoll,
  startRestartHealthPoll,
} from "../releaseUpdates";
import type {
  ReleaseAsset,
  UpstreamRepoStatus,
  UpstreamUpdatesSnapshot,
} from "../../types/hub";

const sampleAssets: ReleaseAsset[] = [
  {
    name: "unified2api-linux-amd64",
    url: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-linux-amd64",
    size: 10_000_000,
  },
  {
    name: "unified2api-windows-amd64.exe",
    url: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-amd64.exe",
    size: 14_500_000,
    digest: "sha256:abcdef",
  },
  {
    name: "SHA256SUMS.txt",
    url: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/SHA256SUMS.txt",
    size: 120,
  },
];

const baseItem: UpstreamRepoStatus = {
  provider_id: "app",
  provider_name: "Unified2API",
  repo: "Thanhh2615/unified2api",
  repo_url: "https://github.com/Thanhh2615/unified2api",
  release_url: "https://github.com/Thanhh2615/unified2api/releases/tag/v1.2.0",
  branch: "main",
  embedded_version: "v1.1.0",
  embedded_commit: "",
  latest_version: "v1.2.0",
  release_name: "Unified2API v1.2.0",
  release_notes: "Added release channel self-update.",
  published_at: "2026-12-12T10:00:00Z",
  update_available: true,
  check_failed: false,
  checked_at: "2026-12-12T10:00:00Z",
  assets: sampleAssets,
  apply_supported: true,
};

afterEach(() => {
  vi.useRealTimers();
});

describe("releaseUpdates helpers", () => {
  it("picks primary Windows amd64 executable and rejects conflicting architectures", () => {
    expect(pickPrimaryAsset(sampleAssets, "windows", "amd64")?.name).toBe(
      "unified2api-windows-amd64.exe",
    );
    expect(pickPrimaryAsset(sampleAssets, "linux", "amd64")?.name).toBe(
      "unified2api-linux-amd64",
    );
    expect(pickPrimaryAsset([sampleAssets[2]!], "windows", "amd64")).toBeNull();
    expect(pickPrimaryAsset([], "windows", "amd64")).toBeNull();
    expect(pickPrimaryAsset(undefined, "windows", "amd64")).toBeNull();

    // Must never pick arm64/386/x86 windows executables when amd64 is requested.
    const nonAmd64Assets: ReleaseAsset[] = [
      {
        name: "unified2api-windows-arm64.exe",
        url: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-arm64.exe",
        size: 12_000_000,
      },
      {
        name: "unified2api-windows-386.exe",
        url: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-386.exe",
        size: 11_000_000,
      },
      {
        name: "unified2api-windows-x86.exe",
        url: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows-x86.exe",
        size: 11_000_000,
      },
    ];
    expect(pickPrimaryAsset(nonAmd64Assets, "windows", "amd64")).toBeNull();
    expect(pickPrimaryAsset(nonAmd64Assets, "windows", "arm64")?.name).toBe(
      "unified2api-windows-arm64.exe",
    );

    // Arch-agnostic fallback remains allowed when no conflicting arch token is present.
    expect(
      pickPrimaryAsset(
        [
          {
            name: "unified2api-windows.exe",
            url: "https://github.com/Thanhh2615/unified2api/releases/download/v1.2.0/unified2api-windows.exe",
            size: 14_000_000,
          },
        ],
        "windows",
        "amd64",
      )?.name,
    ).toBe("unified2api-windows.exe");
  });

  it("validates external URLs strictly via URL parsing", () => {
    expect(isSafeExternalUrl("https://github.com/Thanhh2615/unified2api")).toBe(true);
    expect(isSafeExternalUrl("http://localhost:8081")).toBe(true);
    expect(isSafeExternalUrl(undefined)).toBe(false);
    expect(isSafeExternalUrl("")).toBe(false);
    expect(isSafeExternalUrl("https://")).toBe(false);
    expect(isSafeExternalUrl("http:// invalid host")).toBe(false);
    expect(isSafeExternalUrl("javascript:alert(1)")).toBe(false);
    expect(isSafeExternalUrl("data:text/html,hi")).toBe(false);
  });

  it("formats release notes with CRLF normalization and length truncation", () => {
    expect(formatReleaseNotes(undefined)).toBe("");
    expect(formatReleaseNotes("   ")).toBe("");
    expect(formatReleaseNotes("Line 1\r\nLine 2\r\n")).toBe("Line 1\nLine 2");

    const long = "a".repeat(120);
    const truncated = formatReleaseNotes(long, 50);
    expect(truncated.length).toBe(51); // 50 chars + ellipsis
    expect(truncated.endsWith("…")).toBe(true);
  });

  it("identifies unstamped dev versions accurately", () => {
    expect(isUnstampedVersion(undefined)).toBe(true);
    expect(isUnstampedVersion("")).toBe(true);
    expect(isUnstampedVersion("dev")).toBe(true);
    expect(isUnstampedVersion("DEV")).toBe(true);
    expect(isUnstampedVersion("dev-abc123")).toBe(true);
    expect(isUnstampedVersion("v1.1.0")).toBe(false);
    expect(isUnstampedVersion("v1.1.0-test")).toBe(false);
  });

  it("gates self-update apply availability and status derivation accurately", () => {
    expect(isApplyAvailable(baseItem, "production", "v1.1.0")).toBe(true);
    expect(isApplyAvailable(baseItem, "dev", "v1.1.0")).toBe(false);
    expect(isApplyAvailable(baseItem, "production", "dev")).toBe(false);
    expect(isApplyAvailable({ ...baseItem, update_available: false }, "production", "v1.2.0")).toBe(false);
    expect(isApplyAvailable({ ...baseItem, apply_supported: false }, "production", "v1.1.0")).toBe(false);
    expect(isApplyAvailable({ ...baseItem, check_failed: true }, "production", "v1.1.0")).toBe(false);
    expect(isApplyAvailable(null, "production", "v1.1.0")).toBe(false);

    expect(deriveReleaseStatus(baseItem, false)).toEqual({ kind: "update", tone: "warn" });
    expect(deriveReleaseStatus({ ...baseItem, update_available: false }, false)).toEqual({
      kind: "upToDate",
      tone: "ok",
    });
    expect(deriveReleaseStatus({ ...baseItem, update_available: false }, true)).toEqual({
      kind: "unstamped",
      tone: "warn",
    });
    expect(deriveReleaseStatus({ ...baseItem, check_failed: true }, true)).toEqual({
      kind: "failed",
      tone: "bad",
    });
  });

  it("maps ReleaseApplyResponse to restarting, manualRestart, manual, or failed without false restart polling", () => {
    expect(
      resolveReleaseApplyOutcome(
        { applied: true, restarting: true, version: "v1.2.0" },
        "v1.2.0",
      ),
    ).toEqual({ phase: "restarting", version: "v1.2.0" });

    expect(
      resolveReleaseApplyOutcome(
        {
          applied: true,
          restarting: false,
          version: "v1.2.0",
          reason: "manual_restart_required",
        },
        "v1.2.0",
      ),
    ).toEqual({ phase: "manualRestart", version: "v1.2.0" });

    // Omitted restarting (omitempty on Go false) also maps to manualRestart.
    expect(
      resolveReleaseApplyOutcome(
        { applied: true, version: "", reason: "manual_restart_required" },
        "v1.2.0",
      ),
    ).toEqual({ phase: "manualRestart", version: "v1.2.0" });

    expect(
      resolveReleaseApplyOutcome(
        { applied: false, manual: true, version: "v1.2.0", reason: "self_update_windows_only" },
        "v1.2.0",
      ),
    ).toEqual({ phase: "manual", version: "v1.2.0" });

    expect(
      resolveReleaseApplyOutcome({ applied: false, version: "v1.2.0" }, "v1.2.0"),
    ).toEqual({ phase: "failed", code: "apply_incomplete" });
  });

  it("maps update_restart_pending API errors cleanly to manualRestart instead of generic failure", () => {
    expect(
      resolveReleaseApplyError(
        new ApiError(
          409,
          "update_restart_pending",
          "An update has already been applied; restart Unified2API to run the new version.",
        ),
        "v1.2.0",
        "Update failed",
      ),
    ).toEqual({ phase: "manualRestart", version: "v1.2.0" });

    expect(
      resolveReleaseApplyError(
        new ApiError(502, "checksum_mismatch", "Downloaded release binary failed SHA-256 verification."),
        "v1.2.0",
        "Update failed",
      ),
    ).toEqual({
      phase: "failed",
      code: "checksum_mismatch",
      message: "Downloaded release binary failed SHA-256 verification.",
    });

    expect(
      resolveReleaseApplyError(new Error("socket hang up"), "v1.2.0", "Update failed"),
    ).toEqual({
      phase: "failed",
      code: "network_error",
      message: "socket hang up",
    });
  });

  it("validates healthz restart detection without false positives on empty or dev versions", () => {
    expect(isRestartedToExpectedVersion(null, "v1.2.0", "v1.1.0")).toBe(false);
    expect(isRestartedToExpectedVersion({ status: "ok" }, "v1.2.0", "v1.1.0")).toBe(false);
    expect(isRestartedToExpectedVersion({ status: "ok", version: "" }, "v1.2.0", "v1.1.0")).toBe(false);
    expect(isRestartedToExpectedVersion({ status: "ok", version: "dev" }, "v1.2.0", "v1.1.0")).toBe(false);
    expect(isRestartedToExpectedVersion({ status: "degraded", version: "v1.2.0" }, "v1.2.0", "v1.1.0")).toBe(false);
    expect(isRestartedToExpectedVersion({ status: "ok", version: "v1.1.0" }, "v1.2.0", "v1.1.0")).toBe(false);
    expect(isRestartedToExpectedVersion({ status: "ok", version: "v1.2.0" }, "v1.2.0", "v1.1.0")).toBe(true);
    expect(isRestartedToExpectedVersion({ status: "ok", version: "1.2.0" }, "v1.2.0", "v1.1.0")).toBe(true);
  });

  it("polls /api/hub/healthz sequentially across restarts, handles timeout, and stops cleanly", async () => {
    vi.useFakeTimers();

    // 1. Retries across network error, 503, empty version, old version, then succeeds on v1.2.0.
    let attempt = 0;
    const mockFetch = vi.fn<typeof fetch>(async () => {
      attempt += 1;
      if (attempt === 1) throw new Error("connection refused");
      if (attempt === 2) return new Response("restarting", { status: 503 });
      if (attempt === 3) {
        return new Response(JSON.stringify({ status: "ok" }), { status: 200 });
      }
      if (attempt === 4) {
        return new Response(JSON.stringify({ status: "ok", version: "v1.1.0" }), { status: 200 });
      }
      return new Response(JSON.stringify({ status: "ok", version: "v1.2.0" }), { status: 200 });
    });

    const onApplied = vi.fn();
    const onTimeout = vi.fn();
    const stop = startRestartHealthPoll({
      expectedVersion: "v1.2.0",
      previousVersion: "v1.1.0",
      intervalMs: 1000,
      timeoutMs: 20000,
      fetchImpl: mockFetch,
      onApplied,
      onTimeout,
    });

    await vi.advanceTimersByTimeAsync(12000);
    expect(onApplied).toHaveBeenCalledTimes(1);
    expect(onApplied).toHaveBeenCalledWith("v1.2.0");
    expect(onTimeout).not.toHaveBeenCalled();
    expect(attempt).toBe(5);
    stop();

    // 2. Fires onTimeout when service stays down past timeoutMs.
    const deadFetch = vi.fn<typeof fetch>(async () => {
      throw new Error("still down");
    });
    const onApplied2 = vi.fn();
    const onTimeout2 = vi.fn();
    const stop2 = startRestartHealthPoll({
      expectedVersion: "v1.2.0",
      previousVersion: "v1.1.0",
      intervalMs: 1000,
      timeoutMs: 3500,
      fetchImpl: deadFetch,
      onApplied: onApplied2,
      onTimeout: onTimeout2,
    });

    await vi.advanceTimersByTimeAsync(5000);
    expect(onApplied2).not.toHaveBeenCalled();
    expect(onTimeout2).toHaveBeenCalledTimes(1);
    stop2();

    // 3. Stopping cancels in-flight fetch and ignores any late resolution.
    let resolveLate!: (res: Response) => void;
    const hangingFetch = vi.fn<typeof fetch>(
      () =>
        new Promise<Response>((resolve) => {
          resolveLate = resolve;
        }),
    );
    const onApplied3 = vi.fn();
    const onTimeout3 = vi.fn();
    const stop3 = startRestartHealthPoll({
      expectedVersion: "v1.2.0",
      previousVersion: "v1.1.0",
      intervalMs: 1000,
      timeoutMs: 10000,
      fetchImpl: hangingFetch,
      onApplied: onApplied3,
      onTimeout: onTimeout3,
    });

    await vi.advanceTimersByTimeAsync(1000);
    expect(hangingFetch).toHaveBeenCalledTimes(1);
    stop3();
    resolveLate(new Response(JSON.stringify({ status: "ok", version: "v1.2.0" }), { status: 200 }));
    await vi.advanceTimersByTimeAsync(10000);
    expect(onApplied3).not.toHaveBeenCalled();
    expect(onTimeout3).not.toHaveBeenCalled();
  });

  it("detects manual process restarts by boot_id even when version stays dev", async () => {
    expect(isRestartedToNewBoot(null, "boot-old")).toBe(false);
    expect(isRestartedToNewBoot({ status: "ok", version: "dev" }, "boot-old")).toBe(false);
    expect(isRestartedToNewBoot({ status: "ok", version: "dev", boot_id: "boot-old" }, "boot-old")).toBe(false);
    expect(isRestartedToNewBoot({ status: "degraded", version: "dev", boot_id: "boot-new" }, "boot-old")).toBe(false);
    expect(isRestartedToNewBoot({ status: "ok", version: "dev", boot_id: "boot-new" }, "boot-old")).toBe(true);
    expect(isRestartedToNewBoot({ status: "ok", version: "dev", boot_id: "boot-any" }, "")).toBe(true);

    vi.useFakeTimers();
    let attempt = 0;
    const mockFetch = vi.fn<typeof fetch>(async () => {
      attempt += 1;
      if (attempt === 1) throw new Error("connection refused");
      if (attempt === 2) {
        return new Response(JSON.stringify({ status: "ok", version: "dev", boot_id: "boot-old" }), { status: 200 });
      }
      return new Response(JSON.stringify({ status: "ok", version: "dev", boot_id: "boot-new" }), { status: 200 });
    });
    const onRestarted = vi.fn();
    const onTimeout = vi.fn();
    const stop = startBootRestartPoll({
      previousBootId: "boot-old",
      intervalMs: 1000,
      timeoutMs: 15000,
      fetchImpl: mockFetch,
      onRestarted,
      onTimeout,
    });
    await vi.advanceTimersByTimeAsync(10000);
    expect(onRestarted).toHaveBeenCalledTimes(1);
    expect(onRestarted).toHaveBeenCalledWith("boot-new");
    expect(onTimeout).not.toHaveBeenCalled();
    stop();
  });
});

describe("ReleaseUpdateModal SSR rendering & DESIGN.md compliance", () => {
  const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf]/;

  const renderModal = (
    snapshot: UpstreamUpdatesSnapshot | null,
    currentVersion: string,
  ): string =>
    renderToStaticMarkup(
      createElement(
        I18nProvider,
        null,
        createElement(ReleaseUpdateModal, {
          open: true,
          onClose: () => {},
          snapshot,
          checking: false,
          currentVersion,
          channel: "production",
          onCheckNow: () => {},
        }),
      ),
    );

  it("renders update available state with download CTA and OLED UI compliance", () => {
    const html = renderModal(
      {
        channel: "production",
        checked_at: "2026-12-12T10:00:00Z",
        any_update: true,
        items: [baseItem],
      },
      "v1.1.0",
    );
    expect(html).toContain('aria-live="polite"');
    expect(html).toContain("v1.1.0");
    expect(html).toContain("v1.2.0");
    expect(html).toContain("Tải và cập nhật");
    expect(html).toContain("btn-primary");
    expect(html).not.toContain("shadow-xs");
    expect(CJK_RE.test(html)).toBe(false);
  });

  it("renders noRelease state cleanly when GitHub has no releases yet", () => {
    const html = renderModal(
      {
        channel: "production",
        checked_at: "2026-12-12T10:00:00Z",
        any_update: false,
        items: [],
      },
      "v1.1.0",
    );
    expect(html).toContain("Chưa có bản phát hành nào.");
    expect(html).not.toContain("Tải và cập nhật");
  });

  it("renders unstamped dev warning without claiming up-to-date", () => {
    const html = renderModal(
      {
        channel: "production",
        checked_at: "2026-12-12T10:00:00Z",
        any_update: false,
        items: [{ ...baseItem, embedded_version: "dev", update_available: false, apply_supported: false }],
      },
      "dev",
    );
    expect(html).toContain("Build này chưa có số phiên bản (dev).");
    expect(html).toContain("Chưa gắn phiên bản");
    expect(html).not.toContain("Bạn đang dùng bản mới nhất");
    expect(html).not.toContain("Tải và cập nhật");
  });

  it("hides Docker command when no_matching_asset on Windows, and shows it for non-Windows manual fallback", () => {
    const noMatchHtml = renderModal(
      {
        channel: "production",
        checked_at: "2026-12-12T10:00:00Z",
        any_update: true,
        items: [{ ...baseItem, apply_supported: false, error: "no_matching_asset" }],
      },
      "v1.1.0",
    );
    expect(noMatchHtml).toContain("Bản phát hành chưa có tệp cài đặt Windows amd64.");
    expect(noMatchHtml).not.toContain("docker compose pull");

    const linuxHtml = renderModal(
      {
        channel: "production",
        checked_at: "2026-12-12T10:00:00Z",
        any_update: true,
        items: [{ ...baseItem, apply_supported: false, error: "" }],
      },
      "v1.1.0",
    );
    expect(linuxHtml).toContain("docker compose pull");
    expect(linuxHtml).not.toContain("Tải và cập nhật");
  });

  it("renders ProcessRestartModal confirm view cleanly without DESIGN.md violations", () => {
    const html = renderToStaticMarkup(
      createElement(
        I18nProvider,
        null,
        createElement(ProcessRestartModal, {
          open: true,
          restartSupported: true,
          onClose: () => {},
        }),
      ),
    );
    expect(html).toContain('aria-live="polite"');
    expect(html).toContain("Khởi động lại");
    expect(html).not.toContain("rounded-full");
    expect(CJK_RE.test(html)).toBe(false);
  });
});
