import { useMemo, useState } from "react";
import { Code2, Eye } from "lucide-react";
import { parseLogRequest, type ParsedLogMessage } from "../helpers";
import { useI18n } from "../../../i18n";
import { Badge, type BadgeTone } from "../../../components/Badge";
import { CodeBlock } from "../../../components/CodeBlock";
import { MarkdownView } from "../../../components/MarkdownView";

function roleBadgeTone(roleLabel: string): BadgeTone {
  switch (roleLabel) {
    case "SYSTEM":
      return "neutral";
    case "USER":
      return "accent";
    case "ASSISTANT":
      return "ok";
    case "TOOL":
    case "FUNCTION":
    case "RESULT":
      return "warn";
    default:
      return "neutral";
  }
}

export function LogDetailDisabledNotice() {
  const { t } = useI18n();
  return (
    <div className="panel-subtle p-4 text-center space-y-1">
      <div className="text-[13px] font-medium text-[var(--text-1)]">{t("claude.logs.detailDisabledTitle")}</div>
      <div className="text-xs text-[var(--text-3)]">{t("claude.logs.detailDisabledHint")}</div>
    </div>
  );
}

function MessageCard({ message }: { message: ParsedLogMessage }) {
  return (
    <article
      id={`claude-log-msg-${message.index}`}
      className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] overflow-hidden"
    >
      <header className="flex flex-wrap items-center gap-2 border-b border-[var(--border-1)] bg-[var(--surface-2)] px-3 py-2">
        <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
          {String(message.index + 1).padStart(2, "0")}
        </span>
        <Badge tone={roleBadgeTone(message.roleLabel)}>{message.roleLabel}</Badge>
        {message.name && <strong className="font-mono text-xs text-[var(--text-1)]">{message.name}</strong>}
        {message.callId && (
          <code className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--text-2)]">
            {message.callId}
          </code>
        )}
      </header>
      <div className="p-3 space-y-2.5">
        {message.parts.map((part, idx) => {
          if (part.kind === "text") {
            return <MarkdownView key={idx} content={part.text} className="text-[13px] text-[var(--text-1)]" />;
          }
          if (part.kind === "image") {
            return (
              <figure key={idx} className="space-y-1">
                <img
                  src={part.url}
                  alt={part.caption}
                  className="max-h-64 max-w-full rounded-[var(--r-sm)] border border-[var(--border-1)] object-contain"
                />
                <figcaption className="font-mono text-[11px] text-[var(--text-3)]">{part.caption}</figcaption>
              </figure>
            );
          }
          return (
            <div key={idx} className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--bg-subtle)] p-2.5 space-y-1">
              <div className="font-mono text-[11px] font-medium text-[var(--text-2)]">{part.blockType}</div>
              <pre className="overflow-x-auto font-mono text-xs text-[var(--text-1)] whitespace-pre-wrap break-words">
                {part.json}
              </pre>
            </div>
          );
        })}
      </div>
    </article>
  );
}

export function LogMessageViewer({ request }: { request: unknown }) {
  const { t } = useI18n();
  const [rawMode, setRawMode] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);

  const parsed = useMemo(() => parseLogRequest(request), [request]);

  if (!parsed) {
    return <LogDetailDisabledNotice />;
  }

  const hasStructured = parsed.messages.length > 0 || parsed.tools.length > 0;
  const showOutline = parsed.messages.length > 1;

  const scrollToMessage = (index: number) => {
    setActiveIndex(index);
    const el = document.getElementById(`claude-log-msg-${index}`);
    if (!el) return;
    const reduced =
      typeof window !== "undefined" &&
      window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    el.scrollIntoView({ behavior: reduced ? "auto" : "smooth", block: "start" });
  };

  return (
    <div className="space-y-3">
      {hasStructured && (
        <div className="flex justify-end">
          <button
            type="button"
            onClick={() => setRawMode((v) => !v)}
            className="inline-flex items-center gap-1.5 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)]"
          >
            {rawMode ? <Eye className="h-3.5 w-3.5" /> : <Code2 className="h-3.5 w-3.5" />}
            <span>{rawMode ? t("claude.logs.formattedView") : t("claude.logs.rawJson")}</span>
          </button>
        </div>
      )}

      {rawMode || !hasStructured ? (
        <CodeBlock code={parsed.rawJson} />
      ) : (
        <div className={showOutline ? "flex flex-col lg:flex-row lg:items-start gap-3" : "space-y-3"}>
          {showOutline && (
            <nav
              aria-label={t("claude.logs.messageOutline", parsed.messages.length)}
              className="w-full lg:w-[220px] shrink-0 lg:sticky lg:top-0 panel-subtle p-2.5 space-y-1.5"
            >
              <div className="px-1 text-xs font-medium text-[var(--text-2)] tabular-nums">
                {t("claude.logs.messageOutline", parsed.messages.length)}
              </div>
              <div className="space-y-1 max-h-40 lg:max-h-[calc(100vh-220px)] overflow-y-auto pr-0.5">
                {parsed.messages.map((msg) => (
                  <button
                    key={msg.index}
                    type="button"
                    onClick={() => scrollToMessage(msg.index)}
                    className={`flex w-full items-center gap-1.5 rounded-[var(--r-sm)] px-2 py-1 text-left text-xs transition-colors ${
                      activeIndex === msg.index
                        ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                        : "text-[var(--text-2)] hover:bg-[var(--surface)] hover:text-[var(--text-1)]"
                    }`}
                  >
                    <span className="font-mono text-[11px] font-semibold tabular-nums shrink-0">
                      {String(msg.index + 1).padStart(2, "0")}
                    </span>
                    <span className="font-mono text-[10px] font-medium shrink-0">{msg.roleLabel}</span>
                    <span className="truncate text-[11px] text-[var(--text-3)]">{msg.preview}</span>
                  </button>
                ))}
              </div>
            </nav>
          )}

          <div className="flex-1 min-w-0 space-y-2.5">
            {parsed.messages.map((msg) => (
              <MessageCard key={msg.index} message={msg} />
            ))}

            {parsed.tools.length > 0 && (
              <details className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3">
                <summary className="cursor-pointer text-xs font-medium text-[var(--text-1)]">
                  {t("claude.logs.toolsCount", parsed.tools.length)}
                </summary>
                <pre className="mt-2 max-h-64 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5 font-mono text-xs text-[var(--text-1)]">
                  {JSON.stringify(parsed.tools, null, 2)}
                </pre>
              </details>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
