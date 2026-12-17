import { useCallback, useEffect, useMemo, useState } from "react";
import { Film, RefreshCw } from "lucide-react";
import { Badge, type BadgeTone } from "../../../components/Badge";
import { StatusTag } from "../../../components/StatusIndicator";
import { CodeBlock } from "../../../components/CodeBlock";
import { useI18n } from "../../../i18n";
import { fetchGatewayPublishContext, resolveGatewayOrigin } from "../../../lib/api";
import { formatShortDate } from "../../../lib/format";
import { getGeminiVideoQuota, listGeminiModels } from "../api";
import type { GeminiModelItem, GeminiVideoQuota } from "../types";

export function classifyGeminiModel(m: GeminiModelItem): "text" | "media" {
  const cap = (m.capability ?? "").trim().toLowerCase();
  if (cap === "image" || cap === "gif" || cap === "music" || cap === "video" || cap === "canvas") {
    return "media";
  }
  if (cap === "text" || cap === "thinking") {
    return "text";
  }
  const lower = m.id.toLowerCase();
  if (
    lower.includes("image") ||
    lower.includes("imagen") ||
    lower.includes("gif") ||
    lower.includes("music") ||
    lower.includes("lyria") ||
    lower.includes("video") ||
    lower.includes("veo") ||
    lower.includes("canvas")
  ) {
    return "media";
  }
  return "text";
}

function quotaTone(status: string): BadgeTone {
  if (status === "available") return "ok";
  if (status === "exhausted") return "warn";
  return "bad";
}

export function ModelsPage() {
  const { t, locale } = useI18n();
  const [models, setModels] = useState<GeminiModelItem[]>([]);
  const [quota, setQuota] = useState<GeminiVideoQuota | null>(null);
  const [gatewayOrigin, setGatewayOrigin] = useState("http://127.0.0.1:8080");
  const [selectedModel, setSelectedModel] = useState("gemini-2.5-flash");
  const [snippetTab, setSnippetTab] = useState<
    "openai" | "responses" | "anthropic" | "gemini" | "video" | "mcp"
  >("openai");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [modelsRes, quotaRes, gwCtx] = await Promise.all([
        listGeminiModels(),
        getGeminiVideoQuota(8).catch(() => null),
        fetchGatewayPublishContext().catch(() => null),
      ]);
      const items = modelsRes.data ?? [];
      setModels(items);
      const firstId = items[0]?.id;
      if (firstId && !items.some((m) => m.id === selectedModel)) {
        setSelectedModel(firstId);
      }
      setQuota(quotaRes);
      if (gwCtx?.gatewayListen) {
        setGatewayOrigin(
          resolveGatewayOrigin(
            gwCtx.gatewayListen,
            gwCtx.publicGatewayUrl,
            gwCtx.activeTunnelUrl,
          ),
        );
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, [selectedModel]);

  useEffect(() => {
    void load();
  }, [load]);

  const { textModels, mediaModels } = useMemo(() => {
    const text: GeminiModelItem[] = [];
    const media: GeminiModelItem[] = [];
    for (const m of models) {
      if (classifyGeminiModel(m) === "media") media.push(m);
      else text.push(m);
    }
    return { textModels: text, mediaModels: media };
  }, [models]);

  const snippets = useMemo(() => {
    const origin = gatewayOrigin.replace(/\/+$/, "");
    const model = selectedModel || "gemini-2.5-flash";
    return {
      openai: `curl -X POST "${origin}/v1/chat/completions" \\\n  -H "Authorization: Bearer <API_KEY>" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"${model}","stream":true,"messages":[{"role":"user","content":"Hello Gemini"}]}'`,
      responses: `curl -X POST "${origin}/v1/responses" \\\n  -H "Authorization: Bearer <API_KEY>" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"${model}","input":"Summarize Unified2API in 2 sentences."}'`,
      anthropic: `curl -X POST "${origin}/v1/messages" \\\n  -H "x-api-key: <API_KEY>" \\\n  -H "anthropic-version: 2023-06-01" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"${model}","max_tokens":1024,"messages":[{"role":"user","content":"Hello"}]}'`,
      gemini: `curl -X POST "${origin}/v1beta/models/${model}:generateContent" \\\n  -H "x-goog-api-key: <API_KEY>" \\\n  -H "Content-Type: application/json" \\\n  -d '{"contents":[{"parts":[{"text":"Hello"}]}]}'`,
      video: `curl -X POST "${origin}/v1/videos" \\\n  -H "Authorization: Bearer <API_KEY>" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"gemini-video","prompt":"A calm sunrise over Ha Long Bay"}'`,
      mcp: `{\n  "mcpServers": {\n    "unified2api-gemini": {\n      "type": "http",\n      "url": "${origin}/mcp",\n      "headers": {\n        "Authorization": "Bearer <API_KEY>"\n      }\n    }\n  }\n}`,
    };
  }, [gatewayOrigin, selectedModel]);

  return (
    <div className="flex-1 min-h-0 overflow-y-auto pr-0.5 space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-base font-semibold text-[var(--text-1)]">
            {t("gemini.models.title")}
          </h1>
          <p className="mt-0.5 text-xs text-[var(--text-2)]">{t("gemini.models.subtitle")}</p>
        </div>
        <button
          type="button"
          onClick={() => void load()}
          disabled={loading}
          className="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium disabled:opacity-50"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.75} />
          <span>{t("gemini.common.refresh")}</span>
        </button>
      </div>

      {error && (
        <div role="alert" className="panel-surface border-[var(--bad)] bg-[var(--bad-bg)] px-3.5 py-2.5 text-xs text-[var(--bad)]">
          {error}
        </div>
      )}

      <div className="grid gap-4 lg:grid-cols-2">
        <section className="panel-surface p-4 space-y-2.5">
          <div className="text-[13px] font-semibold text-[var(--text-1)]">
            {t("gemini.models.groupText")} ({textModels.length})
          </div>
          <div className="flex flex-wrap gap-1.5">
            {textModels.length === 0 ? (
              <span className="text-xs text-[var(--text-3)]">{t("gemini.common.noData")}</span>
            ) : (
              textModels.map((m) => (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => setSelectedModel(m.id)}
                  title={[m.description, m.needs_login ? t("gemini.models.needsLogin") : ""]
                    .filter(Boolean)
                    .join(" · ")}
                  className={`inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border px-2.5 py-1 font-mono text-xs transition-colors ${
                    selectedModel === m.id
                      ? "border-[var(--btn-blue-border)] bg-[var(--btn-blue-bg)] text-[var(--btn-blue-text)] font-medium"
                      : "border-[var(--border-2)] bg-[var(--surface-2)] text-[var(--text-1)] hover:border-[var(--border-strong)]"
                  } ${m.available === false ? "opacity-60" : ""}`}
                >
                  <span>{m.id}</span>
                  {m.capability && (
                    <span className={`text-[10px] font-sans ${selectedModel === m.id ? "opacity-75" : "text-[var(--text-3)]"}`}>
                      {m.capability}
                    </span>
                  )}
                  {m.needs_login && (
                    <StatusTag tone="warn" aria-label={t("gemini.models.needsLogin")}>
                      AUTH
                    </StatusTag>
                  )}
                </button>
              ))
            )}
          </div>
        </section>

        <section className="panel-surface p-4 space-y-2.5">
          <div className="text-[13px] font-semibold text-[var(--text-1)]">
            {t("gemini.models.groupMedia")} ({mediaModels.length})
          </div>
          <div className="flex flex-wrap gap-1.5">
            {mediaModels.length === 0 ? (
              <span className="text-xs text-[var(--text-3)]">{t("gemini.common.noData")}</span>
            ) : (
              mediaModels.map((m) => (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => setSelectedModel(m.id)}
                  title={[m.description, m.needs_login ? t("gemini.models.needsLogin") : ""]
                    .filter(Boolean)
                    .join(" · ")}
                  className={`inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border px-2.5 py-1 font-mono text-xs transition-colors ${
                    selectedModel === m.id
                      ? "border-[var(--btn-blue-border)] bg-[var(--btn-blue-bg)] text-[var(--btn-blue-text)] font-medium"
                      : "border-[var(--border-2)] bg-[var(--surface-2)] text-[var(--text-1)] hover:border-[var(--border-strong)]"
                  } ${m.available === false ? "opacity-60" : ""}`}
                >
                  <span>{m.id}</span>
                  {m.capability && (
                    <span className={`text-[10px] font-sans ${selectedModel === m.id ? "opacity-75" : "text-[var(--text-3)]"}`}>
                      {m.capability}
                    </span>
                  )}
                  {m.needs_login && (
                    <StatusTag tone="warn" aria-label={t("gemini.models.needsLogin")}>
                      AUTH
                    </StatusTag>
                  )}
                </button>
              ))
            )}
          </div>
        </section>
      </div>

      <section className="panel-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-[13px] font-semibold text-[var(--text-1)]">
            {t("gemini.models.snippetsTitle")}
          </h2>
          <div className="flex flex-wrap gap-1">
            {(
              [
                ["openai", t("gemini.models.snippetOpenAI")],
                ["responses", t("gemini.models.snippetResponses")],
                ["anthropic", t("gemini.models.snippetAnthropic")],
                ["gemini", t("gemini.models.snippetGemini")],
                ["video", t("gemini.models.snippetVideo")],
                ["mcp", t("gemini.models.snippetMCP")],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                onClick={() => setSnippetTab(key)}
                className={`rounded-[var(--r-sm)] border px-2.5 py-1 text-xs font-medium transition-colors ${
                  snippetTab === key
                    ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                    : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)] hover:text-[var(--text-1)]"
                }`}
              >
                {label}
              </button>
            ))}
          </div>
        </div>
        <CodeBlock code={snippets[snippetTab]} label={selectedModel} />
      </section>

      <section className="panel-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Film className="h-4 w-4 text-[var(--accent-text)]" strokeWidth={1.75} />
            <h2 className="text-[13px] font-semibold text-[var(--text-1)]">
              {t("gemini.models.quotaTitle")}
            </h2>
          </div>
          {quota && (
            <span className="text-[11px] text-[var(--text-3)] tabular-nums">
              {t(
                "gemini.models.quotaWindow",
                Math.max(1, Math.round(quota.window_seconds / 3600)),
                formatShortDate(quota.now, locale),
              )}
            </span>
          )}
        </div>

        {quota?.history_incomplete && (
          <div className="rounded-[var(--r-md)] bg-[var(--warn-bg)] px-3 py-2 text-xs text-[var(--warn)]">
            {t("gemini.models.quotaIncomplete")}
          </div>
        )}

        {(quota?.accounts ?? []).length === 0 ? (
          <div className="text-xs text-[var(--text-3)]">{t("gemini.models.quotaEmpty")}</div>
        ) : (
          <div className="grid gap-3 md:grid-cols-2">
            {(quota?.accounts ?? []).map((acc) => (
              <div
                key={acc.id}
                className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 space-y-1.5"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-semibold text-[var(--text-1)]">{acc.label}</span>
                  <Badge tone={quotaTone(acc.status)}>
                    {acc.status === "available"
                      ? t("gemini.models.quotaAvailable")
                      : acc.status === "exhausted"
                        ? t("gemini.models.quotaExhausted")
                        : t("gemini.models.quotaError")}
                  </Badge>
                </div>
                <div className="flex flex-wrap items-center gap-3 text-[11px] font-mono text-[var(--text-2)] tabular-nums">
                  <span>{t("gemini.models.quotaUsed5h", acc.videos_last_5h)}</span>
                  {acc.reset_at && acc.reset_at > 0 && (
                    <span>
                      {t(
                        "gemini.models.quotaResetAt",
                        formatShortDate(acc.reset_at, locale),
                        acc.reset_source || "estimated",
                      )}
                    </span>
                  )}
                </div>
                {acc.error && <div className="text-[11px] font-mono text-[var(--bad)]">{acc.error}</div>}
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}
