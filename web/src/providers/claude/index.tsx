import { lazy, useEffect, useState } from "react";
import { BarChart3, Globe, ScrollText, Settings, Users } from "lucide-react";
import type { ProviderModule } from "../registry";
import { ClaudeMark } from "../../components/BrandMark";
import { ClaudeOverviewCard } from "./components/ClaudeOverviewCard";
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
    default: function MirrorRouteWrapper({
      onRequestRestart,
    }: {
      onRequestRestart?: (reason?: string) => void;
    }) {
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
          onRequestRestart={onRequestRestart}
        />
      );
    },
  };
});

export const claudeModule: ProviderModule = {
  id: "claude",
  name: "Claude",
  icon: ClaudeMark,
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
