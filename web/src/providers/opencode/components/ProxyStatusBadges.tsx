import type { ProxyOperationalInfo, ProxyPoolCounts, ProxyPoolFilter } from "../helpers";
import { localizeRateLimitReason } from "../helpers";
import { useI18n } from "../../../i18n";
import { Badge, type BadgeTone } from "../../../components/Badge";
import { formatNumber, formatShortDate, formatTimeOnly } from "../../../lib/format";

const FILTER_OPTIONS: ReadonlyArray<{
  id: ProxyPoolFilter;
  labelKey: string;
  countKey: keyof Pick<ProxyPoolCounts, "all" | "available" | "blacklisted" | "dead">;
}> = [
  { id: "all", labelKey: "oc.proxy.filter.all", countKey: "all" },
  { id: "available", labelKey: "oc.proxy.filter.available", countKey: "available" },
  { id: "blacklisted", labelKey: "oc.proxy.filter.blacklisted", countKey: "blacklisted" },
  { id: "dead", labelKey: "oc.proxy.filter.dead", countKey: "dead" },
];

function formatExpiry(iso: string | null, isDaily: boolean, locale: string): string {
  if (!iso) return "";
  return isDaily ? formatShortDate(iso, locale) : formatTimeOnly(iso, locale);
}

/**
 * Renders 429 blacklist / cooldown and 403 block badges for a proxy along with
 * optional localized reason, model, hit count, and expiry details.
 */
export function ProxyExclusionBadge({
  info,
  locale,
  showDetail = false,
}: {
  info: ProxyOperationalInfo;
  locale: string;
  showDetail?: boolean;
}) {
  const { t } = useI18n();
  if (!info.exclusionKind && !info.blocked403) return null;

  const reasonText = info.exclusionReason ? localizeRateLimitReason(info.exclusionReason, t) : "";
  const rateExpiry = info.exclusionKind
    ? formatExpiry(info.exclusionUntil, info.exclusionKind === "blacklisted", locale)
    : "";
  const blockExpiry = info.blocked403 ? formatExpiry(info.blockedUntil, false, locale) : "";

  const detailParts: string[] = [];
  if (info.blacklistModel) detailParts.push(info.blacklistModel);
  if (info.blacklistHits > 1) {
    detailParts.push(t("oc.proxy.hitsCount", formatNumber(info.blacklistHits, locale)));
  }
  if (reasonText) detailParts.push(reasonText);
  const effectiveExpiry = rateExpiry || blockExpiry;
  if (effectiveExpiry && effectiveExpiry !== "—") {
    detailParts.push(t("oc.proxy.untilTime", effectiveExpiry));
  }
  const detail = detailParts.join(" · ");

  return (
    <div className="inline-flex flex-col items-start gap-0.5">
      <div className="inline-flex flex-wrap items-center gap-1">
        {info.exclusionKind && (
          <Badge tone={info.exclusionKind === "cooldown" ? "warn" : "bad"} className="w-fit">
            <span title={detail || undefined}>
              {t(
                info.exclusionKind === "blacklisted"
                  ? "oc.proxy.badge.blacklisted"
                  : "oc.proxy.badge.cooldown",
              )}
            </span>
          </Badge>
        )}
        {info.blocked403 && (
          <Badge tone="bad" className="w-fit">
            <span title={blockExpiry && blockExpiry !== "—" ? t("oc.proxy.untilTime", blockExpiry) : undefined}>
              {t("oc.proxy.badge.blocked")}
            </span>
          </Badge>
        )}
      </div>
      {showDetail && detail && (
        <span className="text-[10px] leading-tight text-[var(--text-3)] whitespace-normal tabular-nums">
          {detail}
        </span>
      )}
    </div>
  );
}

/**
 * Renders clickable non-zero summary badges for blacklisted, cooling-down,
 * 403-blocked, and dead-checked proxies.
 */
export function ProxyPoolSummaryBadges({
  counts,
  onSelectFilter,
}: {
  counts: ProxyPoolCounts;
  onSelectFilter?: (filter: ProxyPoolFilter) => void;
}) {
  const { t, locale } = useI18n();

  const summarySpecs: ReadonlyArray<{
    key: string;
    count: number;
    tone: BadgeTone;
    label: string;
    filter: ProxyPoolFilter;
  }> = [
    {
      key: "daily",
      count: counts.dailyBlacklisted,
      tone: "bad",
      label: t("oc.proxy.blacklistSummaryBadge", formatNumber(counts.dailyBlacklisted, locale)),
      filter: "blacklisted",
    },
    {
      key: "cooldown",
      count: counts.cooldown,
      tone: "warn",
      label: t("oc.proxy.cooldownSummaryBadge", formatNumber(counts.cooldown, locale)),
      filter: "blacklisted",
    },
    {
      key: "blocked",
      count: counts.blocked,
      tone: "bad",
      label: t("oc.proxy.blockedSummaryBadge", formatNumber(counts.blocked, locale)),
      filter: "blacklisted",
    },
    {
      key: "dead",
      count: counts.dead,
      tone: "bad",
      label: t("oc.proxy.deadSummaryBadge", formatNumber(counts.dead, locale)),
      filter: "dead",
    },
  ];
  const items = summarySpecs.filter((item) => item.count > 0);

  if (items.length === 0) return null;

  return (
    <div className="inline-flex flex-wrap items-center gap-1">
      {items.map((item) =>
        onSelectFilter ? (
          <button
            key={item.key}
            type="button"
            onClick={() => onSelectFilter(item.filter)}
            className="inline-flex rounded-[var(--r-sm)] cursor-pointer hover:opacity-85 transition-opacity"
          >
            <Badge tone={item.tone}>{item.label}</Badge>
          </button>
        ) : (
          <Badge key={item.key} tone={item.tone}>
            {item.label}
          </Badge>
        ),
      )}
    </div>
  );
}

/** Segmented filter tabs for all / available / blacklisted / dead proxies. */
export function ProxyPoolFilterTabs({
  value,
  counts,
  disabled = false,
  onChange,
}: {
  value: ProxyPoolFilter;
  counts: ProxyPoolCounts;
  disabled?: boolean;
  onChange: (next: ProxyPoolFilter) => void;
}) {
  const { t, locale } = useI18n();

  return (
    <div
      role="group"
      className="inline-flex flex-wrap rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface)] p-0.5"
    >
      {FILTER_OPTIONS.map((opt) => {
        const count = counts[opt.countKey];
        const active = value === opt.id;
        return (
          <button
            key={opt.id}
            type="button"
            disabled={disabled}
            aria-pressed={active}
            onClick={() => onChange(opt.id)}
            className={`rounded-[var(--r-sm)] px-2 py-0.5 text-[11px] font-medium tabular-nums transition-colors disabled:opacity-50 ${
              active
                ? "bg-[var(--accent-soft)] text-[var(--accent-text)]"
                : "text-[var(--text-2)] hover:text-[var(--text-1)]"
            }`}
          >
            {t(opt.labelKey)} ({formatNumber(count, locale)})
          </button>
        );
      })}
    </div>
  );
}
