import { useMemo, useState } from "react";
import { useI18n } from "../../i18n";
import type { ProviderScopeDraft } from "../../lib/scopes";
import type { ProviderKeyScopeMode } from "../../types/hub";
import { Badge } from "../../components/Badge";

export interface ProviderScopeAccountItem {
  id: string;
  name: string;
  subtitle?: string;
  status: string;
  enabled: boolean;
  plan?: string;
  plans?: string[];
}

function accountStatusTone(status: string): "ok" | "warn" | "bad" | "neutral" {
  switch (status.toLowerCase()) {
    case "ok":
    case "active":
      return "ok";
    case "rate_limited":
    case "cooldown":
    case "paused":
      return "warn";
    case "auth_error":
    case "error":
    case "invalid":
      return "bad";
    default:
      return "neutral";
  }
}

export interface ProviderAccountScopePickerLabels {
  title: string;
  allLabel: string;
  accountsLabel: string;
  plansLabel: string;
  accountsHint: string;
  plansHint: string;
  searchPlaceholder: string;
  noAccounts: string;
}

export function ProviderAccountScopePicker({
  draft,
  onChange,
  accounts,
  labels,
  formatPlan,
  presetPlans = [],
}: {
  draft: ProviderScopeDraft;
  onChange: (next: ProviderScopeDraft) => void;
  accounts: readonly ProviderScopeAccountItem[];
  labels: ProviderAccountScopePickerLabels;
  formatPlan: (plan: string, fallback?: string) => string;
  presetPlans?: readonly string[];
}) {
  const { t } = useI18n();
  const [accountSearch, setAccountSearch] = useState("");

  const selectedAccounts = useMemo(() => new Set(draft.accounts), [draft.accounts]);
  const selectedPlans = useMemo(() => new Set(draft.plans), [draft.plans]);

  const accountItems = useMemo(() => {
    const byId = new Map(accounts.map((a) => [a.id, a]));
    const combined: Array<ProviderScopeAccountItem & { missing: boolean }> = accounts.map((a) => ({
      ...a,
      missing: false,
    }));
    for (const id of draft.accounts) {
      if (!byId.has(id)) {
        combined.push({
          id,
          name: id,
          status: "missing",
          enabled: false,
          missing: true,
        });
      }
    }
    const q = accountSearch.trim().toLowerCase();
    if (!q) return combined;
    return combined.filter((item) => {
      const plan = item.plan ?? "";
      return (
        item.id.toLowerCase().includes(q) ||
        item.name.toLowerCase().includes(q) ||
        (item.subtitle ?? "").toLowerCase().includes(q) ||
        plan.toLowerCase().includes(q) ||
        formatPlan(plan, "").toLowerCase().includes(q)
      );
    });
  }, [accounts, draft.accounts, accountSearch, formatPlan]);

  const planItems = useMemo(() => {
    const counts = new Map<string, number>();
    for (const acc of accounts) {
      const tags = new Set<string>();
      if (acc.plan && acc.plan.trim()) tags.add(acc.plan.trim());
      for (const p of acc.plans ?? []) {
        if (p.trim()) tags.add(p.trim());
      }
      for (const tag of tags) {
        counts.set(tag, (counts.get(tag) ?? 0) + 1);
      }
    }
    const allPlans = new Set([...presetPlans, ...counts.keys(), ...draft.plans]);
    return Array.from(allPlans)
      .filter((p) => p.trim() !== "")
      .sort((a, b) => a.localeCompare(b))
      .map((plan) => ({ plan, count: counts.get(plan) ?? 0 }));
  }, [accounts, draft.plans, presetPlans]);

  const toggleAccount = (id: string) => {
    const next = new Set(draft.accounts);
    if (next.has(id)) {
      next.delete(id);
    } else {
      next.add(id);
    }
    onChange({ ...draft, accounts: Array.from(next) });
  };

  const selectAllFilteredAccounts = () => {
    const next = new Set(draft.accounts);
    for (const item of accountItems) {
      next.add(item.id);
    }
    onChange({ ...draft, accounts: Array.from(next) });
  };

  const togglePlan = (plan: string) => {
    const next = new Set(draft.plans);
    if (next.has(plan)) {
      next.delete(plan);
    } else {
      next.add(plan);
    }
    onChange({ ...draft, plans: Array.from(next) });
  };

  const modes: Array<{ id: ProviderKeyScopeMode; label: string }> = [
    { id: "all", label: labels.allLabel },
    { id: "accounts", label: labels.accountsLabel },
    { id: "plans", label: labels.plansLabel },
  ];

  return (
    <div className="space-y-1.5 rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] p-2.5">
      <span className="block text-xs font-medium text-[var(--text-2)]">{labels.title}</span>
      <div className="grid grid-cols-3 gap-1" role="radiogroup" aria-label={labels.title}>
        {modes.map((m) => {
          const active = draft.mode === m.id;
          return (
            <button
              key={m.id}
              type="button"
              role="radio"
              aria-checked={active}
              onClick={() => onChange({ ...draft, mode: m.id })}
              className={`rounded-[var(--r-sm)] border px-2 py-1 text-[11px] font-medium transition-colors truncate ${
                active
                  ? "border-[var(--accent-border)] bg-[var(--accent-soft)] text-[var(--accent-text)]"
                  : "border-[var(--border-1)] bg-[var(--surface)] text-[var(--text-2)] hover:text-[var(--text-1)]"
              }`}
              title={m.label}
            >
              {m.label}
            </button>
          );
        })}
      </div>

      {draft.mode === "accounts" && (
        <div className="space-y-1.5 pt-1">
          <p className="text-[11px] text-[var(--text-3)]">{labels.accountsHint}</p>
          <div className="flex flex-wrap items-center justify-between gap-1.5 text-[11px]">
            <span className="font-medium text-[var(--text-2)] tabular-nums">
              {t("hub.keys.claudeScopeSelected", draft.accounts.length)}
            </span>
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={selectAllFilteredAccounts}
                disabled={accountItems.length === 0}
                className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-0.5 text-[11px] text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
              >
                {t("hub.keys.claudeScopeSelectAll")}
              </button>
              <button
                type="button"
                onClick={() => onChange({ ...draft, accounts: [] })}
                disabled={draft.accounts.length === 0}
                className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-0.5 text-[11px] text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
              >
                {t("hub.keys.claudeScopeClear")}
              </button>
            </div>
          </div>
          <input
            type="search"
            value={accountSearch}
            onChange={(e) => setAccountSearch(e.target.value)}
            placeholder={labels.searchPlaceholder}
            aria-label={labels.searchPlaceholder}
            className="w-full rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-1 text-xs text-[var(--text-1)] placeholder:text-[var(--text-3)]"
          />
          <div className="max-h-32 overflow-y-auto space-y-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-1.5">
            {accountItems.length === 0 ? (
              <div className="py-2 text-center text-[11px] text-[var(--text-3)]">
                {accounts.length === 0 ? labels.noAccounts : t("hub.keys.claudeScopeNoMatch")}
              </div>
            ) : (
              accountItems.map((item) => {
                const checked = selectedAccounts.has(item.id);
                return (
                  <label
                    key={item.id}
                    className={`flex items-center justify-between gap-2 rounded-[var(--r-sm)] px-1.5 py-1 text-xs cursor-pointer ${
                      checked ? "bg-[var(--accent-soft)]" : "hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <span className="flex items-center gap-1.5 min-w-0">
                      <input
                        type="checkbox"
                        className="u-checkbox shrink-0"
                        checked={checked}
                        onChange={() => toggleAccount(item.id)}
                      />
                      <span
                        className="text-[11px] font-medium text-[var(--text-1)] truncate"
                        title={item.id}
                      >
                        {item.name}
                      </span>
                      {item.subtitle && (
                        <span className="font-mono text-[10px] text-[var(--text-3)] shrink-0 truncate max-w-[110px]">
                          {item.subtitle}
                        </span>
                      )}
                    </span>
                    <span className="flex items-center gap-1 shrink-0">
                      {item.missing ? (
                        <Badge tone="bad">{t("hub.keys.claudeScopeMissing")}</Badge>
                      ) : (
                        <>
                          <Badge tone={accountStatusTone(item.status)}>{item.status}</Badge>
                          {item.plan && (
                            <span className="rounded-[var(--r-sm)] bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] text-[var(--text-2)]">
                              {formatPlan(item.plan, item.plan)}
                            </span>
                          )}
                        </>
                      )}
                    </span>
                  </label>
                );
              })
            )}
          </div>
        </div>
      )}

      {draft.mode === "plans" && (
        <div className="space-y-1.5 pt-1">
          <p className="text-[11px] text-[var(--text-3)]">{labels.plansHint}</p>
          <div className="flex items-center justify-between gap-1.5 text-[11px]">
            <span className="font-medium text-[var(--text-2)] tabular-nums">
              {t("hub.keys.claudeScopeSelected", draft.plans.length)}
            </span>
            <button
              type="button"
              onClick={() => onChange({ ...draft, plans: [] })}
              disabled={draft.plans.length === 0}
              className="rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-1.5 py-0.5 text-[11px] text-[var(--text-1)] hover:bg-[var(--surface-2)] disabled:opacity-50"
            >
              {t("hub.keys.claudeScopeClear")}
            </button>
          </div>
          <div className="max-h-32 overflow-y-auto space-y-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] p-1.5">
            {planItems.length === 0 ? (
              <div className="py-2 text-center text-[11px] text-[var(--text-3)]">
                {t("hub.keys.claudeScopeNoPlans")}
              </div>
            ) : (
              planItems.map((item) => {
                const checked = selectedPlans.has(item.plan);
                return (
                  <label
                    key={item.plan}
                    className={`flex items-center justify-between gap-2 rounded-[var(--r-sm)] px-1.5 py-1 text-xs cursor-pointer ${
                      checked ? "bg-[var(--accent-soft)]" : "hover:bg-[var(--surface-2)]"
                    }`}
                  >
                    <span className="flex items-center gap-1.5 min-w-0">
                      <input
                        type="checkbox"
                        className="u-checkbox shrink-0"
                        checked={checked}
                        onChange={() => togglePlan(item.plan)}
                      />
                      <span className="font-medium text-[var(--text-1)] truncate">
                        {formatPlan(item.plan, item.plan)}
                      </span>
                      <span className="font-mono text-[10px] text-[var(--text-3)] truncate">
                        {item.plan}
                      </span>
                    </span>
                    <span className="text-[11px] text-[var(--text-2)] tabular-nums shrink-0">
                      {t("hub.keys.claudeScopePlanCount", item.count)}
                    </span>
                  </label>
                );
              })
            )}
          </div>
        </div>
      )}
    </div>
  );
}
