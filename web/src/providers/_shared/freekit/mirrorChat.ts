import type { FreeKitModelEntry } from "./types";

export const API_CHAT_MIRROR_PROVIDER_IDS = [
  "openrouter",
  "cloudflare",
  "nvidia-nim",
  "codebuddy",
  "chatgpt",
] as const;

export type ApiChatMirrorProviderId = (typeof API_CHAT_MIRROR_PROVIDER_IDS)[number];

const API_CHAT_MIRROR_SET = new Set<string>(API_CHAT_MIRROR_PROVIDER_IDS);

export function isApiChatMirrorProviderId(id: string): id is ApiChatMirrorProviderId {
  return API_CHAT_MIRROR_SET.has(id);
}

export const MIRROR_CHAT_STORAGE_KEY = "u2a_free_mirror_chat_v1";
export const MAX_STORED_MESSAGES_PER_PROVIDER = 40;

export interface MirrorChatMeta {
  provider?: string;
  model?: string;
  durationMs?: number;
  requestId?: string;
  isError?: boolean;
}

export interface MirrorChatMessage {
  id: string;
  role: "user" | "assistant";
  text: string;
  reasoning?: string;
  meta?: MirrorChatMeta;
}

export type MirrorChatStore = Partial<Record<ApiChatMirrorProviderId, MirrorChatMessage[]>>;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function isMirrorModelVisible(model: FreeKitModelEntry): boolean {
  return model.visible !== false && model.exposed !== false;
}

export function pickDefaultMirrorModel(
  models: readonly FreeKitModelEntry[],
  currentModel: string,
): string {
  if (models.length === 0) return "";
  const trimmed = currentModel.trim();
  if (trimmed !== "" && models.some((m) => m.id === trimmed)) {
    return trimmed;
  }
  const firstVisible = models.find((m) => isMirrorModelVisible(m));
  if (firstVisible) return firstVisible.id;
  return models[0]?.id ?? "";
}

export function buildMirrorChatApiMessages(
  history: readonly MirrorChatMessage[],
): Array<{ role: "user" | "assistant"; content: string }> {
  const out: Array<{ role: "user" | "assistant"; content: string }> = [];
  for (const msg of history) {
    if (msg.role === "assistant" && msg.meta?.isError) continue;
    if (msg.text === "") continue;
    out.push({ role: msg.role, content: msg.text });
  }
  return out;
}

export function appendMirrorChatDelta(
  history: readonly MirrorChatMessage[],
  assistantId: string,
  textDelta: string,
  reasoningDelta: string,
): MirrorChatMessage[] {
  if (!textDelta && !reasoningDelta) return [...history];
  return history.map((msg) => {
    if (msg.id !== assistantId) return msg;
    return {
      ...msg,
      text: textDelta ? msg.text + textDelta : msg.text,
      reasoning: reasoningDelta ? (msg.reasoning ?? "") + reasoningDelta : msg.reasoning,
    };
  });
}

export function markMirrorChatError(
  history: readonly MirrorChatMessage[],
  assistantId: string,
  errorText: string,
): MirrorChatMessage[] {
  const safeErr = errorText.trim() || "Request failed";
  return history.map((msg) => {
    if (msg.id !== assistantId) return msg;
    return {
      ...msg,
      text: msg.text ? `${msg.text}\n\n**Error:** ${safeErr}` : safeErr,
      meta: { ...msg.meta, isError: true },
    };
  });
}

export function sliceMessagesForRetry(
  history: readonly MirrorChatMessage[],
  index: number,
): MirrorChatMessage[] {
  if (index < 0 || index >= history.length) return [];
  const target = history[index];
  if (!target) return [];
  const end = target.role === "user" ? index + 1 : index;
  if (end <= 0) return [];
  return history.slice(0, end);
}

function sanitizeStoredMeta(raw: unknown): MirrorChatMeta | undefined {
  if (!isRecord(raw)) return undefined;
  const meta: MirrorChatMeta = {};
  if (typeof raw["provider"] === "string" && raw["provider"] !== "") {
    meta.provider = raw["provider"];
  }
  if (typeof raw["model"] === "string" && raw["model"] !== "") {
    meta.model = raw["model"];
  }
  if (typeof raw["durationMs"] === "number" && Number.isFinite(raw["durationMs"])) {
    meta.durationMs = raw["durationMs"];
  }
  if (typeof raw["requestId"] === "string" && raw["requestId"] !== "") {
    meta.requestId = raw["requestId"];
  }
  if (typeof raw["isError"] === "boolean") {
    meta.isError = raw["isError"];
  }
  return Object.keys(meta).length > 0 ? meta : undefined;
}

function sanitizeStoredMessage(raw: unknown): MirrorChatMessage | null {
  if (!isRecord(raw)) return null;
  const id = raw["id"];
  const role = raw["role"];
  const text = raw["text"];
  if (typeof id !== "string" || id === "") return null;
  if (role !== "user" && role !== "assistant") return null;
  if (typeof text !== "string") return null;

  const msg: MirrorChatMessage = { id, role, text };
  if (typeof raw["reasoning"] === "string" && raw["reasoning"] !== "") {
    msg.reasoning = raw["reasoning"];
  }
  const meta = sanitizeStoredMeta(raw["meta"]);
  if (meta) msg.meta = meta;
  return msg;
}

function defaultStorage(): Storage | null {
  if (typeof window === "undefined") return null;
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

export function loadMirrorChatStore(storage: Storage | null = defaultStorage()): MirrorChatStore {
  if (!storage) return {};
  try {
    const raw = storage.getItem(MIRROR_CHAT_STORAGE_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!isRecord(parsed)) return {};
    const out: MirrorChatStore = {};
    for (const [pid, list] of Object.entries(parsed)) {
      if (!isApiChatMirrorProviderId(pid) || !Array.isArray(list)) continue;
      const valid: MirrorChatMessage[] = [];
      for (const item of list) {
        const clean = sanitizeStoredMessage(item);
        if (clean) valid.push(clean);
      }
      if (valid.length > 0) {
        out[pid] = valid.slice(-MAX_STORED_MESSAGES_PER_PROVIDER);
      }
    }
    return out;
  } catch {
    return {};
  }
}

export function saveMirrorChatStore(
  store: MirrorChatStore,
  storage: Storage | null = defaultStorage(),
): void {
  if (!storage) return;
  try {
    const capped: MirrorChatStore = {};
    for (const [pid, list] of Object.entries(store)) {
      if (!isApiChatMirrorProviderId(pid) || !Array.isArray(list) || list.length === 0) continue;
      capped[pid] = list.slice(-MAX_STORED_MESSAGES_PER_PROVIDER);
    }
    storage.setItem(MIRROR_CHAT_STORAGE_KEY, JSON.stringify(capped));
  } catch {
    // Ignore storage quota errors cleanly.
  }
}
