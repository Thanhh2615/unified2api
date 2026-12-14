const inFlightExchanges = new Map<string, Promise<void>>();

/**
 * Ensures concurrent callers sharing the same key await a single in-flight
 * task (e.g. React StrictMode effect double-invocation) while clearing the map
 * entry on settle so failures can be retried.
 */
export function runExchangeOnce(
  key: string,
  task: () => Promise<void>,
): Promise<void> {
  const existing = inFlightExchanges.get(key);
  if (existing) {
    return existing;
  }

  let rawPromise: Promise<void>;
  try {
    rawPromise = Promise.resolve(task());
  } catch (err) {
    rawPromise = Promise.reject(err);
  }

  const tracked = rawPromise.finally(() => {
    if (inFlightExchanges.get(key) === tracked) {
      inFlightExchanges.delete(key);
    }
  });
  inFlightExchanges.set(key, tracked);
  return tracked;
}
