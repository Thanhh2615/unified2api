import { useState } from "react";
import { Check, Copy } from "lucide-react";
import { copyText } from "../lib/format";
import { useI18n } from "../i18n";

export function CodeBlock({
  code,
  label,
  className = "",
}: {
  code: string;
  label?: string;
  className?: string;
}) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    const ok = await copyText(code);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    }
  };

  return (
    <div className={`panel-subtle overflow-hidden ${className}`}>
      <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] px-3 py-1.5 text-xs text-[var(--text-2)]">
        <span className="font-medium truncate">{label ?? ""}</span>
        <button
          type="button"
          onClick={handleCopy}
          className="inline-flex items-center gap-1 rounded-[var(--r-sm)] px-2 py-0.5 text-xs font-medium hover:bg-[var(--bg-subtle)] text-[var(--text-1)]"
        >
          {copied ? (
            <Check className="h-3.5 w-3.5 text-[var(--ok)]" strokeWidth={1.75} />
          ) : (
            <Copy className="h-3.5 w-3.5" strokeWidth={1.75} />
          )}
          <span>{copied ? t("common.copied") : t("common.copy")}</span>
        </button>
      </div>
      <pre className="m-0 overflow-x-auto p-3 text-xs leading-relaxed text-[var(--text-1)] font-mono">
        <code>{code}</code>
      </pre>
    </div>
  );
}
