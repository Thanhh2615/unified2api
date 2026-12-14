import { describe, expect, it, vi } from "vitest";
import { runExchangeOnce } from "../oauthExchange";

describe("runExchangeOnce", () => {
  it("invokes task once for concurrent callers with the same key and resolves both", async () => {
    let release!: () => void;
    const task = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          release = resolve;
        }),
    );

    const p1 = runExchangeOnce("state-1:code-1", task);
    const p2 = runExchangeOnce("state-1:code-1", task);

    expect(p1).toBe(p2);
    expect(task).toHaveBeenCalledTimes(1);

    release();
    await expect(Promise.all([p1, p2])).resolves.toEqual([undefined, undefined]);
  });

  it("allows a new call after the previous promise settles", async () => {
    const task1 = vi.fn(async () => undefined);
    const task2 = vi.fn(async () => undefined);

    await runExchangeOnce("state-2:code-2", task1);
    await runExchangeOnce("state-2:code-2", task2);

    expect(task1).toHaveBeenCalledTimes(1);
    expect(task2).toHaveBeenCalledTimes(1);
  });

  it("rejects all concurrent callers on async rejection and clears the entry for retry", async () => {
    let fail!: (err: Error) => void;
    const failingTask = vi.fn(
      () =>
        new Promise<void>((_resolve, reject) => {
          fail = reject;
        }),
    );

    const p1 = runExchangeOnce("state-3:code-3", failingTask);
    const p2 = runExchangeOnce("state-3:code-3", failingTask);
    expect(failingTask).toHaveBeenCalledTimes(1);

    fail(new Error("exchange_failed"));
    await expect(p1).rejects.toThrow("exchange_failed");
    await expect(p2).rejects.toThrow("exchange_failed");

    const retryTask = vi.fn(async () => undefined);
    await expect(runExchangeOnce("state-3:code-3", retryTask)).resolves.toBeUndefined();
    expect(retryTask).toHaveBeenCalledTimes(1);
  });

  it("wraps synchronous throws as rejected promises and clears the entry", async () => {
    const syncThrowTask = vi.fn(() => {
      throw new Error("sync_boom");
    });

    await expect(runExchangeOnce("state-4:code-4", syncThrowTask)).rejects.toThrow("sync_boom");

    const retryTask = vi.fn(async () => undefined);
    await expect(runExchangeOnce("state-4:code-4", retryTask)).resolves.toBeUndefined();
    expect(retryTask).toHaveBeenCalledTimes(1);
  });
});
