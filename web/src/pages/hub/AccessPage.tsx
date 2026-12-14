import { useEffect, useMemo, useState } from "react";
import { Check, Copy } from "lucide-react";
import {
  apiRequest,
  fetchGatewayPublishContext,
  resolveGatewayOrigin,
  type GatewayPublishContext,
} from "../../lib/api";
import { copyText } from "../../lib/format";
import { useI18n } from "../../i18n";
import { Badge } from "../../components/Badge";
import { CodeBlock } from "../../components/CodeBlock";
import { useToast } from "../../components/Toast";
import type { ProviderSummary, SessionInfo, UnifiedModelEntry } from "../../types/hub";

export function HubAccessPage({ session }: { session: SessionInfo }) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const [providers, setProviders] = useState<ProviderSummary[]>([]);
  const [models, setModels] = useState<UnifiedModelEntry[]>([]);
  const [sampleModel, setSampleModel] = useState("claude-sonnet-4-6");
  const [sampleApiKey, setSampleApiKey] = useState("");
  const [copiedBase, setCopiedBase] = useState(false);
  const [activeSection, setActiveSection] = useState<string>("access-quickstart");
  const [publishContext, setPublishContext] = useState<GatewayPublishContext | null>(null);

  useEffect(() => {
    void Promise.all([
      apiRequest<{ providers: ProviderSummary[] }>("/api/hub/providers")
        .then((res) => setProviders(res.providers ?? []))
        .catch(() => {}),
      apiRequest<{ models: UnifiedModelEntry[] }>("/api/hub/models")
        .then((res) => {
          const list = res.models ?? [];
          setModels(list);
          const first = list[0];
          if (first?.id) {
            setSampleModel((prev) => (prev === "claude-sonnet-4-6" ? first.id : prev));
          }
        })
        .catch(() => {}),
      fetchGatewayPublishContext().then(setPublishContext),
    ]);
  }, []);

  const activeTunnelUrl = (publishContext?.activeTunnelUrl ?? session.listeners.active_tunnel_url ?? "").trim();
  const publicGatewayUrl = (publishContext?.publicGatewayUrl ?? session.listeners.public_gateway_url ?? "").trim();
  const isPublicOrigin = activeTunnelUrl !== "" || publicGatewayUrl !== "";
  const origin = resolveGatewayOrigin(
    publishContext?.gatewayListen ?? session.listeners.gateway_listen,
    publicGatewayUrl,
    activeTunnelUrl,
  );
  const unifiedBase = `${origin}/v1`;
  const model = sampleModel.trim() || "YOUR_MODEL";
  const apiKey = sampleApiKey.trim() || "YOUR_API_KEY";

  const handleCopyBase = async () => {
    const ok = await copyText(unifiedBase);
    if (ok) {
      setCopiedBase(true);
      pushToast(t("common.copied"), "ok");
      window.setTimeout(() => setCopiedBase(false), 1600);
    }
  };

  const showSection = (id: string) => activeSection === "all" || activeSection === id;

  const curlChat = `curl ${unifiedBase}/chat/completions \\
  -H "Authorization: Bearer ${apiKey}" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${model}",
    "messages": [{"role": "user", "content": "Hello"}],
    "stream": true
  }'`;

  const curlResponses = `curl ${unifiedBase}/responses \\
  -H "Authorization: Bearer ${apiKey}" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${model}",
    "input": "Hello",
    "stream": true
  }'`;

  const curlMessages = `curl ${unifiedBase}/messages \\
  -H "x-api-key: ${apiKey}" \\
  -H "anthropic-version: 2023-06-01" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${model}",
    "max_tokens": 1024,
    "messages": [{"role": "user", "content": "Hello"}],
    "stream": true
  }'`;

  const curlModels = `curl ${unifiedBase}/models \\
  -H "Authorization: Bearer ${apiKey}"`;

  const curlHealth = `curl ${origin}/healthz`;

  const curlSystemOne = `curl ${unifiedBase}/systemone \\
  -H "Authorization: Bearer ${apiKey}" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${model}",
    "messages": [{"role": "user", "content": "Hello"}]
  }'`;

  const curlWebSearch = `curl ${unifiedBase}/web-search \\
  -H "Authorization: Bearer ${apiKey}" \\
  -H "Content-Type: application/json" \\
  -d '{
    "query": "Command Code API documentation"
  }'`;

  const curlWebFetch = `curl ${unifiedBase}/web-fetch \\
  -H "Authorization: Bearer ${apiKey}" \\
  -H "Content-Type: application/json" \\
  -d '{
    "url": "https://docs.commandcode.ai"
  }'`;

  const healthProviders = useMemo(
    () => (providers.length > 0 ? providers.map((p) => p.id) : ["opencode", "claude", "cmdcode"]),
    [providers],
  );

  const pythonSnippet = `from openai import OpenAI

client = OpenAI(base_url="${unifiedBase}", api_key="${apiKey}")
response = client.chat.completions.create(
    model="${model}",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)`;

  const jsSnippet = `import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "${unifiedBase}",
  apiKey: "${apiKey}",
});

const response = await client.responses.create({
  model: "${model}",
  input: "Hello",
});
console.log(response.output_text);`;

  const claudeCodeSnippet = `export ANTHROPIC_BASE_URL="${origin}"
export ANTHROPIC_API_KEY="${apiKey}"
claude --model "${model}"`;

  const codexSnippet = `export OPENAI_BASE_URL="${unifiedBase}"
export OPENAI_API_KEY="${apiKey}"
codex -c model="${model}"`;

  const navGroups = useMemo<
    ReadonlyArray<{
      id: string;
      title: string;
      items: ReadonlyArray<{ id: string; label: string; method?: "POST" | "GET" }>;
    }>
  >(
    () => [
      {
        id: "start",
        title: t("hub.access.navGroupStart"),
        items: [
          { id: "access-quickstart", label: t("hub.access.navQuickstart") },
          { id: "access-routing", label: t("hub.access.navRouting") },
        ],
      },
      {
        id: "endpoints",
        title: t("hub.access.navGroupEndpoints"),
        items: [
          { id: "access-chat", method: "POST", label: "/v1/chat/completions" },
          { id: "access-responses", method: "POST", label: "/v1/responses" },
          { id: "access-messages", method: "POST", label: "/v1/messages" },
          { id: "access-models", method: "GET", label: "/v1/models" },
          { id: "access-health", method: "GET", label: "/healthz" },
        ],
      },
      {
        id: "tools",
        title: t("hub.access.navGroupTools"),
        items: [
          { id: "access-webtools", label: t("hub.access.navWebTools") },
          { id: "access-sdks", label: t("hub.access.navSdks") },
        ],
      },
    ],
    [t],
  );

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
        <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
            {t("hub.access.title")}
          </h1>
          <p className="text-xs text-[var(--text-2)]">{t("hub.access.subtitle")}</p>
        </div>
        <p className="text-[11px] text-[var(--text-3)]">{t("hub.access.apiKeyNote")}</p>
      </div>

      <section className="shrink-0 panel-surface p-2.5 px-3 grid grid-cols-1 md:grid-cols-3 gap-2.5 items-end">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center justify-between gap-1.5">
            <span className="block text-[11px] font-medium text-[var(--text-2)]">
              {t("hub.access.unifiedBase")}
            </span>
            {isPublicOrigin && (
              <Badge tone="ok" className="text-[10px] py-0">
                {activeTunnelUrl !== "" ? t("hub.publish.tunnelBadge") : t("hub.publish.publicBadge")}
              </Badge>
            )}
          </div>
          <div className="flex items-center gap-1.5">
            <input
              type="text"
              readOnly
              value={unifiedBase}
              aria-label={t("hub.access.unifiedBase")}
              className="flex-1 min-w-0 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)]"
            />
            <button
              type="button"
              onClick={() => void handleCopyBase()}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] shrink-0"
            >
              {copiedBase ? (
                <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
              ) : (
                <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
              )}
              <span>{copiedBase ? t("common.copied") : t("common.copy")}</span>
            </button>
          </div>
        </div>

        <label className="space-y-1">
          <span className="block text-[11px] font-medium text-[var(--text-2)]">
            {t("hub.access.sampleModel")}
          </span>
          <input
            type="text"
            list="hub-access-models-list"
            value={sampleModel}
            onChange={(e) => setSampleModel(e.target.value)}
            placeholder="claude-sonnet-4-6"
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)]"
          />
          <datalist id="hub-access-models-list">
            {models.slice(0, 60).map((m) => (
              <option key={m.id} value={m.id} />
            ))}
          </datalist>
        </label>

        <label className="space-y-1">
          <span className="block text-[11px] font-medium text-[var(--text-2)]">
            {t("hub.access.sampleApiKey")}
          </span>
          <input
            type="password"
            value={sampleApiKey}
            onChange={(e) => setSampleApiKey(e.target.value)}
            placeholder="YOUR_API_KEY"
            autoComplete="off"
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)]"
          />
        </label>
      </section>

      <div className="flex-1 min-h-0 grid grid-cols-1 lg:grid-cols-[248px_1fr] gap-2.5">
        <aside
          aria-label={t("hub.access.navTitle")}
          className="panel-surface p-2.5 flex flex-col gap-2.5 lg:overflow-y-auto"
        >
          <div className="flex items-center justify-between border-b border-[var(--border-1)] pb-2 px-1">
            <span className="text-xs font-semibold text-[var(--text-1)]">
              {t("hub.access.navTitle")}
            </span>
            <button
              type="button"
              aria-pressed={activeSection === "all"}
              onClick={() => setActiveSection("all")}
              className={`rounded-[var(--r-sm)] border px-2 py-0.5 text-[11px] font-medium transition-colors ${
                activeSection === "all"
                  ? "border-transparent bg-[var(--ink)] text-[var(--ink-inv)]"
                  : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
            >
              {t("common.all")}
            </button>
          </div>

          <nav className="flex flex-col gap-3">
            {navGroups.map((group) => (
              <div key={group.id} className="space-y-1">
                <div className="px-1.5 text-[11px] font-semibold text-[var(--text-3)]">
                  {group.title}
                </div>
                <div className="flex flex-col gap-0.5">
                  {group.items.map((item) => {
                    const isActive = activeSection === item.id;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        aria-current={isActive ? "location" : undefined}
                        onClick={() => setActiveSection(item.id)}
                        className={`flex w-full items-center gap-2 rounded-[var(--r-md)] px-2 py-1.5 text-left text-xs font-medium transition-colors ${
                          isActive
                            ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                            : "text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
                        }`}
                      >
                        {item.method && (
                          <span
                            className={`inline-flex w-10 shrink-0 items-center justify-center rounded-[var(--r-sm)] border px-1 py-0.5 font-mono text-[10px] font-semibold leading-none ${
                              item.method === "GET"
                                ? "border-[var(--ok-border)] bg-[var(--ok-bg)] text-[var(--ok)]"
                                : "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                            }`}
                          >
                            {item.method}
                          </span>
                        )}
                        <span
                          className={`min-w-0 truncate ${item.method ? "font-mono text-[11.5px]" : ""}`}
                          title={item.method ? `${item.method} ${item.label}` : item.label}
                        >
                          {item.label}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>
            ))}
          </nav>
        </aside>

        <div className="flex-1 min-h-0 overflow-y-auto space-y-2.5 pr-0.5">
          {showSection("access-quickstart") && (
            <section id="access-quickstart" className="panel-surface p-3 space-y-2.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.access.navQuickstart")}
              </h2>
              <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5">
                <CodeBlock code={unifiedBase} label="OpenAI / Responses Base URL" />
                <CodeBlock code={origin} label="Anthropic SDK / Claude Code Base URL" />
              </div>
              <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5 text-xs">
                <div className="panel-subtle p-2.5 space-y-1">
                  <div className="font-medium text-[var(--text-2)]">{t("hub.access.authOpenAI")}</div>
                  <code className="block font-mono text-[var(--text-1)] break-all">
                    Authorization: Bearer {apiKey}
                  </code>
                </div>
                <div className="panel-subtle p-2.5 space-y-1">
                  <div className="font-medium text-[var(--text-2)]">{t("hub.access.authAnthropic")}</div>
                  <code className="block font-mono text-[var(--text-1)] break-all">
                    x-api-key: {apiKey}
                  </code>
                </div>
              </div>
              <div className="panel-subtle p-2.5 space-y-1 text-xs text-[var(--text-2)]">
                <div className="font-medium text-[var(--text-1)]">{t("hub.access.behaviorTitle")}</div>
                <ul className="list-disc pl-4 space-y-0.5">
                  <li>{t("hub.access.behaviorStream")}</li>
                  <li>{t("hub.access.behaviorThinking")}</li>
                </ul>
              </div>
            </section>
          )}

          {showSection("access-routing") && (
            <section id="access-routing" className="panel-surface p-3 space-y-2.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">
                {t("hub.access.providerPrefix")}
              </h2>
              <p className="text-xs text-[var(--text-2)]">{t("hub.access.routingDesc")}</p>
              <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5">
                {providers.map((p) => (
                  <div key={p.id} className="space-y-2">
                    <CodeBlock code={`${origin}/${p.id}/v1`} label={`${p.name} · Path Prefix`} />
                    <CodeBlock
                      code={`${p.id}/${model}`}
                      label={`${p.name} · Inline Model ID`}
                    />
                  </div>
                ))}
              </div>
            </section>
          )}

          {showSection("access-chat") && (
            <article id="access-chat" className="panel-surface p-3 space-y-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone="accent">POST</Badge>
                <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                  /v1/chat/completions
                </code>
              </div>
              <p className="text-xs text-[var(--text-2)]">{t("hub.access.chatDesc")}</p>
              <div className="space-y-1">
                <h3 className="text-xs font-semibold text-[var(--text-2)]">{t("hub.access.paramsTitle")}</h3>
                <div className="grid grid-cols-1 sm:grid-cols-[130px_130px_1fr] gap-1.5 panel-subtle p-2.5 text-xs">
                  <code className="font-mono font-semibold text-[var(--text-1)]">model</code>
                  <span className="text-[var(--text-3)]">string · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramModel")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">messages</code>
                  <span className="text-[var(--text-3)]">array · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramMessages")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">stream</code>
                  <span className="text-[var(--text-3)]">boolean · {t("hub.access.optional")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramStream")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">temperature</code>
                  <span className="text-[var(--text-3)]">number · {t("hub.access.optional")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramTemp")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">max_tokens</code>
                  <span className="text-[var(--text-3)]">integer · {t("hub.access.optional")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramMaxTokens")}</span>
                </div>
              </div>
              <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5">
                <CodeBlock code={curlChat} label="cURL" />
                <CodeBlock
                  code={`{\n  "id": "chatcmpl-...",\n  "choices": [\n    { "message": { "role": "assistant", "content": "..." } }\n  ]\n}`}
                  label={t("hub.access.sampleResponse")}
                />
              </div>
            </article>
          )}

          {showSection("access-responses") && (
            <article id="access-responses" className="panel-surface p-3 space-y-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone="accent">POST</Badge>
                <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                  /v1/responses
                </code>
              </div>
              <p className="text-xs text-[var(--text-2)]">{t("hub.access.responsesDesc")}</p>
              <div className="space-y-1">
                <h3 className="text-xs font-semibold text-[var(--text-2)]">{t("hub.access.paramsTitle")}</h3>
                <div className="grid grid-cols-1 sm:grid-cols-[130px_130px_1fr] gap-1.5 panel-subtle p-2.5 text-xs">
                  <code className="font-mono font-semibold text-[var(--text-1)]">model</code>
                  <span className="text-[var(--text-3)]">string · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramModel")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">input</code>
                  <span className="text-[var(--text-3)]">string | array · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramInput")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">instructions</code>
                  <span className="text-[var(--text-3)]">string · {t("hub.access.optional")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramInstructions")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">stream</code>
                  <span className="text-[var(--text-3)]">boolean · {t("hub.access.optional")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramStream")}</span>
                </div>
              </div>
              <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5">
                <CodeBlock code={curlResponses} label="cURL" />
                <CodeBlock
                  code={`{\n  "id": "resp_...",\n  "object": "response",\n  "output": [\n    { "type": "message", "content": [{ "type": "output_text", "text": "..." }] }\n  ]\n}`}
                  label={t("hub.access.sampleResponse")}
                />
              </div>
            </article>
          )}

          {showSection("access-messages") && (
            <article id="access-messages" className="panel-surface p-3 space-y-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone="accent">POST</Badge>
                <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                  /v1/messages
                </code>
              </div>
              <p className="text-xs text-[var(--text-2)]">{t("hub.access.messagesDesc")}</p>
              <div className="space-y-1">
                <h3 className="text-xs font-semibold text-[var(--text-2)]">{t("hub.access.paramsTitle")}</h3>
                <div className="grid grid-cols-1 sm:grid-cols-[130px_130px_1fr] gap-1.5 panel-subtle p-2.5 text-xs">
                  <code className="font-mono font-semibold text-[var(--text-1)]">model</code>
                  <span className="text-[var(--text-3)]">string · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramModel")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">max_tokens</code>
                  <span className="text-[var(--text-3)]">integer · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramMaxTokens")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">messages</code>
                  <span className="text-[var(--text-3)]">array · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramMessages")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">system</code>
                  <span className="text-[var(--text-3)]">string · {t("hub.access.optional")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramSystem")}</span>

                  <code className="font-mono font-semibold text-[var(--text-1)]">stream</code>
                  <span className="text-[var(--text-3)]">boolean · {t("hub.access.optional")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramStream")}</span>
                </div>
              </div>
              <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5">
                <CodeBlock code={curlMessages} label="cURL" />
                <CodeBlock
                  code={`{\n  "id": "msg_...",\n  "type": "message",\n  "role": "assistant",\n  "content": [{ "type": "text", "text": "..." }]\n}`}
                  label={t("hub.access.sampleResponse")}
                />
              </div>
            </article>
          )}

          {showSection("access-models") && (
            <article id="access-models" className="panel-surface p-3 space-y-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone="ok">GET</Badge>
                <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                  /v1/models
                </code>
              </div>
              <p className="text-xs text-[var(--text-2)]">{t("hub.access.modelsDesc")}</p>
              <div className="panel-subtle p-2.5 text-xs text-[var(--text-2)]">
                {t("hub.access.paramNone")}
              </div>
              <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5">
                <CodeBlock code={curlModels} label="cURL" />
                <CodeBlock
                  code={`{\n  "object": "list",\n  "data": [\n    { "id": "${model}", "object": "model", "owned_by": "unified2api" }\n  ]\n}`}
                  label={t("hub.access.sampleResponse")}
                />
              </div>
            </article>
          )}

          {showSection("access-webtools") && (
            <div id="access-webtools" className="space-y-2.5">
              <article className="panel-surface p-3 space-y-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge tone="accent">POST</Badge>
                  <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                    /v1/web-search
                  </code>
                  <Badge tone="neutral">cmdcode</Badge>
                </div>
                <p className="text-xs text-[var(--text-2)]">{t("hub.access.webSearchDesc")}</p>
                <div className="grid grid-cols-1 sm:grid-cols-[130px_130px_1fr] gap-1.5 panel-subtle p-2.5 text-xs">
                  <code className="font-mono font-semibold text-[var(--text-1)]">query</code>
                  <span className="text-[var(--text-3)]">string · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramQuery")}</span>
                </div>
                <CodeBlock code={curlWebSearch} label="cURL" />
              </article>

              <article className="panel-surface p-3 space-y-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge tone="accent">POST</Badge>
                  <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                    /v1/web-fetch
                  </code>
                  <Badge tone="neutral">cmdcode</Badge>
                </div>
                <p className="text-xs text-[var(--text-2)]">{t("hub.access.webFetchDesc")}</p>
                <div className="grid grid-cols-1 sm:grid-cols-[130px_130px_1fr] gap-1.5 panel-subtle p-2.5 text-xs">
                  <code className="font-mono font-semibold text-[var(--text-1)]">url</code>
                  <span className="text-[var(--text-3)]">string · {t("hub.access.required")}</span>
                  <span className="text-[var(--text-2)]">{t("hub.access.paramUrl")}</span>
                </div>
                <CodeBlock code={curlWebFetch} label="cURL" />
              </article>
            </div>
          )}

          {showSection("access-health") && (
            <div id="access-health" className="space-y-2.5">
              <article className="panel-surface p-3 space-y-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge tone="ok">GET</Badge>
                  <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                    /healthz
                  </code>
                </div>
                <p className="text-xs text-[var(--text-2)]">{t("hub.access.healthDesc")}</p>
                <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5">
                  <CodeBlock code={curlHealth} label="cURL" />
                  <CodeBlock
                    code={JSON.stringify({ status: "ok", providers: healthProviders }, null, 2)}
                    label={t("hub.access.sampleResponse")}
                  />
                </div>
              </article>

              <article className="panel-surface p-3 space-y-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge tone="accent">POST</Badge>
                  <code className="font-mono text-sm font-semibold text-[var(--text-1)]">
                    /v1/systemone
                  </code>
                  <Badge tone="neutral">opencode</Badge>
                </div>
                <p className="text-xs text-[var(--text-2)]">{t("hub.access.systemoneDesc")}</p>
                <CodeBlock code={curlSystemOne} label="cURL" />
              </article>
            </div>
          )}

          {showSection("access-sdks") && (
            <section id="access-sdks" className="panel-surface p-3 space-y-2.5">
              <h2 className="text-sm font-semibold text-[var(--text-1)]">{t("hub.access.navSdks")}</h2>
              <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5">
                <CodeBlock code={pythonSnippet} label="Python · OpenAI SDK" />
                <CodeBlock code={jsSnippet} label="JavaScript / TypeScript · OpenAI SDK" />
                <CodeBlock code={claudeCodeSnippet} label="Claude Code / Anthropic CLI" />
                <CodeBlock code={codexSnippet} label="Codex CLI" />
              </div>
            </section>
          )}
        </div>
      </div>
    </div>
  );
}
