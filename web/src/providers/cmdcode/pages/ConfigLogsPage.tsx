import { useEffect, useRef } from "react";
import { parseDashboardHash } from "../../../lib/routing";
import { useI18n } from "../../../i18n";
import { cmdcodeModule } from "..";
import { CmdCodeConfigPage } from "./ConfigPage";
import { CmdCodeLogsPage } from "./LogsPage";

export function CmdCodeConfigLogsPage() {
  const { t } = useI18n();
  const logsPaneRef = useRef<HTMLDivElement | null>(null);
  const focusedOnceRef = useRef(false);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const focusIfRequested = () => {
      const route = parseDashboardHash(window.location.hash, [cmdcodeModule]);
      const focusLogs = route.section === "cmdcode" && route.tab === "config" && route.query["focus"] === "logs";
      if (focusLogs && !focusedOnceRef.current) {
        focusedOnceRef.current = true;
        const pane = logsPaneRef.current;
        if (pane) {
          pane.scrollIntoView({ behavior: "auto", block: "nearest" });
          pane.focus({ preventScroll: true });
        }
      } else if (!focusLogs) {
        focusedOnceRef.current = false;
      }
    };
    focusIfRequested();
    window.addEventListener("hashchange", focusIfRequested);
    return () => window.removeEventListener("hashchange", focusIfRequested);
  }, []);

  return (
    <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-y-auto xl:overflow-hidden">
      <div className="shrink-0 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
        <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
          {t("cc.nav.config")}
        </h1>
        <p className="text-xs text-[var(--text-2)]">{t("cc.config.subtitle")}</p>
      </div>

      <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-[minmax(360px,5fr)_minmax(0,7fr)] gap-2.5 items-stretch">
        <div className="min-h-0 min-w-0 flex flex-col">
          <CmdCodeConfigPage embedded />
        </div>

        <div
          ref={logsPaneRef}
          tabIndex={-1}
          aria-label={t("cc.logs.title")}
          className="min-h-[340px] xl:min-h-0 min-w-0 flex flex-col rounded-[var(--r-lg)] focus:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent)]"
        >
          <CmdCodeLogsPage embedded />
        </div>
      </div>
    </div>
  );
}
