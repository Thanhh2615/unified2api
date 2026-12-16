import { apiRequest, streamSSEPost } from "../../../lib/api";
import {
  getFreeProviderMeta,
  normalizeConfigView,
  normalizeCooldownList,
  normalizeKeyItem,
  normalizeKeyList,
  normalizeLogList,
  normalizeModelList,
  normalizeOverviewSnapshot,
  normalizeProxyList,
  normalizeResilienceConfig,
} from "./helpers";
import type {
  BridgePairCodeResponse,
  BridgeStatusResponse,
  CloudflareDetectAccountResponse,
  FreeKitConfigView,
  FreeKitKeyInput,
  FreeKitKeyPatch,
  FreeKitKeyTestResult,
  FreeKitKeyView,
  FreeKitLogEntry,
  FreeKitModelEntry,
  FreeKitOverviewSnapshot,
  LocalScanResponse,
  OpenRouterOAuthCompleteResponse,
  OpenRouterOAuthStartResponse,
  OpenRouterOAuthStatusResponse,
  ProxyAssignRequest,
  ProxyAssignResponse,
  SharedCooldownEntry,
  SharedProxyInput,
  SharedProxyProfile,
  SharedResilienceConfig,
} from "./types";

function base(providerId: string): string {
  return `/api/providers/${encodeURIComponent(providerId)}`;
}

export function createFreeKitApi(providerId: string) {
  const root = base(providerId);
  const meta = getFreeProviderMeta(providerId);

  return {
    getOverview: async (signal?: AbortSignal): Promise<FreeKitOverviewSnapshot> => {
      const raw = await apiRequest<unknown>(`${root}/overview`, { signal });
      return normalizeOverviewSnapshot(raw, providerId);
    },

    getConfig: async (signal?: AbortSignal): Promise<FreeKitConfigView> => {
      const raw = await apiRequest<unknown>(`${root}/config`, { signal });
      return normalizeConfigView(raw, meta);
    },

    saveConfig: async (patch: Partial<FreeKitConfigView>): Promise<FreeKitConfigView> => {
      const raw = await apiRequest<unknown>(`${root}/config`, {
        method: "PUT",
        body: JSON.stringify(patch),
      });
      return normalizeConfigView(raw, meta);
    },

    listKeys: async (signal?: AbortSignal): Promise<FreeKitKeyView[]> => {
      const raw = await apiRequest<unknown>(`${root}/keys`, { signal });
      return normalizeKeyList(raw, providerId);
    },

    addKey: async (payload: FreeKitKeyInput): Promise<FreeKitKeyView> => {
      const raw = await apiRequest<unknown>(`${root}/keys`, {
        method: "POST",
        body: JSON.stringify(payload),
      });
      return normalizeKeyItem(raw, providerId);
    },

    batchAddKeys: (keys: readonly FreeKitKeyInput[]) =>
      apiRequest<{ added?: number; skipped?: number; keys?: FreeKitKeyView[] }>(`${root}/keys/batch`, {
        method: "POST",
        body: JSON.stringify({ keys: Array.from(keys) }),
      }),

    importKeysSSE: (
      payload: string | { raw?: string; keys?: readonly FreeKitKeyInput[]; validate?: boolean },
      onEvent: (event: string, data: unknown) => void,
      signal?: AbortSignal,
    ) =>
      streamSSEPost(
        `${root}/keys/import`,
        typeof payload === "string" ? { raw: payload, validate: true } : payload,
        onEvent,
        signal,
      ),

    updateKey: async (keyId: string, patch: FreeKitKeyPatch): Promise<FreeKitKeyView> => {
      const raw = await apiRequest<unknown>(`${root}/keys/${encodeURIComponent(keyId)}`, {
        method: "PATCH",
        body: JSON.stringify(patch),
      });
      return normalizeKeyItem(raw, providerId);
    },

    deleteKey: (keyId: string) =>
      apiRequest<{ deleted?: boolean }>(`${root}/keys/${encodeURIComponent(keyId)}`, {
        method: "DELETE",
      }),

    deleteInvalidKeys: () =>
      apiRequest<{ removed: number }>(`${root}/keys/delete-invalid`, {
        method: "POST",
        body: "{}",
      }),

    testKey: (keyId: string) =>
      apiRequest<FreeKitKeyTestResult>(`${root}/keys/${encodeURIComponent(keyId)}/test`, {
        method: "POST",
        body: "{}",
      }),

    testAllKeys: () =>
      apiRequest<{ total: number; healthy: number; results?: FreeKitKeyTestResult[] }>(
        `${root}/keys/test-all`,
        {
          method: "POST",
          body: "{}",
        },
      ),

    revealKey: (keyId: string, password: string) =>
      apiRequest<{ api_key?: string; key?: string; secret?: string }>(
        `${root}/keys/${encodeURIComponent(keyId)}/reveal`,
        {
          method: "POST",
          body: JSON.stringify({ password }),
        },
      ),

    exportKeys: (password: string, keyIds?: readonly string[]) =>
      apiRequest<{ keys: Array<{ name?: string; api_key: string; account_id?: string; note?: string }> }>(
        `${root}/keys/export`,
        {
          method: "POST",
          body: JSON.stringify({
            password,
            ...(keyIds && keyIds.length > 0 ? { ids: Array.from(keyIds) } : {}),
          }),
        },
      ),

    listCooldowns: async (signal?: AbortSignal): Promise<SharedCooldownEntry[]> => {
      const raw = await apiRequest<unknown>(`${root}/cooldowns`, { signal });
      return normalizeCooldownList(raw);
    },

    clearCooldowns: (payload?: { key_id?: string; quota_group?: string; model?: string }) =>
      apiRequest<{ cleared?: number }>(`${root}/cooldowns/clear`, {
        method: "POST",
        body: JSON.stringify(payload ?? {}),
      }),

    listModels: async (signal?: AbortSignal): Promise<FreeKitModelEntry[]> => {
      const raw = await apiRequest<unknown>(`${root}/models`, { signal });
      return normalizeModelList(raw, providerId);
    },

    refreshModels: async (): Promise<FreeKitModelEntry[]> => {
      const raw = await apiRequest<unknown>(`${root}/models/refresh`, {
        method: "POST",
        body: "{}",
      });
      return normalizeModelList(raw, providerId);
    },

    saveModelVisibility: (payload: {
      exposed_models?: readonly string[];
      hidden_models?: readonly string[];
      model_id?: string;
      visible?: boolean;
    }) =>
      apiRequest<{ ok?: boolean }>(`${root}/models/visibility`, {
        method: "PUT",
        body: JSON.stringify(payload),
      }),

    listLogs: async (signal?: AbortSignal): Promise<FreeKitLogEntry[]> => {
      const raw = await apiRequest<unknown>(`${root}/logs`, { signal });
      return normalizeLogList(raw, providerId);
    },

    logsStreamUrl: () => `${root}/logs/stream`,
  };
}

export const openRouterOAuthApi = {
  start: () =>
    apiRequest<OpenRouterOAuthStartResponse>("/api/providers/openrouter/oauth/start", {
      method: "POST",
      body: "{}",
    }),

  status: (signal?: AbortSignal) =>
    apiRequest<OpenRouterOAuthStatusResponse>("/api/providers/openrouter/oauth/status", {
      signal,
    }),

  complete: (payload: { code?: string; state?: string; callback_url?: string }) =>
    apiRequest<OpenRouterOAuthCompleteResponse>("/api/providers/openrouter/oauth/complete", {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  cancel: () =>
    apiRequest<{ canceled?: boolean }>("/api/providers/openrouter/oauth/cancel", {
      method: "POST",
      body: "{}",
    }),
};

export const cloudflareApi = {
  detectAccount: (payload: { api_key: string; auth_type?: string; email?: string }) =>
    apiRequest<CloudflareDetectAccountResponse>("/api/providers/cloudflare/detect-account", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
};

export const hubBridgeApi = {
  getStatus: (signal?: AbortSignal, challengeId?: string) => {
    const query = challengeId ? `?challenge_id=${encodeURIComponent(challengeId)}` : "";
    return apiRequest<BridgeStatusResponse>(`/api/hub/bridge/status${query}`, { signal });
  },

  createPairCode: () =>
    apiRequest<BridgePairCodeResponse>("/api/hub/bridge/pair-code", {
      method: "POST",
      body: "{}",
    }),

  disconnect: () =>
    apiRequest<{ disconnected: boolean }>("/api/hub/bridge/disconnect", {
      method: "POST",
      body: "{}",
    }),

  scanLocal: () =>
    apiRequest<LocalScanResponse>("/api/hub/bridge/scan-local", {
      method: "POST",
      body: "{}",
    }),
};

export const hubPoolApi = {
  getProxies: async (signal?: AbortSignal): Promise<SharedProxyProfile[]> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/proxies", { signal });
    return normalizeProxyList(raw);
  },

  saveProxies: async (proxies: ReadonlyArray<SharedProxyInput>): Promise<SharedProxyProfile[]> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/proxies", {
      method: "PUT",
      body: JSON.stringify({ proxies: Array.from(proxies) }),
    });
    return normalizeProxyList(raw);
  },

  probeProxies: async (proxyIds?: readonly string[]): Promise<SharedProxyProfile[]> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/proxies/probe", {
      method: "POST",
      body: JSON.stringify(proxyIds && proxyIds.length > 0 ? { ids: Array.from(proxyIds) } : {}),
    });
    return normalizeProxyList(raw);
  },

  assignProxies: async (payload: ProxyAssignRequest): Promise<ProxyAssignResponse> => {
    const raw = await apiRequest<ProxyAssignResponse>("/api/hub/pool/proxies/assign", {
      method: "POST",
      body: JSON.stringify(payload),
    });
    return {
      ...raw,
      items: Array.isArray(raw.items) ? raw.items : [],
      proxies: normalizeProxyList(raw.proxies),
    };
  },

  revealProxies: async (password: string, ids: readonly string[]): Promise<Array<{ id: string; url: string }>> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/proxies/reveal", {
      method: "POST",
      body: JSON.stringify({ password, ids: Array.from(ids) }),
    });
    const list =
      raw !== null && typeof raw === "object" && "proxies" in raw && Array.isArray(raw.proxies)
        ? raw.proxies
        : [];
    const out: Array<{ id: string; url: string }> = [];
    for (const item of list) {
      if (item === null || typeof item !== "object" || !("id" in item) || !("url" in item)) {
        throw new Error("Unexpected proxy reveal response");
      }
      if (typeof item.id !== "string" || typeof item.url !== "string") {
        throw new Error("Unexpected proxy reveal response");
      }
      out.push({ id: item.id, url: item.url });
    }
    if (out.length === 0) throw new Error("No proxies were revealed");
    return out;
  },

  getCooldowns: async (signal?: AbortSignal): Promise<SharedCooldownEntry[]> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/cooldowns", { signal });
    return normalizeCooldownList(raw);
  },

  clearCooldowns: (payload?: {
    provider_id?: string;
    key_id?: string;
    quota_group?: string;
    model?: string;
  }) =>
    apiRequest<{ cleared?: number }>("/api/hub/pool/cooldowns/clear", {
      method: "POST",
      body: JSON.stringify(payload ?? {}),
    }),

  getResilience: async (signal?: AbortSignal): Promise<SharedResilienceConfig> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/resilience", { signal });
    return normalizeResilienceConfig(raw);
  },

  saveResilience: async (patch: Partial<SharedResilienceConfig>): Promise<SharedResilienceConfig> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/resilience", {
      method: "PUT",
      body: JSON.stringify(patch),
    });
    return normalizeResilienceConfig(raw);
  },

  syncProxiesFromOpenCode: async (): Promise<{ proxies: SharedProxyProfile[]; imported: number; skipped: number }> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/proxies/sync/from-opencode", {
      method: "POST",
      body: "{}",
    });
    const rec = raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
    return {
      proxies: normalizeProxyList(raw),
      imported: typeof rec.imported === "number" ? rec.imported : 0,
      skipped: typeof rec.skipped === "number" ? rec.skipped : 0,
    };
  },

  syncProxiesToOpenCode: async (): Promise<{ proxies: SharedProxyProfile[]; synced: number; skipped: number }> => {
    const raw = await apiRequest<unknown>("/api/hub/pool/proxies/sync/to-opencode", {
      method: "POST",
      body: "{}",
    });
    const rec = raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
    return {
      proxies: normalizeProxyList(raw),
      synced: typeof rec.synced === "number" ? rec.synced : 0,
      skipped: typeof rec.skipped === "number" ? rec.skipped : 0,
    };
  },
};

export interface FreeKitEventSourceLike {
  onopen: ((ev: Event) => void) | null;
  onerror: ((ev: Event) => void) | null;
  onmessage: ((ev: MessageEvent<string>) => void) | null;
  addEventListener: (type: string, listener: (ev: MessageEvent<string>) => void) => void;
  close: () => void;
}

export type FreeKitEventSourceFactory = (url: string) => FreeKitEventSourceLike;

function defaultEventSourceFactory(url: string): FreeKitEventSourceLike {
  return new EventSource(url, { withCredentials: true });
}

export class FreeKitLogStore {
  private readonly providerId: string;
  private readonly maxSize: number;
  private readonly factory: FreeKitEventSourceFactory;
  private entries: FreeKitLogEntry[] = [];
  private source: FreeKitEventSourceLike | null = null;
  private paused = false;
  private listeners = new Set<() => void>();

  constructor(
    providerId: string,
    maxSize = 500,
    factory: FreeKitEventSourceFactory = defaultEventSourceFactory,
  ) {
    this.providerId = providerId;
    this.maxSize = Math.max(10, maxSize);
    this.factory = factory;
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  private emit(): void {
    for (const fn of this.listeners) {
      fn();
    }
  }

  snapshot(): readonly FreeKitLogEntry[] {
    return this.entries;
  }

  isPaused(): boolean {
    return this.paused;
  }

  setPaused(next: boolean): void {
    this.paused = next;
    this.emit();
  }

  seed(items: readonly FreeKitLogEntry[]): void {
    this.entries = items.slice(-this.maxSize);
    this.emit();
  }

  push(entry: FreeKitLogEntry): void {
    if (this.paused) return;
    const key = entry.id ?? `${entry.time}:${entry.model}:${entry.seq ?? ""}`;
    const existingIdx = this.entries.findIndex(
      (e) => (e.id ?? `${e.time}:${e.model}:${e.seq ?? ""}`) === key,
    );
    if (existingIdx >= 0) {
      const next = [...this.entries];
      next[existingIdx] = entry;
      this.entries = next;
    } else {
      this.entries = [entry, ...this.entries].slice(0, this.maxSize);
    }
    this.emit();
  }

  clear(): void {
    this.entries = [];
    this.emit();
  }

  connect(): void {
    this.disconnect();
    const url = `/api/providers/${encodeURIComponent(this.providerId)}/logs/stream`;
    const es = this.factory(url);
    const handlePayload = (rawData: string) => {
      if (!rawData || this.paused) return;
      try {
        const parsed: unknown = JSON.parse(rawData);
        const list = normalizeLogList([parsed], this.providerId);
        if (list[0]) {
          this.push(list[0]);
        }
      } catch {
        // ignore non-json heartbeat
      }
    };
    es.onmessage = (ev) => handlePayload(ev.data);
    es.addEventListener("log", (ev) => handlePayload(ev.data));
    this.source = es;
  }

  disconnect(): void {
    if (this.source) {
      this.source.close();
      this.source = null;
    }
  }
}
