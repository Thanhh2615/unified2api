import { X } from "lucide-react";
import type { OpenCodeConfigView, OpenCodeSecretInput, OpenCodeSecretView } from "../types";
import { ProxiesPanel, type WarpFormState } from "../components/ProxiesPanel";
import { useI18n } from "../../../i18n";

export type KeyBucket = "server_keys" | "zen_keys" | "go_keys";

const CHIP_RENDER_LIMIT = 100;
const EMPTY_PROXIES: readonly OpenCodeSecretView[] = [];

function KeyChipsEditor({
  title,
  items,
  expanded,
  draftText,
  disabled,
  onRequestRemove,
  onToggleExpand,
  onDraftChange,
  addHint,
  expandLabel,
  collapseLabel,
  removeTitle,
}: {
  title: string;
  items: readonly OpenCodeSecretView[];
  expanded: boolean;
  draftText: string;
  disabled: boolean;
  onRequestRemove: (item: OpenCodeSecretView) => void;
  onToggleExpand: () => void;
  onDraftChange: (next: string) => void;
  addHint: string;
  expandLabel: (count: number) => string;
  collapseLabel: string;
  removeTitle: string;
}) {
  const visible = expanded ? items : items.slice(0, CHIP_RENDER_LIMIT);

  return (
    <div className="panel-surface flex flex-col gap-2 p-3">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-[var(--text-1)]">{title}</h3>
        <span className="font-mono text-xs text-[var(--text-3)] tabular-nums">{items.length}</span>
      </div>

      {items.length > 0 && (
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
                onClick={() => onRequestRemove(item)}
                className="rounded text-[var(--text-3)] hover:text-[var(--bad)] disabled:opacity-40"
                aria-label={`${removeTitle} ${item.display}`}
              >
                <X className="h-3 w-3" strokeWidth={1.75} />
              </button>
            </span>
          ))}
          {items.length > visible.length && (
            <button
              type="button"
              onClick={onToggleExpand}
              className="btn-soft-blue px-2 py-0.5 text-xs font-medium"
            >
              {expandLabel(items.length)}
            </button>
          )}
          {expanded && items.length > CHIP_RENDER_LIMIT && (
            <button
              type="button"
              onClick={onToggleExpand}
              className="btn-secondary px-2 py-0.5 text-xs"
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
          className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)] disabled:opacity-60"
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
  resetNonce,
  expandedKeys,
  newKeysText,
  onRequestRemoveKeyChip,
  onToggleExpand,
  onDraftChange,
  proxyfile,
  proxyBindingsText,
  warp,
  onProxyfileChange,
  onProxyBindingsChange,
  onWarpChange,
  onProxyInputsChange,
  onMutateTrashedProxies,
  onProxyDraftDirtyChange,
  onReloadConfig,
}: {
  showKeys: boolean;
  showProxies: boolean;
  embeddedMode: boolean;
  mutating: boolean;
  config: OpenCodeConfigView | null;
  resetNonce: number;
  expandedKeys: Record<KeyBucket, boolean>;
  newKeysText: Record<KeyBucket, string>;
  onRequestRemoveKeyChip: (bucket: KeyBucket, item: OpenCodeSecretView) => void;
  onToggleExpand: (bucket: KeyBucket) => void;
  onDraftChange: (bucket: KeyBucket, next: string) => void;
  proxyfile: string;
  proxyBindingsText: string;
  warp: WarpFormState;
  onProxyfileChange: (next: string) => void;
  onProxyBindingsChange: (next: string) => void;
  onWarpChange: (next: WarpFormState) => void;
  onProxyInputsChange: (next: OpenCodeSecretInput[]) => void;
  onMutateTrashedProxies: (action: "trash" | "restore" | "delete_forever", ids: string[]) => Promise<boolean>;
  onProxyDraftDirtyChange: (dirty: boolean) => void;
  onReloadConfig?: () => Promise<void> | void;
}) {
  const { t } = useI18n();

  return (
    <>
      {/* Saved keys and pending additions */}
      {showKeys && (
        <div className="shrink-0">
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
              expanded={expandedKeys.zen_keys}
              draftText={newKeysText.zen_keys}
              disabled={mutating}
              onRequestRemove={(item) => onRequestRemoveKeyChip("zen_keys", item)}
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
              expanded={expandedKeys.go_keys}
              draftText={newKeysText.go_keys}
              disabled={mutating}
              onRequestRemove={(item) => onRequestRemoveKeyChip("go_keys", item)}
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
                expanded={expandedKeys.server_keys}
                draftText={newKeysText.server_keys}
                disabled={mutating}
                onRequestRemove={(item) => onRequestRemoveKeyChip("server_keys", item)}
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

      {/* Keep proxy drafts and in-flight checks alive across configuration groups. */}
      <div
        id="oc-config-proxies"
        className={showProxies ? "flex-1 min-h-0 flex flex-col" : "hidden"}
      >
        <ProxiesPanel
          savedProxies={config?.proxies ?? EMPTY_PROXIES}
          trashedProxies={config?.trashed_proxies ?? EMPTY_PROXIES}
          resetNonce={resetNonce}
          locked={mutating}
          proxyfile={proxyfile}
          proxyBindingsText={proxyBindingsText}
          warp={warp}
          onProxyfileChange={onProxyfileChange}
          onProxyBindingsChange={onProxyBindingsChange}
          onWarpChange={onWarpChange}
          onInputsChange={onProxyInputsChange}
          onMutateTrashedProxies={onMutateTrashedProxies}
          onDraftDirtyChange={onProxyDraftDirtyChange}
          onReloadConfig={onReloadConfig}
        />
      </div>
    </>
  );
}
