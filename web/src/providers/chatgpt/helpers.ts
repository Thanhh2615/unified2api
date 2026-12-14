import type { StatusTone } from "../../components/StatusIndicator";
import { formatChatGPTPlan } from "../../lib/scopes";
import type { ChatGPTAccount, ChatGPTLogEntry, ChatGPTModel } from "./types";

export const CHATGPT_ENDPOINTS: ReadonlyArray<{ id: string; method: "GET" | "POST"; path: string; labelKey: string }> = [
  { id: "chat", method: "POST", path: "/v1/chat/completions", labelKey: "chatgpt.overview.routeChat" },
  { id: "responses", method: "POST", path: "/v1/responses", labelKey: "chatgpt.overview.routeResponses" },
  { id: "messages", method: "POST", path: "/v1/messages", labelKey: "chatgpt.overview.routeMessages" },
  { id: "models", method: "GET", path: "/v1/models", labelKey: "chatgpt.overview.routeModels" },
];

export type ChatGPTAccountStatusFilter = "all" | "active" | "cooling" | "disabled";

export function resolveChatGPTStatusTone(status: string, enabled: boolean): StatusTone {
  if (!enabled) return "neutral";
  switch (status.toLowerCase()) {
    case "active":
    case "ok":
      return "ok";
    case "rate_limited":
    case "cooldown":
    case "cooling":
      return "warn";
    case "error":
    case "auth_error":
    case "invalid":
      return "bad";
    default:
      return "neutral";
  }
}

export function formatChatGPTPlanLabel(plan: string | undefined): string {
  return formatChatGPTPlan(plan, "Free");
}

export function filterChatGPTAccounts(
  accounts: readonly ChatGPTAccount[],
  opts: {
    search: string;
    statusFilter: ChatGPTAccountStatusFilter;
    planFilter: string;
  },
): ChatGPTAccount[] {
  const q = opts.search.trim().toLowerCase();
  return accounts.filter((acc) => {
    const st = acc.status.toLowerCase();
    if (opts.statusFilter === "active") {
      if (!acc.enabled || st !== "active") return false;
    } else if (opts.statusFilter === "cooling") {
      if (st !== "rate_limited" && st !== "cooldown") return false;
    } else if (opts.statusFilter === "disabled") {
      if (acc.enabled && st !== "disabled" && st !== "error" && st !== "auth_error") return false;
    }
    if (opts.planFilter !== "all" && acc.plan.toLowerCase() !== opts.planFilter.toLowerCase()) {
      return false;
    }
    if (!q) return true;
    return (
      acc.email.toLowerCase().includes(q) ||
      acc.name.toLowerCase().includes(q) ||
      acc.id.toLowerCase().includes(q) ||
      acc.plan.toLowerCase().includes(q) ||
      formatChatGPTPlanLabel(acc.plan).toLowerCase().includes(q) ||
      (acc.proxy ?? "").toLowerCase().includes(q)
    );
  });
}

export function filterChatGPTModels(
  models: readonly ChatGPTModel[],
  opts: {
    search: string;
    planFilter: string;
  },
): ChatGPTModel[] {
  const q = opts.search.trim().toLowerCase();
  return models.filter((m) => {
    if (opts.planFilter !== "all") {
      const plans = (m.plans ?? []).map((p) => p.toLowerCase());
      if (plans.length > 0 && !plans.includes(opts.planFilter.toLowerCase())) {
        return false;
      }
    }
    if (!q) return true;
    return (
      m.id.toLowerCase().includes(q) ||
      m.name.toLowerCase().includes(q) ||
      (m.category ?? "").toLowerCase().includes(q)
    );
  });
}

export function filterChatGPTLogs(
  logs: readonly ChatGPTLogEntry[],
  levelFilter: "all" | "info" | "warn" | "error",
  search: string,
): ChatGPTLogEntry[] {
  const q = search.trim().toLowerCase();
  return logs.filter((entry) => {
    if (levelFilter !== "all" && entry.level.toLowerCase() !== levelFilter) {
      return false;
    }
    if (!q) return true;
    return (
      entry.message.toLowerCase().includes(q) ||
      entry.level.toLowerCase().includes(q) ||
      entry.time.toLowerCase().includes(q)
    );
  });
}

export function isChatGPTModelExposed(
  modelId: string,
  policy: "expose" | "hide",
  excludeModels: readonly string[],
  exposeModels: readonly string[],
): boolean {
  if (policy === "expose") {
    return !excludeModels.includes(modelId);
  }
  return exposeModels.includes(modelId);
}

export function toggleChatGPTModelExposure(
  modelId: string,
  nextExposed: boolean,
  policy: "expose" | "hide",
  excludeModels: readonly string[],
  exposeModels: readonly string[],
): { exclude_models: string[]; expose_models: string[] } {
  const exSet = new Set(excludeModels);
  const incSet = new Set(exposeModels);
  if (policy === "expose") {
    if (nextExposed) exSet.delete(modelId);
    else exSet.add(modelId);
  } else {
    if (nextExposed) incSet.add(modelId);
    else incSet.delete(modelId);
  }
  return {
    exclude_models: Array.from(exSet),
    expose_models: Array.from(incSet),
  };
}
