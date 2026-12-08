import { lazy, useEffect, useState } from "react";
import { BarChart3, Globe, ScrollText, Settings, Users } from "lucide-react";
import type { ProviderModule } from "../registry";
import type { ProviderSummary } from "../../types/hub";
import { useI18n } from "../../i18n";
import { formatBytes, formatNumber } from "../../lib/format";
import { Badge, statusTone } from "../../components/Badge";
import { claudeEn, claudeVi } from "./i18n";

const OverviewLazy = lazy(async () => ({
  default: (await import("./pages/OverviewPage")).ClaudeOverviewPage,
}));
const AccountsLazy = lazy(async () => ({
  default: (await import("./pages/AccountsPage")).ClaudeAccountsPage,
}));
const ConfigLazy = lazy(async () => ({
  default: (await import("./pages/ConfigPage")).ClaudeConfigPage,
}));
const LogsLazy = lazy(async () => ({
  default: (await import("./pages/LogsPage")).ClaudeLogsPage,
}));

interface MirrorHashState {
  email: string;
  forcePoolOpen: boolean;
}

function parseMirrorHash(rawHash: string): MirrorHashState {
  const cleaned = rawHash.replace(/^#/, "");
  const [path = "", query = ""] = cleaned.split("?");
  const params = new URLSearchParams(query);
  const email = params.get("email") ?? "";
  const poolParam = (params.get("pool") ?? "").toLowerCase();
  const forcePoolOpen = path === "claude/pool" || poolParam === "1" || poolParam === "true";
  return { email, forcePoolOpen };
}

const MirrorPageRef = lazy(async () => {
  const { ClaudeMirrorPage } = await import("./pages/MirrorPage");
  return {
    default: function MirrorRouteWrapper() {
      const [routeState, setRouteState] = useState<MirrorHashState>(() =>
        parseMirrorHash(window.location.hash),
      );
      useEffect(() => {
        const onHash = () => {
          setRouteState(parseMirrorHash(window.location.hash));
        };
        window.addEventListener("hashchange", onHash);
        return () => window.removeEventListener("hashchange", onHash);
      }, []);
      return (
        <ClaudeMirrorPage
          initialEmail={routeState.email}
          initialPoolOpen={routeState.forcePoolOpen}
        />
      );
    },
  };
});

function readSummaryNumber(summary: Record<string, unknown> | undefined, key: string): number | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function readSummaryBoolean(summary: Record<string, unknown> | undefined, key: string): boolean | null {
  if (!summary) return null;
  const value = summary[key];
  return typeof value === "boolean" ? value : null;
}

const CAPABILITY_I18N_KEYS: Record<string, string> = {
  openai_chat: "claude.card.cap.openai_chat",
  openai_responses: "claude.card.cap.openai_responses",
  anthropic_messages: "claude.card.cap.anthropic_messages",
  mirror: "claude.card.cap.mirror",
};

export function ClaudeOverviewCard({
  status,
  onNavigate,
}: {
  status: ProviderSummary;
  onNavigate: (tab: string) => void;
}) {
  const { t, locale } = useI18n();
  const accountsActive = readSummaryNumber(status.summary, "accounts_active");
  const accountsTotal = readSummaryNumber(status.summary, "accounts_total");
  const mirrorEnabled =
    readSummaryBoolean(status.summary, "mirror_enabled") ?? Boolean(status.mirror_enabled);
  const capabilities = status.capabilities ?? [];

  return (
    <div className="panel-surface p-3 flex flex-col justify-between gap-2.5">
      <div className="space-y-2">
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <Globe className="h-4 w-4 text-[var(--accent-text)] shrink-0" strokeWidth={1.75} />
              <h3 className="text-sm font-semibold text-[var(--text-1)] truncate">{status.name}</h3>
              <span className="font-mono text-[11px] text-[var(--text-3)]">/{status.id}/v1</span>
            </div>
            <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-2)] tabular-nums">
              {accountsActive !== null && accountsTotal !== null && (
                <span>
                  <strong
                    className={
                      accountsActive > 0 ? "text-[var(--ok)] font-semibold" : "text-[var(--warn)] font-semibold"
                    }
                  >
                    {t(
                      "hub.overview.accountsSummary",
                      formatNumber(accountsActive, locale),
                      formatNumber(accountsTotal, locale),
                    )}
                  </strong>
                </span>
              )}
              <span>
                {t("common.model")}:{" "}
                <strong className="font-mono text-[var(--text-1)]">
                  {formatNumber(status.models_count, locale)}
                </strong>
              </span>
              <span>
                {t("hub.overview.maxBody")}:{" "}
                <strong className="font-mono text-[var(--text-1)]">
                  {formatBytes(status.max_body_bytes)}
                </strong>
              </span>
              {status.has_mirror && (
                <span className="inline-flex items-center gap-1">
                  <Badge tone={mirrorEnabled ? "accent" : "neutral"}>
                    {mirrorEnabled ? t("hub.overview.mirrorOn") : t("claude.card.mirrorOff")}
                  </Badge>
                  {mirrorEnabled && status.mirror_listen && (
                    <span className="font-mono text-[11px] text-[var(--text-3)]">{status.mirror_listen}</span>
                  )}
                </span>
              )}
            </div>
          </div>
          <Badge tone={statusTone(status.status)}>{t(`status.${status.status}`)}</Badge>
        </div>

        {capabilities.length > 0 && (
          <div className="flex flex-wrap items-center gap-1">
            <span className="text-[11px] text-[var(--text-3)] mr-0.5">{t("hub.overview.capabilities")}:</span>
            {capabilities.map((cap) => {
              const labelKey = CAPABILITY_I18N_KEYS[cap];
              return (
                <span
                  key={cap}
                  className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-1.5 py-0.5 text-[11px] text-[var(--text-2)]"
                >
                  {labelKey ? t(labelKey) : cap}
                </span>
              );
            })}
          </div>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-1.5 border-t border-[var(--border-1)] pt-2">
        {(
          [
            { id: "overview", label: t("claude.nav.overview"), icon: BarChart3 },
            { id: "accounts", label: t("claude.nav.accounts"), icon: Users },
            { id: "mirror", label: t("claude.mirror.tabTitle"), icon: Globe },
            { id: "logs", label: t("claude.nav.logs"), icon: ScrollText },
          ] as const
        ).map((item) => {
          const Icon = item.icon;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => onNavigate(item.id)}
              className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-1 text-[11px] font-medium text-[var(--text-2)] hover:border-[var(--accent-border)] hover:text-[var(--accent-text)] transition-colors"
            >
              <Icon className="h-3 w-3" strokeWidth={1.75} />
              <span>{item.label}</span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

export const claudeModule: ProviderModule = {
  id: "claude",
  name: "Claude",
  icon: Globe,
  defaultTab: "overview",
  OverviewCard: ClaudeOverviewCard,
  tabs: [
    { id: "overview", labelKey: "claude.nav.overview", icon: BarChart3, component: OverviewLazy },
    { id: "accounts", labelKey: "claude.nav.accounts", icon: Users, component: AccountsLazy },
    { id: "mirror", labelKey: "claude.mirror.tabTitle", icon: Globe, component: MirrorPageRef },
    { id: "logs", labelKey: "claude.nav.logs", icon: ScrollText, component: LogsLazy },
    { id: "config", labelKey: "claude.nav.config", icon: Settings, component: ConfigLazy },
  ],
  i18n: {
    vi: claudeVi,
    en: claudeEn,
  },
};
