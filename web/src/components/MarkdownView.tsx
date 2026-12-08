import { Fragment, useMemo } from "react";
import { parseMarkdownBlocks, type MarkdownInlineToken } from "../lib/format";

function renderToken(token: MarkdownInlineToken, idx: number) {
  switch (token.type) {
    case "code":
      return (
        <code
          key={idx}
          className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--bg-subtle)] px-1.5 py-0.5 font-mono text-xs text-[var(--text-1)]"
        >
          {token.value}
        </code>
      );
    case "bold":
      return (
        <strong key={idx} className="font-semibold text-[var(--text-1)]">
          {token.value}
        </strong>
      );
    case "link":
      return (
        <a
          key={idx}
          href={token.href}
          target="_blank"
          rel="noopener noreferrer"
          className="text-[var(--accent-text)] underline underline-offset-2 hover:text-[var(--accent-hover)]"
        >
          {token.label}
        </a>
      );
    case "br":
      return <br key={idx} />;
    case "text":
      return <Fragment key={idx}>{token.value}</Fragment>;
  }
}

export function MarkdownView({
  content,
  className = "",
}: {
  content: string;
  className?: string;
}) {
  const blocks = useMemo(() => parseMarkdownBlocks(content), [content]);

  if (blocks.length === 0) {
    return null;
  }

  return (
    <div className={`space-y-2 text-[13px] leading-relaxed text-[var(--text-1)] ${className}`}>
      {blocks.map((block, bIdx) => {
        if (block.type === "codeblock") {
          return (
            <pre
              key={bIdx}
              className="m-0 overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-3 font-mono text-xs leading-relaxed text-[var(--text-1)]"
            >
              {block.lang ? (
                <div className="mb-1.5 text-[11px] font-medium text-[var(--text-3)]">
                  {block.lang}
                </div>
              ) : null}
              <code>{block.code}</code>
            </pre>
          );
        }
        return (
          <p key={bIdx} className="m-0 break-words">
            {block.tokens.map((tok, tIdx) => renderToken(tok, tIdx))}
          </p>
        );
      })}
    </div>
  );
}
