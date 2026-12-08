import { ArrowUpRight, GitBranch, RefreshCw } from "lucide-react";
import { Modal } from "./Modal";
import { Badge } from "./Badge";
import { useI18n } from "../i18n";
import { formatDateTime, formatVersionBadge, shortCommit } from "../lib/format";
import type { UpstreamUpdatesSnapshot } from "../types/hub";

function isSafeExternalUrl(url: string | undefined): url is string {
  return Boolean(url && /^https?:\/\//i.test(url.trim()));
}

export function UpstreamUpdatesModal({
  open,
  onClose,
  snapshot,
  checking,
  onCheckNow,
}: {
  open: boolean;
  onClose: () => void;
  snapshot: UpstreamUpdatesSnapshot | null;
  checking: boolean;
  onCheckNow: () => void;
}) {
  const { t, locale } = useI18n();

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t("updates.title")}
      subtitle={t("updates.subtitle")}
      maxWidth="max-w-2xl"
      footer={
        <div className="flex w-full items-center justify-between gap-3">
          <span className="text-xs text-[var(--text-3)] tabular-nums">
            {snapshot?.checked_at ? t("updates.lastChecked", formatDateTime(snapshot.checked_at, locale)) : ""}
          </span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)]"
            >
              {t("common.close")}
            </button>
            <button
              type="button"
              disabled={checking}
              onClick={onCheckNow}
              className="btn-accent inline-flex items-center gap-1.5 px-3.5 py-1.5 text-[13px] font-medium disabled:opacity-60"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${checking ? "animate-spin" : ""}`} strokeWidth={1.75} />
              <span>{checking ? t("updates.checking") : t("updates.checkNow")}</span>
            </button>
          </div>
        </div>
      }
    >
      <div className="space-y-3">
        {!snapshot || snapshot.items.length === 0 ? (
          <div className="py-8 text-center text-[13px] text-[var(--text-3)]">
            {checking ? t("updates.checking") : t("common.noData")}
          </div>
        ) : (
          snapshot.items.map((item) => {
            const tone = item.check_failed ? "bad" : item.update_available ? "warn" : "ok";
            const statusText = item.check_failed
              ? t("updates.checkFailed")
              : item.update_available
                ? t("updates.hasUpdate")
                : t("updates.upToDate");

            const embeddedShort = shortCommit(item.embedded_commit);
            const latestShort = shortCommit(item.latest_commit);
            const embeddedForkShort = shortCommit(item.embedded_fork_commit);
            const forkShort = shortCommit(item.fork_latest_commit);
            const hasCommitDelta = Boolean(embeddedShort && latestShort && embeddedShort !== latestShort);
            const hasForkDelta = Boolean(embeddedForkShort && forkShort && embeddedForkShort !== forkShort);

            return (
              <div key={`${item.provider_id}-${item.repo}`} className="panel-subtle p-4 space-y-3">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div>
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-semibold text-[var(--text-1)]">
                        {item.provider_name}
                      </span>
                      <span className="font-mono text-xs text-[var(--text-3)]">{item.repo}</span>
                    </div>
                    {item.fork_repo && (
                      <div className="mt-0.5 flex items-center gap-1 text-xs text-[var(--text-2)] font-mono">
                        <GitBranch className="h-3 w-3" strokeWidth={1.75} />
                        <span>fork: {item.fork_repo}</span>
                      </div>
                    )}
                  </div>
                  <Badge tone={tone}>{statusText}</Badge>
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 text-xs">
                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">{t("updates.embedded")}</div>
                    <div className="mt-0.5 font-mono font-medium text-[var(--text-1)] tabular-nums">
                      {formatVersionBadge(item.embedded_version)}
                      {embeddedShort ? (
                        <span title={item.embedded_commit}> @ {embeddedShort}</span>
                      ) : null}
                    </div>
                  </div>

                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">{t("updates.latestVersion")}</div>
                    <div className="mt-0.5 font-mono font-medium text-[var(--text-1)] tabular-nums">
                      {item.latest_version ? formatVersionBadge(item.latest_version) : "—"}
                    </div>
                  </div>

                  <div className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-2.5">
                    <div className="text-[11px] text-[var(--text-3)]">
                      {t("updates.latestCommit", item.branch || "main")}
                    </div>
                    <div className="mt-0.5 font-mono font-medium text-[var(--text-1)] tabular-nums">
                      {latestShort ? (
                        <span title={item.latest_commit}>
                          {hasCommitDelta ? `${embeddedShort} → ${latestShort}` : latestShort}
                        </span>
                      ) : (
                        "—"
                      )}
                    </div>
                  </div>
                </div>

                {hasCommitDelta && (
                  <div className="flex flex-wrap items-center gap-2 text-xs font-mono text-[var(--text-2)] tabular-nums">
                    <span className="text-[var(--text-3)] font-sans">{t("updates.commitDelta")}:</span>
                    <span title={`${item.embedded_commit} -> ${item.latest_commit}`}>
                      {embeddedShort} → {latestShort}
                    </span>
                  </div>
                )}

                {item.latest_commit_message && (
                  <p className="text-xs text-[var(--text-2)] line-clamp-2">
                    {item.latest_commit_message}
                    {item.latest_commit_date ? ` (${formatDateTime(item.latest_commit_date, locale)})` : ""}
                  </p>
                )}

                {forkShort && (
                  <div
                    className="text-xs text-[var(--text-2)] font-mono tabular-nums"
                    title={
                      hasForkDelta
                        ? `${item.embedded_fork_commit ?? ""} -> ${item.fork_latest_commit ?? ""}`
                        : item.fork_latest_commit
                    }
                  >
                    {t("updates.forkCommit", item.branch || "main")}:{" "}
                    {hasForkDelta ? `${embeddedForkShort} → ${forkShort}` : forkShort}
                  </div>
                )}

                {item.check_failed && item.error && (
                  <div className="rounded-[var(--r-sm)] bg-[var(--bad-bg)] px-2.5 py-1.5 text-xs text-[var(--bad)] font-mono break-all">
                    {item.error}
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-3 text-xs">
                  {isSafeExternalUrl(item.repo_url) && (
                    <a
                      href={item.repo_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-[var(--accent-text)] hover:underline"
                    >
                      <span>{t("updates.openRepo")}</span>
                      <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                    </a>
                  )}
                  {isSafeExternalUrl(item.release_url) && (
                    <a
                      href={item.release_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-[var(--accent-text)] hover:underline"
                    >
                      <span>{t("updates.openRelease")}</span>
                      <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                    </a>
                  )}
                  {isSafeExternalUrl(item.compare_url) && (
                    <a
                      href={item.compare_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-[var(--accent-text)] hover:underline"
                    >
                      <span>{t("updates.openCompare")}</span>
                      <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                    </a>
                  )}
                  {isSafeExternalUrl(item.fork_compare_url) && (
                    <a
                      href={item.fork_compare_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex items-center gap-1 text-[var(--accent-text)] hover:underline"
                    >
                      <span>{t("updates.openForkCompare")}</span>
                      <ArrowUpRight className="h-3.5 w-3.5" strokeWidth={1.75} />
                    </a>
                  )}
                </div>
              </div>
            );
          })
        )}
      </div>
    </Modal>
  );
}
