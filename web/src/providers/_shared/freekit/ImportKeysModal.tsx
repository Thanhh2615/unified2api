import { useEffect, useState, type FormEvent } from "react";
import { Modal } from "../../../components/Modal";
import { Badge } from "../../../components/Badge";
import { StatusBar } from "../../../components/StatusIndicator";
import { useToast } from "../../../components/Toast";
import { formatNumber } from "../../../lib/format";
import { isFreeMirrorProviderId } from "../../../lib/routing";
import { claudeApi } from "../../claude/api";
import { createFreeKitApi } from "./api";
import {
  FREE_MIRROR_PROVIDERS,
  isFreeProviderId,
  isManagedPeerProviderId,
  parseBatchKeyLines,
} from "./helpers";
import { useFreeKitI18n } from "./i18n";
import type { FreeMirrorProviderId, ParsedBatchKeyEntry } from "./types";

interface ImportResultRow {
  id: string;
  providerId: string;
  name: string;
  ok: boolean;
  detail: string;
  latencyMs?: number;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function ImportKeysModal({
  open,
  defaultProvider,
  onClose,
  onImported,
}: {
  open: boolean;
  defaultProvider: "all" | FreeMirrorProviderId;
  onClose: () => void;
  onImported: () => void;
}) {
  const { t, locale } = useFreeKitI18n();
  const { pushToast } = useToast();
  const [target, setTarget] = useState<"auto" | FreeMirrorProviderId>("auto");
  const [rawText, setRawText] = useState("");
  const [running, setRunning] = useState(false);
  const [totalCount, setTotalCount] = useState(0);
  const [doneCount, setDoneCount] = useState(0);
  const [counts, setCounts] = useState({ added: 0, skipped: 0, invalid: 0 });
  const [rows, setRows] = useState<ImportResultRow[]>([]);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setTarget(defaultProvider === "all" ? "auto" : defaultProvider);
    setError("");
    setRows([]);
    setTotalCount(0);
    setDoneCount(0);
    setCounts({ added: 0, skipped: 0, invalid: 0 });
  }, [defaultProvider, open]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!rawText.trim()) {
      setError(t("freekit.import.emptyError"));
      return;
    }

    const fallbackPid = target === "auto" ? undefined : target;
    const parsed = parseBatchKeyLines(rawText, fallbackPid);
    if (parsed.length === 0) {
      setError(t("freekit.import.emptyError"));
      return;
    }

    const grouped = new Map<FreeMirrorProviderId, ParsedBatchKeyEntry[]>();
    for (const item of parsed) {
      const pid = target === "auto" ? item.provider_id : target;
      if (!pid) {
        setError(t("freekit.import.noTargetError"));
        return;
      }
      const list = grouped.get(pid) ?? [];
      list.push(item);
      grouped.set(pid, list);
    }

    setRunning(true);
    setError("");
    setRows([]);
    setTotalCount(parsed.length);
    setDoneCount(0);
    setCounts({ added: 0, skipped: 0, invalid: 0 });

    let totalAdded = 0;
    let totalSkipped = 0;
    let totalInvalid = 0;
    let processed = 0;

    try {
      for (const [pid, items] of grouped.entries()) {
        if (pid === "claude") {
          const sessionKeys = items.map((i) => i.api_key).join("\n");
          let claudeImported = 0;
          let claudeFailed = 0;
          await claudeApi.importAccountsSSE(sessionKeys, (_ev, data) => {
            if (!isRecord(data)) return;
            if (typeof data["imported"] === "number") claudeImported = data["imported"];
            if (typeof data["failed"] === "number") claudeFailed = data["failed"];
            if (typeof data["email"] === "string" || typeof data["error"] === "string") {
              processed += 1;
              const ok = !data["error"];
              setDoneCount(processed);
              setRows((prev) => [
                ...prev,
                {
                  id: `cl-${processed}`,
                  providerId: "claude",
                  name: typeof data["email"] === "string" ? data["email"] : `claude-${processed}`,
                  ok,
                  detail:
                    typeof data["error"] === "string"
                      ? data["error"]
                      : t("freekit.status.ok"),
                },
              ]);
            }
          });
          totalAdded += claudeImported;
          totalInvalid += claudeFailed;
          setCounts({ added: totalAdded, skipped: totalSkipped, invalid: totalInvalid });
          continue;
        }

        if (!isFreeProviderId(pid)) continue;
        const api = createFreeKitApi(pid);
        let groupDone = false;
        await api.importKeysSSE(
          {
            keys: items.map((entry) => ({
              name: entry.name,
              api_key: entry.api_key,
              ...(entry.account_id ? { account_id: entry.account_id } : {}),
              ...(entry.note ? { note: entry.note } : {}),
              ...(entry.quota_group ? { quota_group: entry.quota_group } : {}),
            })),
            validate: true,
          },
          (eventName, data) => {
            if (!isRecord(data)) return;
            const kind = typeof data["type"] === "string" ? data["type"] : eventName;
            if (kind === "progress") {
              processed += 1;
              const ok = data["ok"] === true;
              const name =
                typeof data["name"] === "string" && data["name"]
                  ? data["name"]
                  : `${pid}-${processed}`;
              const tier = typeof data["tier_info"] === "string" ? data["tier_info"] : "";
              const msg = typeof data["message"] === "string" ? data["message"] : "";
              const status = data["status"];
              const detail = msg || tier || (status ? `HTTP ${String(status)}` : t("freekit.status.ok"));
              const latencyMs = typeof data["latency_ms"] === "number" ? data["latency_ms"] : undefined;
              setDoneCount(processed);
              setRows((prev) => [
                ...prev,
                {
                  id: `${pid}-${processed}`,
                  providerId: pid,
                  name,
                  ok,
                  detail,
                  latencyMs,
                },
              ]);
            } else if (kind === "done") {
              groupDone = true;
              totalAdded += typeof data["added"] === "number" ? data["added"] : 0;
              totalSkipped += typeof data["skipped"] === "number" ? data["skipped"] : 0;
              totalInvalid += typeof data["invalid"] === "number" ? data["invalid"] : 0;
              setCounts({ added: totalAdded, skipped: totalSkipped, invalid: totalInvalid });
            } else if (kind === "error" && typeof data["message"] === "string") {
              setError(data["message"]);
            }
          },
        );
        if (!groupDone && processed === 0) {
          processed += items.length;
          setDoneCount(processed);
        }
      }

      pushToast(
        t("freekit.import.summaryDone", totalAdded, totalSkipped, totalInvalid),
        totalInvalid > 0 && totalAdded === 0 ? "bad" : "ok",
      );
      if (totalAdded > 0) {
        setRawText("");
      }
      onImported();
    } catch (err) {
      const msg = err instanceof Error ? err.message : t("status.error");
      setError(msg);
      pushToast(msg, "bad");
    } finally {
      setRunning(false);
    }
  };

  const pct = totalCount > 0 ? Math.min(100, Math.round((doneCount / totalCount) * 100)) : 0;

  return (
    <Modal
      open={open}
      onClose={() => {
        if (!running) onClose();
      }}
      title={t("freekit.import.title")}
      subtitle={t("freekit.import.subtitle")}
      maxWidth="max-w-2xl"
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-2">
          <span className="text-xs text-[var(--text-2)] tabular-nums">
            {totalCount > 0
              ? t("freekit.import.summaryDone", counts.added, counts.skipped, counts.invalid)
              : t("freekit.import.summaryIdle")}
          </span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              disabled={running}
              onClick={onClose}
              className="inline-flex h-8 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              {t("common.close")}
            </button>
            <button
              type="submit"
              form="freekit-import-form"
              disabled={running || !rawText.trim()}
              className="btn-accent inline-flex h-8 items-center px-3 text-xs font-medium disabled:opacity-50"
            >
              {running
                ? t("freekit.import.running", doneCount, totalCount)
                : t("freekit.import.start")}
            </button>
          </div>
        </div>
      }
    >
      <form id="freekit-import-form" onSubmit={(e) => void handleSubmit(e)} className="space-y-3">
        <label className="block space-y-1">
          <span className="block text-xs font-medium text-[var(--text-2)]">
            {t("freekit.import.providerLabel")}
          </span>
          <select
            value={target}
            disabled={running}
            onChange={(e) => {
              const v = e.target.value;
              if (v === "auto") {
                setTarget("auto");
                return;
              }
              if (isFreeMirrorProviderId(v)) {
                const matched = FREE_MIRROR_PROVIDERS.find((p) => p.id === v);
                if (matched) setTarget(matched.id);
              }
            }}
            className="h-8 w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-3 text-xs text-[var(--text-1)]"
          >
            <option value="auto">{t("freekit.import.autoDetect")}</option>
            {FREE_MIRROR_PROVIDERS.filter((p) => p.id === "claude" || !isManagedPeerProviderId(p.id)).map((p) => (
              <option key={p.id} value={p.id}>
                {p.name} ({p.keyPrefix}…)
              </option>
            ))}
          </select>
        </label>

        <textarea
          rows={5}
          value={rawText}
          disabled={running}
          onChange={(e) => setRawText(e.target.value)}
          placeholder={t("freekit.import.placeholder")}
          aria-label={t("freekit.import.title")}
          spellCheck={false}
          className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface-2)] px-3 py-2 font-mono text-xs leading-relaxed text-[var(--text-1)]"
        />

        <p className="text-[11px] text-[var(--text-3)]">{t("freekit.import.hint")}</p>

        <div className="flex items-center gap-3">
          <progress
            className="usage-meter flex-1"
            data-tone={counts.invalid > 0 && counts.added === 0 ? "bad" : "ok"}
            max={100}
            value={pct}
          />
          <span className="font-mono text-xs text-[var(--text-2)] tabular-nums">
            {totalCount > 0
              ? `${formatNumber(doneCount, locale)} / ${formatNumber(totalCount, locale)}`
              : t("freekit.import.ready")}
          </span>
        </div>

        {error && (
          <div role="alert" className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-2 text-xs text-[var(--bad)]">
            {error}
          </div>
        )}

        {rows.length > 0 && (
          <div className="max-h-48 overflow-y-auto rounded-[var(--r-md)] border border-[var(--border-1)] divide-y divide-[var(--border-1)]">
            {rows.map((row) => (
              <div
                key={row.id}
                className="flex items-center justify-between gap-2 px-3 py-1.5 text-xs"
              >
                <div className="flex min-w-0 items-center gap-2">
                  <StatusBar tone={row.ok ? "ok" : "bad"} size="xs" />
                  <span className="font-mono text-[11px] text-[var(--text-3)]">{row.providerId}</span>
                  <span className="font-mono font-medium text-[var(--text-1)] truncate">
                    {row.name}
                  </span>
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  <Badge tone={row.ok ? "ok" : "bad"}>{row.detail}</Badge>
                  {row.latencyMs !== undefined && (
                    <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
                      {row.latencyMs.toLocaleString(locale)} ms
                    </span>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </form>
    </Modal>
  );
}
