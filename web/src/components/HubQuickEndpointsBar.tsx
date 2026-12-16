import { useCallback, useMemo, useState } from "react";
import { Check, Copy } from "lucide-react";
import { copyText } from "../lib/format";
import { useI18n } from "../i18n";
import { Badge } from "./Badge";
import { useToast } from "./Toast";

export interface QuickEndpointItem {
  readonly id: string;
  readonly label: string;
  readonly value: string;
}

export function buildQuickEndpoints(gatewayOrigin: string): QuickEndpointItem[] {
  return [
    { id: "v1", label: "Unified /v1", value: `${gatewayOrigin}/v1` },
    { id: "anthropic", label: "Anthropic", value: gatewayOrigin },
    { id: "healthz", label: "/healthz", value: `${gatewayOrigin}/healthz` },
  ];
}

export function HubQuickEndpointsBar({
  gatewayOrigin,
  activeTunnelUrl = "",
  isPublicOrigin,
}: {
  gatewayOrigin: string;
  activeTunnelUrl?: string;
  isPublicOrigin?: boolean;
}) {
  const { t } = useI18n();
  const { pushToast } = useToast();
  const [copiedKey, setCopiedKey] = useState("");
  const quickEndpoints = useMemo(() => buildQuickEndpoints(gatewayOrigin), [gatewayOrigin]);
  const showPublicBadge = isPublicOrigin ?? activeTunnelUrl.trim() !== "";

  const handleCopy = useCallback(
    async (key: string, text: string) => {
      const ok = await copyText(text);
      if (ok) {
        setCopiedKey(key);
        pushToast(t("common.copied"), "ok");
        window.setTimeout(() => setCopiedKey((prev) => (prev === key ? "" : prev)), 1500);
      } else {
        pushToast(t("common.copyFailed"), "bad");
      }
    },
    [pushToast, t],
  );

  return (
    <div className="hidden md:flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-1">
      <span className="px-1.5 text-[11px] font-medium text-[var(--text-3)]">
        {t("hub.overview.quickEndpoints")}
      </span>
      {showPublicBadge && (
        <Badge tone="ok" className="text-[10px] py-0 font-mono">
          <span title={gatewayOrigin}>
            {activeTunnelUrl.trim() !== "" ? t("hub.publish.tunnelBadge") : t("hub.publish.publicBadge")}
          </span>
        </Badge>
      )}
      {quickEndpoints.map((ep) => (
        <button
          key={ep.id}
          type="button"
          onClick={() => void handleCopy(`ep-${ep.id}`, ep.value)}
          title={ep.value}
          className="btn-link-tile inline-flex items-center gap-1 px-2 py-0.5 font-mono text-[11px]"
        >
          <span>{ep.label}</span>
          {copiedKey === `ep-${ep.id}` ? (
            <Check className="h-3 w-3 text-[var(--ok)]" strokeWidth={1.75} />
          ) : (
            <Copy className="h-3 w-3 opacity-65" strokeWidth={1.75} />
          )}
        </button>
      ))}
    </div>
  );
}
