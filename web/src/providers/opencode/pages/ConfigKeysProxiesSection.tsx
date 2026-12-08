import { Info, X } from "lucide-react";
import type { OpenCodeConfigView, OpenCodeSecretInput, OpenCodeSecretView } from "../types";
import { ProxiesPanel, type WarpFormState } from "../components/ProxiesPanel";
import { useI18n } from "../../../i18n";

export type KeyBucket = "server_keys" | "zen_keys" | "go_keys";

const CHIP_RENDER_LIMIT = 100;
const EMPTY_PROXIES: readonly OpenCodeSecretView[] = [];

function KeyChipsEditor({
  title,
  items,
  removedIds,
  expanded,
  draftText,
  disabled,
  onRemove,
  onToggleExpand,
  onDraftChange,
  addHint,
  expandLabel,
  collapseLabel,
  removeTitle,
}: {
  title: string;
  items: readonly OpenCodeSecretView[];
  removedIds: ReadonlySet<string>;
  expanded: boolean;
  draftText: string;
  disabled: boolean;
  onRemove: (id: string) => void;
  onToggleExpand: () => void;
  onDraftChange: (next: string) => void;
  addHint: string;
  expandLabel: (count: number) => string;
  collapseLabel: string;
  removeTitle: string;
}) {
  const kept = items.filter((item) => !removedIds.has(item.id));
  const visible = expanded ? kept : kept.slice(0, CHIP_RENDER_LIMIT);

  return (
    <div className="panel-surface flex flex-col gap-2 p-3">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-xs font-semibold text-[var(--text-1)]">{title}</h3>
        <span className="font-mono text-xs text-[var(--text-3)] tabular-nums">{kept.length}</span>
      </div>

      {kept.length > 0 && (
        <div className="flex max-h-56 overflow-y-auto flex-wrap gap-1.5 pr-1">
          {visible.map((item) => (
            <span
              key={item.id}
              className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface-2)] px-2 py-0.5 font-mono text-xs text-[var(--text-1)]"
            >
              <span>{item.display}</span>
              <button
                type="button"
                disabled={disabled}
                title={removeTitle}
                onClick={() => onRemove(item.id)}
                className="rounded text-[var(--text-3)] hover:text-[var(--bad)] disabled:opacity-40"
                aria-label={`${removeTitle} ${item.display}`}
              >
                <X className="h-3 w-3" strokeWidth={1.75} />
              </button>
            </span>
          ))}
          {kept.length > visible.length && (
            <button
              type="button"
              onClick={onToggleExpand}
              className="rounded-[var(--r-sm)] border border-[var(--accent-border)] bg-[var(--accent-soft)] px-2 py-0.5 text-xs font-medium text-[var(--accent-text)]"
            >
              {expandLabel(kept.length)}
            </button>
          )}
          {expanded && kept.length > CHIP_RENDER_LIMIT && (
            <button
              type="button"
              onClick={onToggleExpand}
              className="rounded-[var(--r-sm)] border border-[var(--border-2)] bg-[var(--surface)] px-2 py-0.5 text-xs text-[var(--text-2)]"
            >
              {collapseLabel}
            </button>
          )}
        </div>
      )}

      <div className="flex flex-col gap-1">
        <label className="text-xs text-[var(--text-3)]">{addHint}</label>
        <textarea
          rows={3}
          disabled={disabled}
          value={draftText}
          onChange={(e) => onDraftChange(e.target.value)}
          className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] p-2 font-mono text-xs text-[var(--text-1)] disabled:opacity-60"
        />
      </div>
    </div>
  );
}

export function ConfigKeysProxiesSection({
  showKeys,
  showProxies,
  embeddedMode,
  mutating,
  config,
  removedKeys,
  expandedKeys,
  newKeysText,
  onRemoveKeyChip,
  onToggleExpand,
  onDraftChange,
  proxyfile,
  proxyBindingsText,
  warp,
  onProxyfileChange,
  onProxyBindingsChange,
  onWarpChange,
  onProxyInputsChange,
}: {
  showKeys: boolean;
  showProxies: boolean;
  embeddedMode: boolean;
  mutating: boolean;
  config: OpenCodeConfigView | null;
  removedKeys: Record<KeyBucket, ReadonlySet<string>>;
  expandedKeys: Record<KeyBucket, boolean>;
  newKeysText: Record<KeyBucket, string>;
  onRemoveKeyChip: (bucket: KeyBucket, id: string) => void;
  onToggleExpand: (bucket: KeyBucket) => void;
  onDraftChange: (bucket: KeyBucket, next: string) => void;
  proxyfile: string;
  proxyBindingsText: string;
  warp: WarpFormState;
  onProxyfileChange: (next: string) => void;
  onProxyBindingsChange: (next: string) => void;
  onWarpChange: (next: WarpFormState) => void;
  onProxyInputsChange: (next: OpenCodeSecretInput[]) => void;
}) {
  const { t } = useI18n();

  return (
    <>
      {/* Tab 2: Keys & Reveal */}
      {showKeys && (
        <div className="flex-1 min-h-0 lg:overflow-y-auto pr-0.5 flex flex-col gap-2.5">
          {embeddedMode && (
            <div className="panel-subtle shrink-0 flex items-center gap-2 px-3 py-2 text-xs text-[var(--text-2)]">
              <Info className="h-3.5 w-3.5 shrink-0 text-[var(--accent-text)]" strokeWidth={1.75} />
              <span>{t("oc.cfg.embeddedBanner")}</span>
            </div>
          )}

          <div
            className={
              embeddedMode
                ? "grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-start"
                : "grid grid-cols-1 lg:grid-cols-2 xl:grid-cols-3 gap-2.5 items-start"
            }
          >
            <KeyChipsEditor
              title={t("oc.cfg.zenKeys")}
              items={config?.zen_keys ?? []}
              removedIds={removedKeys.zen_keys}
              expanded={expandedKeys.zen_keys}
              draftText={newKeysText.zen_keys}
              disabled={mutating}
              onRemove={(id) => onRemoveKeyChip("zen_keys", id)}
              onToggleExpand={() => onToggleExpand("zen_keys")}
              onDraftChange={(v) => onDraftChange("zen_keys", v)}
              addHint={t("oc.cfg.addKeysHint")}
              expandLabel={(count) => t("oc.cfg.chipsExpand", count)}
              collapseLabel={t("oc.cfg.chipsCollapse")}
              removeTitle={t("oc.common.remove")}
            />

            <KeyChipsEditor
              title={t("oc.cfg.goKeys")}
              items={config?.go_keys ?? []}
              removedIds={removedKeys.go_keys}
              expanded={expandedKeys.go_keys}
              draftText={newKeysText.go_keys}
              disabled={mutating}
              onRemove={(id) => onRemoveKeyChip("go_keys", id)}
              onToggleExpand={() => onToggleExpand("go_keys")}
              onDraftChange={(v) => onDraftChange("go_keys", v)}
              addHint={t("oc.cfg.addKeysHint")}
              expandLabel={(count) => t("oc.cfg.chipsExpand", count)}
              collapseLabel={t("oc.cfg.chipsCollapse")}
              removeTitle={t("oc.common.remove")}
            />

            {!embeddedMode && (
              <KeyChipsEditor
                title={t("oc.cfg.serverKeys")}
                items={config?.server_keys ?? []}
                removedIds={removedKeys.server_keys}
                expanded={expandedKeys.server_keys}
                draftText={newKeysText.server_keys}
                disabled={mutating}
                onRemove={(id) => onRemoveKeyChip("server_keys", id)}
                onToggleExpand={() => onToggleExpand("server_keys")}
                onDraftChange={(v) => onDraftChange("server_keys", v)}
                addHint={t("oc.cfg.addKeysHint")}
                expandLabel={(count) => t("oc.cfg.chipsExpand", count)}
                collapseLabel={t("oc.cfg.chipsCollapse")}
                removeTitle={t("oc.common.remove")}
              />
            )}
          </div>
        </div>
      )}

      {/* Tab 3: Proxies & WARP (ALWAYS mounted via CSS hidden so tab switches NEVER wipe drafts/checks!) */}
      <div className={showProxies ? "flex-1 min-h-0 flex flex-col" : "hidden"}>
        <ProxiesPanel
          savedProxies={config?.proxies ?? EMPTY_PROXIES}
          locked={mutating}
          proxyfile={proxyfile}
          proxyBindingsText={proxyBindingsText}
          warp={warp}
          onProxyfileChange={onProxyfileChange}
          onProxyBindingsChange={onProxyBindingsChange}
          onWarpChange={onWarpChange}
          onInputsChange={onProxyInputsChange}
        />
      </div>
    </>
  );
}
