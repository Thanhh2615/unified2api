import { useCallback, useEffect, useState, type FormEvent } from "react";
import { ArrowDown, ArrowUp, Check, ChevronDown, ChevronRight, RefreshCw, Save } from "lucide-react";
import { opencodeApi } from "../api";
import type { OpenCodeRotationSnapshot } from "../types";
import { localizeRotationReason, mergeRotationLiveState, normalizeRotationSnapshot, resolveRotationModelState, summarizeRotationGroup } from "../helpers";
import { useI18n } from "../../../i18n";
import { Badge } from "../../../components/Badge";
import { ConfirmModal } from "../../../components/ConfirmModal";
import { useToast } from "../../../components/Toast";
import { formatDateTime } from "../../../lib/format";

export function OpenCodeRotationPage() {
  const { t, locale } = useI18n();
  const { pushToast } = useToast();

  const [snapshot, setSnapshot] = useState<OpenCodeRotationSnapshot | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [switchingKey, setSwitchingKey] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  const [discardConfirmOpen, setDiscardConfirmOpen] = useState(false);
  const [expandedSwitches, setExpandedSwitches] = useState<Record<string, boolean>>({});

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const raw = await opencodeApi.getRotation();
      setSnapshot(normalizeRotationSnapshot(raw));
      setDirty(false);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setLoading(false);
    }
  }, [pushToast]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleRefresh = () => {
    if (dirty) {
      setDiscardConfirmOpen(true);
      return;
    }
    void load();
  };

  const handleMove = (groupId: "sota" | "sweet", index: number, delta: -1 | 1) => {
    setSnapshot((prev) => {
      if (!prev) return prev;
      const groups = prev.groups.map((g) => {
        if (g.id !== groupId) return g;
        const target = index + delta;
        if (target < 0 || target >= g.order.length) return g;
        const nextOrder = [...g.order];
        const current = nextOrder[index];
        const swapped = nextOrder[target];
        if (current === undefined || swapped === undefined) return g;
        nextOrder[index] = swapped;
        nextOrder[target] = current;
        return { ...g, order: nextOrder };
      });
      return { ...prev, groups };
    });
    setDirty(true);
  };

  const handleAliasChange = (groupId: "sota" | "sweet", alias: string) => {
    setSnapshot((prev) => {
      if (!prev) return prev;
      return {
        ...prev,
        groups: prev.groups.map((g) => (g.id === groupId ? { ...g, alias } : g)),
      };
    });
    setDirty(true);
  };

  const handleSelectCurrent = async (groupId: "sota" | "sweet", model: string) => {
    const key = `${groupId}:${model}`;
    setSwitchingKey(key);
    try {
      const live = normalizeRotationSnapshot(await opencodeApi.selectRotation(groupId, model));
      // Keep unsaved alias/order edits while refreshing operational state
      setSnapshot((prev) => prev && dirty ? mergeRotationLiveState(prev, live) : live);
      pushToast(t("oc.rotation.switched"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSwitchingKey(null);
    }
  };

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (!snapshot) return;
    setSaving(true);
    try {
      const body: Record<string, unknown> = {
        first_output_seconds: Number(snapshot.first_output_seconds),
      };
      for (const group of snapshot.groups) {
        body[group.id] = { alias: group.alias.trim(), order: group.order };
      }
      const saved = normalizeRotationSnapshot(await opencodeApi.saveRotation(body));
      setSnapshot(saved);
      setDirty(false);
      pushToast(t("oc.rotation.saved"), "ok");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : String(err), "bad");
    } finally {
      setSaving(false);
    }
  };

  const busy = loading || saving || switchingKey !== null;
  const nowMs = Date.now();
  const attemptsReversed = [...(snapshot?.attempts ?? [])].reverse();

  return (
    <form
      onSubmit={(e) => void handleSave(e)}
      className="lg:h-full min-h-0 flex-1 flex flex-col gap-2.5"
    >
      {/* Header & Timeout Control */}
      <div className="panel-surface shrink-0 flex flex-col gap-1 px-3 py-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5 min-w-0">
            <h1 className="text-[20px] font-semibold tracking-[-0.02em] leading-tight text-[var(--text-1)]">
              {t("oc.rotation.title")}
            </h1>
            <p
              className={`text-xs ${
                snapshot?.persistence_error ? "text-[var(--bad)] font-medium" : "text-[var(--text-2)]"
              }`}
            >
              {snapshot?.persistence_error || t("oc.rotation.status")}
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <div className="inline-flex items-center gap-1.5">
              <label
                htmlFor="oc-rotation-timeout"
                className="text-xs font-medium text-[var(--text-2)] whitespace-nowrap"
              >
                {t("oc.rotation.firstOutput")}
              </label>
              <input
                id="oc-rotation-timeout"
                type="number"
                min={1}
                max={300}
                disabled={busy || !snapshot}
                value={snapshot?.first_output_seconds ?? ""}
                onChange={(e) => {
                  const nextVal = Number(e.target.value);
                  setSnapshot((prev) =>
                    prev ? { ...prev, first_output_seconds: nextVal } : prev,
                  );
                  setDirty(true);
                }}
                className="w-20 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-1)] tabular-nums"
              />
            </div>

            <button
              type="button"
              disabled={busy}
              onClick={handleRefresh}
              className="inline-flex items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50 transition-colors"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
                strokeWidth={1.75}
              />
              <span>{t("oc.common.refresh")}</span>
            </button>

            <button
              type="submit"
              disabled={busy || !dirty || !snapshot}
              className="btn-primary inline-flex items-center gap-1 px-3 py-1 text-xs font-medium disabled:opacity-50"
            >
              <Save className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("oc.common.save")}</span>
            </button>
          </div>
        </div>

        <p className="text-[11px] text-[var(--text-3)]">
          {t("oc.rotation.hintCap")} · {t("oc.rotation.hintManualClear")}
        </p>
      </div>

      {/* Rotation groups and request history */}
      <div className="flex-1 min-h-0 overflow-y-auto grid grid-cols-1 xl:grid-cols-12 items-start gap-2.5 pr-0.5">
        {/* Left: SOTA & Sweet Group Cards */}
        <div className="xl:col-span-7 flex flex-col gap-2.5 min-h-0">
          {(snapshot?.groups ?? []).map((group) => {
            const { currentState, readyCount } = summarizeRotationGroup(group, nowMs);
            const recentSwitches = group.switches.slice(-5).reverse();
            const isSwitchesOpen = Boolean(expandedSwitches[group.id]);

            return (
              <section
                key={group.id}
                className="panel-surface min-w-0 flex flex-col gap-2 p-3"
              >
                <div className="shrink-0 flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2 min-w-0">
                    <h2 className="text-sm font-semibold text-[var(--text-1)] whitespace-nowrap">
                      {t(`oc.rotation.group.${group.id}`)}
                    </h2>
                    <div className="inline-flex items-center gap-1.5">
                      <label
                        htmlFor={`oc-rot-alias-${group.id}`}
                        className="text-[11px] font-medium text-[var(--text-3)] whitespace-nowrap"
                      >
                        {t("oc.rotation.alias")}
                      </label>
                      <input
                        id={`oc-rot-alias-${group.id}`}
                        type="text"
                        required
                        maxLength={64}
                        disabled={busy}
                        value={group.alias}
                        onChange={(e) => handleAliasChange(group.id, e.target.value)}
                        className="w-36 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 font-mono text-xs text-[var(--text-1)]"
                      />
                    </div>
                  </div>
                  <Badge tone={currentState === "ready" ? "ok" : currentState === "paused" ? "warn" : "neutral"}>
                    {t(`oc.rotation.currentState.${currentState}`, group.current)}
                  </Badge>
                </div>
                <p className="text-xs text-[var(--text-2)]">
                  {t("oc.rotation.readyCount", readyCount, group.order.length)}
                  {readyCount === 0 && <> {t("oc.rotation.readyHint")} <a className="underline" href="#opencode/config">{t("oc.cfg.tab.service")}</a> · <a className="underline" href="#opencode/quotas">{t("oc.quotas.catalogTitle")}</a></>}
                </p>
                <div className="max-h-72 overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
                  <table className="w-full border-collapse text-left text-xs">
                    <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                      <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                        <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.order")}</th>
                        <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.model")}</th>
                        <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.state")}</th>
                        <th className="px-2 py-1.5 text-right font-medium">
                          {t("oc.rotation.col.action")}
                        </th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-[var(--border-1)]">
                      {group.order.length === 0 ? (
                        <tr>
                          <td colSpan={4} className="px-2.5 py-5 text-center text-[var(--text-3)]">
                            {t("oc.rotation.waitingCatalog")}
                          </td>
                        </tr>
                      ) : (
                        group.order.map((model, idx) => {
                          const state = resolveRotationModelState(group, model, nowMs);
                          const until = group.paused[model];
                          const isCurrent = model === group.current;
                          const isSwitching = switchingKey === `${group.id}:${model}`;

                          return (
                            <tr
                              key={model}
                              className={`hover:bg-[var(--surface-2)] transition-colors ${
                                isCurrent && state === "ready" ? "bg-[var(--accent-soft)]" : ""
                              }`}
                            >
                              <td className="px-2 py-1 font-mono tabular-nums text-[var(--text-3)]">
                                {idx + 1}
                              </td>
                              <td className="px-2 py-1 font-mono text-[var(--text-1)]">{model}</td>
                              <td className="px-2 py-1 whitespace-nowrap">
                                {state === "unavailable" ? (
                                  <Badge tone="bad">{t("oc.rotation.state.unavailable")}</Badge>
                                ) : state === "paused" && until ? (
                                  <Badge tone="warn">
                                    {t(
                                      "oc.rotation.state.pausedUntil",
                                      formatDateTime(until, locale),
                                    )}
                                  </Badge>
                                ) : isCurrent ? (
                                  <Badge tone="ok">{t("oc.rotation.state.inUse")}</Badge>
                                ) : (
                                  <Badge tone="neutral">{t("oc.rotation.state.available")}</Badge>
                                )}
                              </td>
                              <td className="px-2 py-1 text-right whitespace-nowrap">
                                <div className="inline-flex items-center gap-1">
                                  <button
                                    type="button"
                                    disabled={busy || idx === 0}
                                    aria-label={`${model} ${t("oc.rotation.moveUp")}`}
                                    onClick={() => handleMove(group.id, idx, -1)}
                                    className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] p-0.5 text-[var(--text-2)] hover:bg-[var(--surface-2)] disabled:opacity-35 transition-colors"
                                  >
                                    <ArrowUp className="h-3 w-3" strokeWidth={1.75} />
                                  </button>
                                  <button
                                    type="button"
                                    disabled={busy || idx === group.order.length - 1}
                                    aria-label={`${model} ${t("oc.rotation.moveDown")}`}
                                    onClick={() => handleMove(group.id, idx, 1)}
                                    className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] p-0.5 text-[var(--text-2)] hover:bg-[var(--surface-2)] disabled:opacity-35 transition-colors"
                                  >
                                    <ArrowDown className="h-3 w-3" strokeWidth={1.75} />
                                  </button>
                                  <button
                                    type="button"
                                    disabled={busy || state === "unavailable"}
                                    aria-busy={isSwitching}
                                    onClick={() => void handleSelectCurrent(group.id, model)}
                                    className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-1.5 py-0.5 text-[11px] text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-40 transition-colors"
                                  >
                                    <Check className="h-3 w-3" strokeWidth={1.75} />
                                    <span>{t(isSwitching ? "oc.common.loading" : "oc.rotation.setCurrent")}</span>
                                  </button>
                                </div>
                              </td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>

                {/* Collapsible Recent Switches Strip */}
                <div className="panel-subtle shrink-0 flex flex-col px-2.5 py-1.5">
                  <button
                    type="button"
                    onClick={() =>
                      setExpandedSwitches((prev) => ({ ...prev, [group.id]: !prev[group.id] }))
                    }
                    aria-expanded={isSwitchesOpen}
                    className="flex items-center justify-between gap-2 text-left text-[11px] font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
                  >
                    <span className="inline-flex items-center gap-1">
                      {isSwitchesOpen ? (
                        <ChevronDown className="h-3 w-3" strokeWidth={1.75} />
                      ) : (
                        <ChevronRight className="h-3 w-3" strokeWidth={1.75} />
                      )}
                      <span>{t("oc.rotation.switches")}</span>
                    </span>
                    <span className="font-mono tabular-nums text-[var(--text-3)]">
                      {recentSwitches.length}
                    </span>
                  </button>

                  {isSwitchesOpen && (
                    <div className="mt-1.5 border-t border-[var(--border-1)] pt-1.5">
                      {recentSwitches.length === 0 ? (
                        <p className="text-[11px] text-[var(--text-3)]">
                          {t("oc.rotation.noSwitches")}
                        </p>
                      ) : (
                        <ul className="flex flex-col gap-0.5 text-[11px] text-[var(--text-2)]">
                          {recentSwitches.map((sw, i) => (
                            <li key={`${sw.time}-${i}`} className="font-mono tabular-nums">
                              {formatDateTime(sw.time, locale)} · {sw.from} → {sw.to} ·{" "}
                              <span className="font-sans text-[var(--text-1)]">
                                {localizeRotationReason(sw.reason, t)}
                              </span>
                            </li>
                          ))}
                        </ul>
                      )}
                    </div>
                  )}
                </div>
              </section>
            );
          })}
        </div>

        {/* Right: Full-Height Recent Attempts Table */}
        <div className="xl:col-span-5 panel-surface flex flex-col min-w-0 gap-2 p-3">
          <div className="shrink-0 flex items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-[var(--text-1)]">
              {t("oc.rotation.attempts")}
            </h2>
            <span className="font-mono text-[11px] text-[var(--text-3)] tabular-nums">
              {attemptsReversed.length}
            </span>
          </div>

          <div className="max-h-[60vh] overflow-auto rounded-[var(--r-sm)] border border-[var(--border-1)]">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 z-10 bg-[var(--surface-2)]">
                <tr className="border-b border-[var(--border-1)] text-[11px] text-[var(--text-3)]">
                  <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.time")}</th>
                  <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.request")}</th>
                  <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.alias")}</th>
                  <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.model")}</th>
                  <th className="px-2 py-1.5 text-right font-medium">
                    {t("oc.rotation.col.number")}
                  </th>
                  <th className="px-2 py-1.5 font-medium">{t("oc.rotation.col.outcome")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-1)]">
                {attemptsReversed.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-2.5 py-8 text-center text-[var(--text-3)]">
                      {t("oc.rotation.attemptsEmpty")}
                    </td>
                  </tr>
                ) : (
                  attemptsReversed.map((att, idx) => (
                    <tr
                      key={`${att.time}-${att.request}-${idx}`}
                      className="hover:bg-[var(--surface-2)] transition-colors"
                    >
                      <td className="px-2 py-1 font-mono tabular-nums text-[var(--text-2)] whitespace-nowrap">
                        {formatDateTime(att.time, locale)}
                      </td>
                      <td className="px-2 py-1 font-mono text-[var(--text-2)]">{att.request}</td>
                      <td className="px-2 py-1 text-[var(--text-1)]">{att.alias}</td>
                      <td className="px-2 py-1 font-mono text-[var(--text-1)]">{att.model}</td>
                      <td className="px-2 py-1 text-right font-mono tabular-nums text-[var(--text-2)]">
                        {att.number}
                      </td>
                      <td className="px-2 py-1 whitespace-nowrap">
                        <Badge tone={att.outcome === "success" ? "ok" : "warn"}>
                          {localizeRotationReason(att.outcome, t)}
                        </Badge>
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <ConfirmModal
        open={discardConfirmOpen}
        danger
        title={t("common.refresh")}
        message={t("oc.rotation.discardDraft")}
        confirmLabel={t("common.confirm")}
        cancelLabel={t("common.cancel")}
        onConfirm={() => {
          setDiscardConfirmOpen(false);
          void load();
        }}
        onCancel={() => setDiscardConfirmOpen(false)}
      />
    </form>
  );
}
