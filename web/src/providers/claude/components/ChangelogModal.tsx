import { useEffect, useState } from "react";
import { ExternalLink } from "lucide-react";
import { claudeApi } from "../api";
import { parseChangelogMarkdown, type ChangelogRelease } from "../helpers";
import type { ClaudeVersionInfo } from "../types";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { Modal } from "../../../components/Modal";

const CLAUDE_GITHUB_REPO_URL = "https://github.com/basketikun/claude2api";
const VERSION_AUTO_CHECK_INTERVAL_MS = 60 * 60 * 1000;

export function ChangelogModal({
  open,
  onClose,
  initialVersion,
  onVersionUpdate,
}: {
  open: boolean;
  onClose: () => void;
  initialVersion?: ClaudeVersionInfo | null;
  onVersionUpdate?: (info: ClaudeVersionInfo) => void;
}) {
  const { t } = useI18n();
  const [versionInfo, setVersionInfo] = useState<ClaudeVersionInfo | null>(initialVersion ?? null);
  const [releases, setReleases] = useState<ChangelogRelease[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (initialVersion) {
      setVersionInfo(initialVersion);
    }
  }, [initialVersion]);

  useEffect(() => {
    let cancelled = false;
    const timer = window.setInterval(() => {
      void claudeApi
        .getVersion()
        .then((info) => {
          if (cancelled) return;
          setVersionInfo(info);
          onVersionUpdate?.(info);
        })
        .catch(() => {
          // Silent background check; explicit open shows fresh status
        });
    }, VERSION_AUTO_CHECK_INTERVAL_MS);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [onVersionUpdate]);

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setLoading(true);
    setError("");
    void Promise.allSettled([claudeApi.getVersion(), claudeApi.getChangelog()]).then(([verRes, logRes]) => {
      if (cancelled) return;
      if (verRes.status === "fulfilled") {
        setVersionInfo(verRes.value);
        onVersionUpdate?.(verRes.value);
      }
      if (logRes.status === "fulfilled") {
        setReleases(parseChangelogMarkdown(logRes.value));
      } else {
        setReleases([]);
        setError(t("claude.config.changelogFailed"));
      }
      setLoading(false);
    });
    return () => {
      cancelled = true;
    };
  }, [open, onVersionUpdate, t]);

  const statusTone = versionInfo?.check_failed
    ? "bad"
    : versionInfo?.update_available
      ? "warn"
      : "ok";
  const statusText = versionInfo?.check_failed
    ? t("claude.config.checkFailed")
    : versionInfo?.update_available
      ? t("claude.config.updateAvailable")
      : t("claude.config.upToDate");

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t("claude.config.changelogTitle")}
      maxWidth="max-w-2xl"
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <a
            href={CLAUDE_GITHUB_REPO_URL}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-xs font-medium text-[var(--accent-text)] hover:bg-[var(--surface-2)]"
          >
            <span>{t("claude.config.viewGithub")}</span>
            <ExternalLink className="h-3.5 w-3.5" strokeWidth={1.75} />
          </a>
          <button
            type="button"
            onClick={onClose}
            className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3.5 py-1.5 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
          >
            {t("common.close")}
          </button>
        </div>
      }
    >
      <div className="space-y-4">
        {versionInfo && (
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.config.currentVersion")}</div>
              <div className="font-mono text-sm font-semibold text-[var(--text-1)] tabular-nums">
                {versionInfo.version || "—"}
              </div>
            </div>
            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("claude.config.latestVersion")}</div>
              <div className="font-mono text-sm font-semibold text-[var(--text-1)] tabular-nums">
                {versionInfo.check_failed ? "—" : versionInfo.latest_version || versionInfo.version || "—"}
              </div>
            </div>
            <div className="panel-subtle p-3 space-y-1">
              <div className="text-xs text-[var(--text-3)]">{t("common.status")}</div>
              <div>
                <Badge tone={statusTone}>{statusText}</Badge>
              </div>
            </div>
          </div>
        )}

        {loading ? (
          <div className="py-8 text-center text-[13px] text-[var(--text-3)]">{t("common.loading")}</div>
        ) : error ? (
          <div className="rounded-[var(--r-md)] bg-[var(--bad-bg)] p-3 text-xs text-[var(--bad)]">{error}</div>
        ) : releases.length === 0 ? (
          <div className="py-8 text-center text-[13px] text-[var(--text-3)]">{t("common.noData")}</div>
        ) : (
          <div className="space-y-3">
            {releases.map((rel) => (
              <section
                key={`${rel.version}-${rel.date}`}
                className="rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-4 space-y-2.5"
              >
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-1)] pb-2">
                  <h3 className="font-mono text-sm font-semibold text-[var(--text-1)]">{rel.version}</h3>
                  {rel.date && (
                    <time dateTime={rel.date} className="font-mono text-xs text-[var(--text-3)] tabular-nums">
                      {rel.date}
                    </time>
                  )}
                </div>
                <ul className="space-y-1.5">
                  {rel.changes.map((ch, idx) => (
                    <li key={idx} className="flex items-start gap-2 text-[13px] text-[var(--text-1)]">
                      {ch.kind && (
                        <Badge tone="neutral" className="mt-0.5 shrink-0">
                          {ch.kind}
                        </Badge>
                      )}
                      <span>{ch.text}</span>
                    </li>
                  ))}
                </ul>
              </section>
            ))}
          </div>
        )}
      </div>
    </Modal>
  );
}
