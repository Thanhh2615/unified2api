import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  ChevronDown,
  Copy,
  Cpu,
  Eye,
  KeyRound,
  Lock,
  Plus,
  RefreshCw,
  RotateCw,
  Trash2,
} from "lucide-react";
import { claudeApi } from "../api";
import { AccountDetailModal } from "../components/AccountDetailModal";
import {
  buildAvailableModelsWithThinking,
  formatClaudeAccountsCopy,
  formatClaudePlan,
  nextClaudeQuotaResetMs,
  refreshAllWithIsolation,
} from "../helpers";
import type { ClaudeAccount } from "../types";
import { formatClaudeQuotaWindow } from "../../_shared/freekit/overviewMetrics";
import { useI18n } from "../../../i18n";
import { isReauthRequiredError, useSecurityPolicy } from "../../../lib/securityPolicy";
import { useNowMs } from "../../../lib/useNowMs";
import {
  copyText,
  formatDateTime,
  formatNumber,
  formatPercent,
  formatShortDate,
  formatSurvived,
  isZeroGoTime,
} from "../../../lib/format";
import { statusTone } from "../../../components/Badge";
import { ConfirmModal, PromptModal } from "../../../components/ConfirmModal";
import { DataTable, type ColumnDef } from "../../../components/DataTable";
import { Modal } from "../../../components/Modal";
import { Pagination } from "../../../components/Pagination";
import { SegmentedMeter } from "../../../components/SegmentedMeter";
import { StatusTag, type StatusTone } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";

function toStatusTagTone(tone: ReturnType<typeof statusTone>): StatusTone {
  return tone === "ok" || tone === "warn" || tone === "bad" ? tone : "neutral";
}

type StatusFilter = "all" | "active" | "expired" | "error" | "unknown";

const STATUS_FILTERS: readonly StatusFilter[] = ["all", "active", "expired", "error", "unknown"];

interface ImportProgressEvent {
  total?: number;
  completed?: number;
  imported?: number;
  failed?: number;
  email?: string;
  error?: string;
}

function normalizeAccountStatus(status: string | undefined): Exclude<StatusFilter, "all"> {
  if (status === "active" || status === "expired" || status === "error") {
    return status;
  }
  return "unknown";
}

function parseImportProgress(data: unknown): ImportProgressEvent | null {
  if (typeof data !== "object" || data === null || Array.isArray(data)) return null;
  const obj = Object.fromEntries(Object.entries(data));
  return {
    total: typeof obj["total"] === "number" ? obj["total"] : undefined,
    completed: typeof obj["completed"] === "number" ? obj["completed"] : undefined,
    imported: typeof obj["imported"] === "number" ? obj["imported"] : undefined,
    failed: typeof obj["failed"] === "number" ? obj["failed"] : undefined,
    email: typeof obj["email"] === "string" ? obj["email"] : undefined,
    error: typeof obj["error"] === "string" ? obj["error"] : undefined,
  };
}

function UsageCell({
  account,
  windowKey,
  nowMs,
  locale,
  t,
}: {
  account: ClaudeAccount;
  windowKey: "5h" | "7d";
  nowMs: number;
  locale: string;
  t: (k: string, ...args: Array<string | number>) => string;
}) {
  const win = account.usage?.windows?.[windowKey];
  const formatted = formatClaudeQuotaWindow(win, nowMs);
  if (!win || !formatted.hasData || formatted.displayUtilization === null) {
    return <span className="text-xs text-[var(--text-3)]">—</span>;
  }
  const pending = formatted.isResetPending;
  const tone = formatted.tone === "primary" ? "ok" : formatted.tone;
  const titleParts: string[] = [];
  if (formatted.overagePercent > 0 && formatted.rawUtilization !== null) {
    titleParts.push(`${formatPercent(formatted.rawUtilization)} (+${formatted.overagePercent}%)`);
  }
  if (account.usage_updated_at && !isZeroGoTime(account.usage_updated_at)) {
    titleParts.push(t("claude.accounts.recordedAt", formatDateTime(account.usage_updated_at, locale)));
  }
  const recordedTitle = titleParts.length > 0 ? titleParts.join(" · ") : undefined;

  return (
    <div className="min-w-[116px] space-y-1" title={recordedTitle}>
      <div className="flex items-center justify-between gap-2 text-[11px] tabular-nums">
        <strong className={`font-mono ${pending ? "text-[var(--text-3)]" : "text-[var(--text-1)]"}`}>
          {formatPercent(formatted.displayUtilization)}
        </strong>
        <span className="text-[var(--text-3)]">
          {pending ? t("claude.accounts.pendingReset") : formatShortDate(win.resets_at, locale)}
        </span>
      </div>
      <SegmentedMeter
        value={formatted.barRatio}
        max={1}
        segments={8}
        tone={tone}
        size="xs"
        ariaLabel={windowKey}
      />
    </div>
  );
}

export function ClaudeAccountsPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();
  const { requireReauthForReveal, setRequireReauthForReveal } = useSecurityPolicy();
  const [accounts, setAccounts] = useState<ClaudeAccount[]>([]);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [loading, setLoading] = useState(true);
  const [modelsOpen, setModelsOpen] = useState(false);
  const [copyOpen, setCopyOpen] = useState(false);
  const [selectedEmails, setSelectedEmails] = useState<Set<string>>(() => new Set());
  const [pendingExport, setPendingExport] = useState<{
    format: "session_keys" | "email_session";
    emails: string[];
  } | null>(null);
  const [exportingSecrets, setExportingSecrets] = useState(false);
  const [refreshingEmail, setRefreshingEmail] = useState<string | null>(null);
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [refreshProgress, setRefreshProgress] = useState<{
    completed: number;
    total: number;
    succeeded: number;
    failed: number;
  } | null>(null);

  const [detailAccount, setDetailAccount] = useState<ClaudeAccount | null>(null);
  const nowMs = useNowMs(30_000, (now) => nextClaudeQuotaResetMs(accounts, now));
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null);
  const [deleteExpiredOpen, setDeleteExpiredOpen] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const [importOpen, setImportOpen] = useState(false);
  const [importText, setImportText] = useState("");
  const [importing, setImporting] = useState(false);
  const [importProgress, setImportProgress] = useState<ImportProgressEvent | null>(null);
  const [importLogs, setImportLogs] = useState<string[]>([]);

  const modelsPopoverRef = useRef<HTMLDivElement | null>(null);
  const copyPopoverRef = useRef<HTMLDivElement | null>(null);
  const selectPageRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (!modelsOpen && !copyOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (
        modelsOpen &&
        modelsPopoverRef.current &&
        e.target instanceof Node &&
        !modelsPopoverRef.current.contains(e.target)
      ) {
        setModelsOpen(false);
      }
      if (
        copyOpen &&
        copyPopoverRef.current &&
        e.target instanceof Node &&
        !copyPopoverRef.current.contains(e.target)
      ) {
        setCopyOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setModelsOpen(false);
        setCopyOpen(false);
      }
    };
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [modelsOpen, copyOpen]);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await claudeApi.listAccounts();
      setAccounts(res.accounts ?? []);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setLoading(false);
    }
  }, [pushToast, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const counts = useMemo(() => {
    const c: Record<StatusFilter, number> = {
      all: accounts.length,
      active: 0,
      expired: 0,
      error: 0,
      unknown: 0,
    };
    for (const a of accounts) {
      c[normalizeAccountStatus(a.status)] += 1;
    }
    return c;
  }, [accounts]);

  const availableModels = useMemo(() => buildAvailableModelsWithThinking(accounts), [accounts]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return accounts.filter((a) => {
      if (statusFilter !== "all" && normalizeAccountStatus(a.status) !== statusFilter) return false;
      if (q) {
        const matchEmail = a.email.toLowerCase().includes(q);
        const matchOrg = (a.org_uuid ?? "").toLowerCase().includes(q);
        if (!matchEmail && !matchOrg) return false;
      }
      return true;
    });
  }, [accounts, statusFilter, search]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const pageStart = (safePage - 1) * pageSize;
  const pageRows = useMemo(
    () => filtered.slice(pageStart, pageStart + pageSize),
    [filtered, pageStart, pageSize],
  );

  const activeSelectedEmails = useMemo(() => {
    const valid = new Set(accounts.map((a) => a.email));
    return new Set([...selectedEmails].filter((email) => valid.has(email)));
  }, [accounts, selectedEmails]);

  const copyTargets = useMemo(
    () =>
      activeSelectedEmails.size > 0
        ? accounts.filter((a) => activeSelectedEmails.has(a.email))
        : filtered,
    [accounts, activeSelectedEmails, filtered],
  );

  const pageCheckedCount = useMemo(
    () => pageRows.filter((a) => activeSelectedEmails.has(a.email)).length,
    [pageRows, activeSelectedEmails],
  );

  useEffect(() => {
    if (!selectPageRef.current) return;
    selectPageRef.current.indeterminate =
      pageCheckedCount > 0 && pageCheckedCount < pageRows.length;
  }, [pageCheckedCount, pageRows.length]);

  const survivedLabels = useMemo(
    () => ({
      d: t("claude.accounts.unitDay"),
      h: t("claude.accounts.unitHour"),
      m: t("claude.accounts.unitMin"),
      s: t("claude.accounts.unitSec"),
    }),
    [t],
  );

  const handleCopyModel = async (modelId: string) => {
    const ok = await copyText(modelId);
    pushToast(ok ? `${t("common.copied")}: ${modelId}` : t("common.copyFailed"), ok ? "ok" : "bad");
  };

  const handleCopyEmailsBulk = async () => {
    setCopyOpen(false);
    const { text, count } = formatClaudeAccountsCopy(copyTargets, "emails");
    if (count === 0) return;
    const ok = await copyText(text);
    pushToast(
      ok ? t("claude.accounts.copiedEmails", count) : t("common.copyFailed"),
      ok ? "ok" : "bad",
    );
  };

  const executeSessionExport = async (
    target: { format: "session_keys" | "email_session"; emails: string[] },
    password: string,
  ) => {
    const usedBypass = password === "" && !requireReauthForReveal;
    setExportingSecrets(true);
    try {
      const res = await claudeApi.exportAccounts(password, target.emails);
      const { text, count, skipped } = formatClaudeAccountsCopy(
        res.accounts ?? [],
        target.format,
      );
      setPendingExport(null);
      if (count === 0) {
        pushToast(t("claude.accounts.copyNoSessions"), "info");
        return;
      }
      const ok = await copyText(text);
      if (!ok) {
        pushToast(t("common.copyFailed"), "bad");
        return;
      }
      pushToast(
        skipped > 0
          ? t("claude.accounts.copiedSessionKeysPartial", count, skipped)
          : t("claude.accounts.copiedSessionKeys", count),
        "ok",
      );
    } catch (err) {
      if (usedBypass && isReauthRequiredError(err)) {
        setRequireReauthForReveal(true);
        setPendingExport(target);
      }
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setExportingSecrets(false);
    }
  };

  const handleRequestSessionExport = (format: "session_keys" | "email_session") => {
    setCopyOpen(false);
    if (exportingSecrets || copyTargets.length === 0) return;
    const target = { format, emails: copyTargets.map((a) => a.email) };
    if (!requireReauthForReveal) {
      void executeSessionExport(target, "");
      return;
    }
    setPendingExport(target);
  };

  const handleExportSubmit = async (password: string) => {
    if (!pendingExport) return;
    await executeSessionExport(pendingExport, password);
  };

  const handleRefreshOne = async (email: string) => {
    setRefreshingEmail(email);
    try {
      const res = await claudeApi.refreshAccount(email);
      pushToast(
        res.removed
          ? t("claude.accounts.removedInvalid", email)
          : t("claude.accounts.refreshDone", email),
        "ok",
      );
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setRefreshingEmail(null);
    }
  };

  const handleRefreshAll = async () => {
    if (accounts.length === 0) return;
    setRefreshingAll(true);
    setRefreshProgress({ completed: 0, total: accounts.length, succeeded: 0, failed: 0 });
    try {
      const emails = accounts.map((a) => a.email);
      const res = await refreshAllWithIsolation(emails, (email) => claudeApi.refreshAccount(email), {
        concurrency: 4,
        onProgress: (completed, total, succeeded, failed) => {
          setRefreshProgress({ completed, total, succeeded, failed });
        },
      });
      await load();
      if (res.failed > 0) {
        pushToast(t("claude.accounts.refreshAllPartial", res.succeeded, res.failed), "bad");
      } else {
        pushToast(t("claude.accounts.refreshAllDone", res.succeeded, res.total), "ok");
      }
    } finally {
      setRefreshingAll(false);
    }
  };

  const confirmDeleteOne = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await claudeApi.deleteAccount(deleteTarget);
      setDeleteTarget(null);
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setDeleting(false);
    }
  };

  const confirmDeleteExpired = async () => {
    setDeleting(true);
    try {
      const res = await claudeApi.deleteExpired();
      setDeleteExpiredOpen(false);
      pushToast(t("claude.accounts.deleteExpiredDone", res.removed), "ok");
      await load();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setDeleting(false);
    }
  };

  const handleImportSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!importText.trim()) return;
    setImporting(true);
    setImportLogs([]);
    setImportProgress({ total: 0, completed: 0, imported: 0, failed: 0 });
    let finalImported = 0;
    let finalFailed = 0;
    try {
      await claudeApi.importAccountsSSE(importText, (_ev, data) => {
        const p = parseImportProgress(data);
        if (!p) return;
        if (typeof p.imported === "number") finalImported = p.imported;
        if (typeof p.failed === "number") finalFailed = p.failed;
        setImportProgress((prev) => ({
          total: p.total ?? prev?.total ?? 0,
          completed: p.completed ?? (typeof p.imported === "number" && typeof p.failed === "number" ? p.imported + p.failed : prev?.completed ?? 0),
          imported: p.imported ?? prev?.imported ?? 0,
          failed: p.failed ?? prev?.failed ?? 0,
          email: p.email,
          error: p.error,
        }));
        if (p.email || p.error) {
          setImportLogs((prev) => [
            ...prev,
            p.error ? `ERR ${p.email ?? ""}: ${p.error}` : `OK  ${p.email ?? ""}`,
          ]);
        }
      });
      setImportText("");
      await load();
      pushToast(
        t("claude.accounts.importDoneToast", finalImported, finalFailed),
        finalFailed > 0 && finalImported === 0 ? "bad" : "ok",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t("status.error"), "bad");
    } finally {
      setImporting(false);
    }
  };

  const columns: ColumnDef<ClaudeAccount>[] = [
    {
      key: "select",
      header: (
        <input
          ref={selectPageRef}
          type="checkbox"
          className="u-checkbox"
          disabled={pageRows.length === 0}
          checked={pageRows.length > 0 && pageCheckedCount === pageRows.length}
          onChange={(e) => {
            const checked = e.target.checked;
            setSelectedEmails((prev) => {
              const next = new Set(prev);
              for (const row of pageRows) {
                if (checked) next.add(row.email);
                else next.delete(row.email);
              }
              return next;
            });
          }}
          aria-label={t("claude.accounts.selectPage")}
        />
      ),
      className: "w-8",
      render: (a) => (
        <input
          type="checkbox"
          className="u-checkbox"
          checked={activeSelectedEmails.has(a.email)}
          onChange={(e) => {
            const checked = e.target.checked;
            setSelectedEmails((prev) => {
              const next = new Set(prev);
              if (checked) next.add(a.email);
              else next.delete(a.email);
              return next;
            });
          }}
          aria-label={a.email}
        />
      ),
    },
    {
      key: "index",
      header: t("claude.accounts.col.index"),
      align: "right",
      render: (_a, idx) => (
        <span className="font-mono text-xs text-[var(--text-3)] tabular-nums">{pageStart + idx + 1}</span>
      ),
    },
    {
      key: "email",
      header: t("claude.accounts.col.email"),
      render: (a) => (
        <div className="min-w-[170px]">
          <div className="font-mono text-xs font-medium text-[var(--text-1)]">{a.email}</div>
          <div className="flex items-center gap-2 text-[11px] tabular-nums">
            <span className="text-[var(--text-3)]">
              {t("claude.accounts.modelsCount", (a.models ?? []).length)}
            </span>
            {a.has_session !== undefined && (
              <span
                className={`inline-flex items-center gap-0.5 ${
                  a.has_session ? "text-[var(--ok)]" : "text-[var(--bad)]"
                }`}
              >
                <KeyRound className="h-2.5 w-2.5" strokeWidth={1.5} />
                <span>
                  {a.has_session ? t("claude.accounts.sessionOk") : t("claude.accounts.sessionMissing")}
                </span>
              </span>
            )}
          </div>
        </div>
      ),
    },
    {
      key: "status",
      header: t("common.status"),
      render: (a) => {
        const normalized = normalizeAccountStatus(a.status);
        return (
          <StatusTag tone={toStatusTagTone(statusTone(normalized))}>
            {t(`claude.accounts.status.${normalized}`)}
          </StatusTag>
        );
      },
    },
    {
      key: "plan",
      header: t("claude.accounts.col.plan"),
      render: (a) => (
        <span
          className="font-mono text-xs text-[var(--text-2)] whitespace-nowrap"
          title={a.subscription_plan || ""}
        >
          {formatClaudePlan(a.subscription_plan, t("claude.accounts.planUnknown"))}
        </span>
      ),
    },
    {
      key: "u5h",
      header: t("claude.accounts.col.usage5h"),
      render: (a) => <UsageCell account={a} windowKey="5h" nowMs={nowMs} locale={locale} t={t} />,
    },
    {
      key: "u7d",
      header: t("claude.accounts.col.usage7d"),
      render: (a) => <UsageCell account={a} windowKey="7d" nowMs={nowMs} locale={locale} t={t} />,
    },
    {
      key: "created",
      header: t("claude.accounts.col.created"),
      render: (a) => (
        <span className="font-mono text-xs text-[var(--text-2)] tabular-nums whitespace-nowrap">
          {isZeroGoTime(a.created_at) ? "—" : formatDateTime(a.created_at, locale)}
        </span>
      ),
    },
    {
      key: "survived",
      header: t("claude.accounts.col.survived"),
      render: (a) => (
        <span className="text-xs text-[var(--text-2)] tabular-nums whitespace-nowrap">
          {isZeroGoTime(a.created_at) ? "—" : formatSurvived(a.created_at, survivedLabels)}
        </span>
      ),
    },
    {
      key: "updated",
      header: t("claude.accounts.col.updated"),
      render: (a) => (
        <span className="font-mono text-xs text-[var(--text-2)] tabular-nums whitespace-nowrap">
          {isZeroGoTime(a.updated_at) ? "—" : formatDateTime(a.updated_at, locale)}
        </span>
      ),
    },
    {
      key: "actions",
      header: t("common.actions"),
      align: "right",
      render: (a) => (
        <div className="inline-flex items-center gap-1 whitespace-nowrap">
          <button
            type="button"
            disabled={refreshingEmail === a.email}
            onClick={() => void handleRefreshOne(a.email)}
            className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium disabled:opacity-50"
            title={t("common.refresh")}
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshingEmail === a.email ? "animate-spin" : ""}`} strokeWidth={1.5} />
            <span>{t("common.refresh")}</span>
          </button>
          <button
            type="button"
            onClick={() => setDetailAccount(a)}
            className="btn-secondary inline-flex h-7 items-center gap-1 px-2 text-xs font-medium"
            title={t("claude.accounts.detail")}
          >
            <Eye className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("claude.accounts.detail")}</span>
          </button>
          <button
            type="button"
            onClick={() => setDeleteTarget(a.email)}
            className="btn-danger inline-flex h-7 w-7 items-center justify-center"
            title={t("common.delete")}
            aria-label={t("common.delete")}
          >
            <Trash2 className="h-3.5 w-3.5" strokeWidth={1.5} />
          </button>
        </div>
      ),
    },
  ];

  return (
    <div className="lg:h-full lg:min-h-0 flex-1 flex flex-col gap-2.5">
      <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className="text-sm font-semibold text-[var(--text-1)] whitespace-nowrap">
            {t("claude.accounts.title")}
          </h1>

          <div className="seg-track flex flex-wrap items-center gap-0.5 p-0.5">
            {STATUS_FILTERS.map((st) => (
              <button
                key={st}
                type="button"
                onClick={() => {
                  setStatusFilter(st);
                  setPage(1);
                }}
                className={`seg-tab px-2 py-1 text-xs tabular-nums transition-colors ${
                  statusFilter === st
                    ? "seg-tab-active font-semibold"
                    : "font-medium"
                }`}
              >
                {t(`claude.accounts.status.${st}`)} ({counts[st]})
              </button>
            ))}
          </div>

          {activeSelectedEmails.size > 0 && (
            <div className="inline-flex items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2 py-1 text-xs text-[var(--accent-text)] tabular-nums">
              <span className="font-medium">
                {t("claude.accounts.selectedBadge", activeSelectedEmails.size)}
              </span>
              <button
                type="button"
                onClick={() => setSelectedEmails(new Set())}
                className="underline hover:opacity-80"
              >
                {t("claude.accounts.clearSelection")}
              </button>
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <input
            type="text"
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setPage(1);
            }}
            placeholder={t("claude.accounts.searchPlaceholder")}
            className="h-8 w-44 xl:w-52 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
          />

          <div ref={copyPopoverRef} className="relative">
            <button
              type="button"
              disabled={copyTargets.length === 0}
              aria-expanded={copyOpen}
              onClick={() => {
                setModelsOpen(false);
                setCopyOpen((v) => !v);
              }}
              className={`inline-flex h-8 items-center gap-1 px-2.5 text-xs font-medium tabular-nums disabled:opacity-50 ${
                copyOpen ? "btn-soft-blue" : "btn-secondary"
              }`}
            >
              <Copy className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
              <span>{t("claude.accounts.copyBulk", copyTargets.length)}</span>
              <ChevronDown className="h-3 w-3 shrink-0 opacity-70" strokeWidth={1.5} />
            </button>

            {copyOpen && (
              <div className="panel-surface absolute right-0 z-30 mt-1.5 w-72 p-1.5 shadow-[var(--shadow-md)] space-y-1">
                <div className="px-2 py-1 border-b border-[var(--border-1)] flex items-center justify-between gap-2">
                  <div className="min-w-0">
                    <div className="text-[11px] font-semibold text-[var(--text-1)]">
                      {t("claude.accounts.copyMenuTitle")}
                    </div>
                    <div className="text-[10px] text-[var(--text-3)] tabular-nums">
                      {activeSelectedEmails.size > 0
                        ? t("claude.accounts.copyScopeSelected", copyTargets.length)
                        : t("claude.accounts.copyScopeFiltered", copyTargets.length)}
                    </div>
                  </div>
                  {filtered.length > 0 && (
                    <button
                      type="button"
                      onClick={() =>
                        setSelectedEmails(new Set(filtered.map((a) => a.email)))
                      }
                      className="shrink-0 text-[10px] font-medium text-[var(--accent-text)] hover:underline"
                    >
                      {t("claude.accounts.selectFiltered", filtered.length)}
                    </button>
                  )}
                </div>

                <button
                  type="button"
                  onClick={() => void handleCopyEmailsBulk()}
                  className="flex w-full items-center gap-2 rounded-[var(--r-sm)] px-2 py-1.5 text-left text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)]"
                >
                  <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--text-3)]" strokeWidth={1.5} />
                  <span className="truncate">
                    {t("claude.accounts.copyEmails", copyTargets.length)}
                  </span>
                </button>

                <button
                  type="button"
                  disabled={exportingSecrets}
                  onClick={() => handleRequestSessionExport("session_keys")}
                  className="flex w-full items-center gap-2 rounded-[var(--r-sm)] px-2 py-1.5 text-left text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
                >
                  {requireReauthForReveal ? (
                    <Lock className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" strokeWidth={1.5} />
                  ) : (
                    <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" strokeWidth={1.5} />
                  )}
                  <span className="truncate">
                    {t("claude.accounts.copySessionKeys", copyTargets.length)}
                  </span>
                </button>

                <button
                  type="button"
                  disabled={exportingSecrets}
                  onClick={() => handleRequestSessionExport("email_session")}
                  className="flex w-full items-center gap-2 rounded-[var(--r-sm)] px-2 py-1.5 text-left text-xs text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
                >
                  {requireReauthForReveal ? (
                    <Lock className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" strokeWidth={1.5} />
                  ) : (
                    <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" strokeWidth={1.5} />
                  )}
                  <span className="truncate">
                    {t("claude.accounts.copyEmailSession", copyTargets.length)}
                  </span>
                </button>
              </div>
            )}
          </div>

          <div ref={modelsPopoverRef} className="relative">
            <button
              type="button"
              aria-expanded={modelsOpen}
              onClick={() => {
                setCopyOpen(false);
                setModelsOpen((v) => !v);
              }}
              className={`inline-flex h-8 items-center gap-1 px-2.5 text-xs font-medium tabular-nums ${
                modelsOpen ? "btn-soft-blue" : "btn-secondary"
              }`}
            >
              <Cpu className="h-3.5 w-3.5 shrink-0" strokeWidth={1.5} />
              <span>
                {t("claude.accounts.modelsPopover")} ({availableModels.length})
              </span>
              <ChevronDown className="h-3 w-3 shrink-0 opacity-70" strokeWidth={1.5} />
            </button>

            {modelsOpen && (
              <div className="panel-surface absolute right-0 z-30 mt-1.5 w-80 sm:w-[420px] p-3 space-y-2 shadow-[var(--shadow-md)]">
                <div className="flex items-center justify-between gap-2 border-b border-[var(--border-1)] pb-1.5">
                  <span className="text-xs font-semibold text-[var(--text-1)] tabular-nums">
                    {t("claude.accounts.availableModels", availableModels.length)}
                  </span>
                  <button
                    type="button"
                    onClick={() => setModelsOpen(false)}
                    className="text-[11px] text-[var(--text-3)] hover:text-[var(--text-1)]"
                  >
                    {t("common.close")}
                  </button>
                </div>
                {availableModels.length === 0 ? (
                  <p className="text-xs text-[var(--text-3)] py-2">{t("claude.accounts.noModels")}</p>
                ) : (
                  <div className="flex flex-wrap gap-1.5 max-h-60 overflow-y-auto pr-0.5">
                    {availableModels.map((modelId) => {
                      const isThinking = modelId.endsWith("-thinking");
                      return (
                        <button
                          key={modelId}
                          type="button"
                          onClick={() => void handleCopyModel(modelId)}
                          className={`inline-flex items-center gap-1 rounded-[var(--r-sm)] border px-2 py-0.5 font-mono text-[11px] transition-colors ${
                            isThinking
                              ? "border-[var(--border-2)] bg-[var(--warn-bg)] text-[var(--warn)] hover:border-[var(--warn)]"
                              : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-1)] hover:border-[var(--accent-border)] hover:bg-[var(--accent-soft)] hover:text-[var(--accent-text)]"
                          }`}
                          title={t("common.copy")}
                        >
                          {isThinking && (
                            <span className="rounded-[3px] border border-[var(--warn-border)] px-1 py-0 font-mono text-[10px] font-medium leading-tight">
                              Think
                            </span>
                          )}
                          <span>{modelId}</span>
                          <Copy className="h-2.5 w-2.5 opacity-60 shrink-0" />
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            )}
          </div>

          <button
            type="button"
            disabled={loading}
            onClick={() => void load()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
            title={t("claude.accounts.reloadList")}
          >
            <RotateCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} strokeWidth={1.5} />
            <span>{t("claude.accounts.reloadList")}</span>
          </button>

          <button
            type="button"
            disabled={refreshingAll || accounts.length === 0}
            onClick={() => void handleRefreshAll()}
            className="btn-secondary inline-flex h-8 items-center gap-1.5 px-2.5 text-xs font-medium disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshingAll ? "animate-spin" : ""}`} strokeWidth={1.5} />
            <span>{t("claude.accounts.refreshAll")}</span>
          </button>

          {counts.expired > 0 && (
            <button
              type="button"
              onClick={() => setDeleteExpiredOpen(true)}
              className="btn-danger inline-flex h-8 items-center px-2.5 text-xs font-medium"
            >
              {t("claude.accounts.deleteExpired")} ({counts.expired})
            </button>
          )}

          <button
            type="button"
            onClick={() => {
              setImportProgress(null);
              setImportLogs([]);
              setImportOpen(true);
            }}
            className="btn-primary inline-flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Plus className="h-3.5 w-3.5" strokeWidth={1.5} />
            <span>{t("claude.accounts.import")}</span>
          </button>
        </div>
      </div>

      {refreshProgress && (refreshingAll || refreshProgress.completed > 0) && (
        <div className="shrink-0 panel-surface px-3 py-2 space-y-1">
          <div className="flex items-center justify-between gap-2 text-xs text-[var(--text-2)] tabular-nums">
            <span>
              {t(
                "claude.accounts.refreshAllProgress",
                refreshProgress.completed,
                refreshProgress.total,
                refreshProgress.succeeded,
                refreshProgress.failed,
              )}
            </span>
            {!refreshingAll && (
              <button
                type="button"
                onClick={() => setRefreshProgress(null)}
                className="text-[var(--text-3)] hover:text-[var(--text-1)]"
              >
                {t("common.close")}
              </button>
            )}
          </div>
          <SegmentedMeter
            value={refreshProgress.completed}
            max={Math.max(1, refreshProgress.total)}
            segments={12}
            tone={refreshProgress.failed > 0 ? "warn" : "ok"}
            size="xs"
            ariaLabel={t("claude.accounts.refreshAll")}
          />
        </div>
      )}

      <div className="panel-surface flex-1 min-h-0 flex flex-col overflow-hidden">
        <DataTable
          rows={pageRows}
          columns={columns}
          rowKey={(a) => a.email}
          fillHeight
          emptyText={loading ? t("common.loading") : t("common.noData")}
        />
        <div className="shrink-0 border-t border-[var(--border-1)] px-3 py-1.5">
          <Pagination
            page={safePage}
            total={filtered.length}
            pageSize={pageSize}
            onPageChange={setPage}
            pageSizeOptions={[10, 20, 50, 100]}
            onPageSizeChange={(next) => {
              setPageSize(next);
              setPage(1);
            }}
            prevLabel={t("common.prev")}
            nextLabel={t("common.next")}
            perPageLabel={t("common.perPage")}
            labelInfo={t("common.pageOf", safePage, totalPages, formatNumber(filtered.length, locale))}
          />
        </div>
      </div>

      <AccountDetailModal account={detailAccount} nowMs={nowMs} onClose={() => setDetailAccount(null)} />

      <PromptModal
        open={pendingExport !== null}
        title={t("claude.accounts.copyPasswordTitle")}
        label={t("claude.accounts.copyPasswordPrompt", pendingExport?.emails.length ?? 0)}
        inputType="password"
        confirmLabel={t("claude.accounts.copyPasswordConfirm")}
        cancelLabel={t("common.cancel")}
        busy={exportingSecrets}
        onCancel={() => setPendingExport(null)}
        onSubmit={(pw) => void handleExportSubmit(pw)}
      />

      <ConfirmModal
        open={deleteTarget !== null}
        title={t("claude.accounts.deleteTitle")}
        message={deleteTarget ? t("claude.accounts.deleteConfirm", deleteTarget) : ""}
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={deleting}
        onConfirm={() => void confirmDeleteOne()}
        onCancel={() => setDeleteTarget(null)}
      />

      <ConfirmModal
        open={deleteExpiredOpen}
        title={t("claude.accounts.deleteExpiredTitle")}
        message={t("claude.accounts.deleteExpiredConfirm", counts.expired)}
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        danger
        busy={deleting}
        onConfirm={() => void confirmDeleteExpired()}
        onCancel={() => setDeleteExpiredOpen(false)}
      />

      <Modal open={importOpen} onClose={() => setImportOpen(false)} title={t("claude.accounts.importTitle")}>
        <form onSubmit={handleImportSubmit} className="space-y-3">
          <p className="text-xs text-[var(--text-2)]">{t("claude.accounts.importHint")}</p>
          <textarea
            rows={5}
            required
            value={importText}
            onChange={(e) => setImportText(e.target.value)}
            placeholder="sk-ant-sid01-..."
            className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-3 font-mono text-xs text-[var(--text-1)] outline-none placeholder:text-[var(--text-3)] focus:border-[var(--accent-border)]"
          />

          {importProgress && (importProgress.total ?? 0) > 0 && (
            <div className="panel-subtle p-3 space-y-2">
              <div className="text-xs text-[var(--text-1)] tabular-nums">
                {t(
                  "claude.accounts.importProgress",
                  importProgress.completed ?? 0,
                  importProgress.total ?? 0,
                  importProgress.imported ?? 0,
                  importProgress.failed ?? 0,
                )}
              </div>
              <SegmentedMeter
                value={importProgress.completed ?? 0}
                max={importProgress.total || 1}
                segments={12}
                tone="primary"
                size="xs"
                ariaLabel={t("claude.accounts.importTitle")}
              />
              {importLogs.length > 0 && (
                <pre className="max-h-36 overflow-y-auto font-mono text-[11px] text-[var(--text-2)]">
                  {importLogs.join("\n")}
                </pre>
              )}
            </div>
          )}

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setImportOpen(false)}
              className="btn-secondary inline-flex h-8 items-center px-3 text-xs font-medium"
            >
              {t("common.close")}
            </button>
            <button
              type="submit"
              disabled={importing}
              className="btn-primary inline-flex h-8 items-center px-3.5 text-xs font-medium disabled:opacity-60"
            >
              {importing ? t("common.loading") : t("claude.accounts.importStart")}
            </button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
