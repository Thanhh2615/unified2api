import { useI18n } from "../../../i18n";

export interface ConfigRuntimeTabsProps {
  tab: "upstream" | "performance";
  hidden?: boolean;
  mutating: boolean;
  upZen: string;
  setUpZen: (v: string) => void;
  upGo: string;
  setUpGo: (v: string) => void;
  upAnon: string;
  setUpAnon: (v: string) => void;
  promptEnvText: string;
  setPromptEnvText: (v: string) => void;
  refreshSeconds: number;
  setRefreshSeconds: (v: number) => void;
  stripFreeSuffix: boolean;
  setStripFreeSuffix: (v: boolean) => void;
  freeOnly: boolean;
  setFreeOnly: (v: boolean) => void;
  activeProbes: boolean;
  setActiveProbes: (v: boolean) => void;
  backoffThreshold: string;
  setBackoffThreshold: (v: string) => void;
  backoffBaseHours: string;
  setBackoffBaseHours: (v: string) => void;
  backoffMaxHours: string;
  setBackoffMaxHours: (v: string) => void;
  protocolsText: string;
  setProtocolsText: (v: string) => void;
  aliasesText: string;
  setAliasesText: (v: string) => void;
  retryMaxAttempts: number;
  setRetryMaxAttempts: (v: number) => void;
  retryTimeoutSeconds: number;
  setRetryTimeoutSeconds: (v: number) => void;
  streamResumeEnabled: boolean;
  setStreamResumeEnabled: (v: boolean) => void;
  streamResumeMaxAttempts: number;
  setStreamResumeMaxAttempts: (v: number) => void;
  streamResumeTimeout: number;
  setStreamResumeTimeout: (v: number) => void;
  maxIdleConns: number;
  setMaxIdleConns: (v: number) => void;
  maxIdleConnsPerHost: number;
  setMaxIdleConnsPerHost: (v: number) => void;
  maxConnsPerHost: number;
  setMaxConnsPerHost: (v: number) => void;
  idleConnTimeout: number;
  setIdleConnTimeout: (v: number) => void;
  connectTimeout: number;
  setConnectTimeout: (v: number) => void;
  failureCooldown: number;
  setFailureCooldown: (v: number) => void;
  attemptTimeout: number;
  setAttemptTimeout: (v: number) => void;
  firstEventTimeout: number;
  setFirstEventTimeout: (v: number) => void;
  streamIdleTimeout: number;
  setStreamIdleTimeout: (v: number) => void;
  maxAnonymousExits: number;
  setMaxAnonymousExits: (v: number) => void;
  freeTierBlockSeconds: number;
  setFreeTierBlockSeconds: (v: number) => void;
  reasoningEffort: string;
  setReasoningEffort: (v: string) => void;
  reasoningByModelText: string;
  setReasoningByModelText: (v: string) => void;
  logLevel: string;
  setLogLevel: (v: string) => void;
  logRingSize: number;
  setLogRingSize: (v: number) => void;
  logFilePath: string;
  setLogFilePath: (v: string) => void;
  dumpBodies: boolean;
  setDumpBodies: (v: boolean) => void;
}

export function ConfigRuntimeTabs({
  tab,
  hidden = false,
  mutating,
  upZen,
  setUpZen,
  upGo,
  setUpGo,
  upAnon,
  setUpAnon,
  promptEnvText,
  setPromptEnvText,
  refreshSeconds,
  setRefreshSeconds,
  stripFreeSuffix,
  setStripFreeSuffix,
  freeOnly,
  setFreeOnly,
  activeProbes,
  setActiveProbes,
  backoffThreshold,
  setBackoffThreshold,
  backoffBaseHours,
  setBackoffBaseHours,
  backoffMaxHours,
  setBackoffMaxHours,
  protocolsText,
  setProtocolsText,
  aliasesText,
  setAliasesText,
  retryMaxAttempts,
  setRetryMaxAttempts,
  retryTimeoutSeconds,
  setRetryTimeoutSeconds,
  streamResumeEnabled,
  setStreamResumeEnabled,
  streamResumeMaxAttempts,
  setStreamResumeMaxAttempts,
  streamResumeTimeout,
  setStreamResumeTimeout,
  maxIdleConns,
  setMaxIdleConns,
  maxIdleConnsPerHost,
  setMaxIdleConnsPerHost,
  maxConnsPerHost,
  setMaxConnsPerHost,
  idleConnTimeout,
  setIdleConnTimeout,
  connectTimeout,
  setConnectTimeout,
  failureCooldown,
  setFailureCooldown,
  attemptTimeout,
  setAttemptTimeout,
  firstEventTimeout,
  setFirstEventTimeout,
  streamIdleTimeout,
  setStreamIdleTimeout,
  maxAnonymousExits,
  setMaxAnonymousExits,
  freeTierBlockSeconds,
  setFreeTierBlockSeconds,
  reasoningEffort,
  setReasoningEffort,
  reasoningByModelText,
  setReasoningByModelText,
  logLevel,
  setLogLevel,
  logRingSize,
  setLogRingSize,
  logFilePath,
  setLogFilePath,
  dumpBodies,
  setDumpBodies,
}: ConfigRuntimeTabsProps) {
  const { t } = useI18n();

  if (tab === "upstream") {
    return (
      <div id="oc-config-upstream" className={hidden ? "hidden" : "shrink-0"}>
        <div className="grid grid-cols-1 lg:grid-cols-2 xl:grid-cols-3 gap-2.5 items-stretch">
          <div className="panel-surface flex flex-col gap-2 p-3">
            <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.up.title")}</h3>
            <div className="flex flex-col gap-1">
              <label className="text-xs font-medium text-[var(--text-2)]">{t("oc.up.zen")}</label>
              <input
                type="text"
                disabled={mutating}
                value={upZen}
                onChange={(e) => setUpZen(e.target.value)}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
            <div className="flex flex-col gap-1">
              <label className="text-xs font-medium text-[var(--text-2)]">{t("oc.up.go")}</label>
              <input
                type="text"
                disabled={mutating}
                value={upGo}
                onChange={(e) => setUpGo(e.target.value)}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
            <div className="flex flex-col gap-1">
              <label className="text-xs font-medium text-[var(--text-2)]">
                {t("oc.up.anonymous")}
              </label>
              <input
                type="text"
                disabled={mutating}
                value={upAnon}
                onChange={(e) => setUpAnon(e.target.value)}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
            <div className="flex-1 flex flex-col gap-1">
              <label className="text-xs font-medium text-[var(--text-2)]">
                {t("oc.up.promptEnv")}
              </label>
              <textarea
                rows={3}
                disabled={mutating}
                value={promptEnvText}
                placeholder='{"platform": "linux"}'
                onChange={(e) => setPromptEnvText(e.target.value)}
                className="flex-1 min-h-[72px] resize-y rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>

          <div className="panel-surface flex flex-col gap-2 p-3">
            <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.models.title")}</h3>
            <div className="flex flex-col gap-1">
              <label className="text-xs font-medium text-[var(--text-2)]">
                {t("oc.models.refreshSeconds")}
              </label>
              <input
                type="number"
                min={1}
                max={86400}
                disabled={mutating}
                value={refreshSeconds}
                onChange={(e) => setRefreshSeconds(Number(e.target.value))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </div>

            <div className="flex flex-wrap gap-x-4 gap-y-1">
              <label className="flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  disabled={mutating}
                  checked={stripFreeSuffix}
                  onChange={(e) => setStripFreeSuffix(e.target.checked)}
                />
                <span>{t("oc.models.stripFreeSuffix")}</span>
              </label>

              <label className="flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  disabled={mutating}
                  checked={freeOnly}
                  onChange={(e) => setFreeOnly(e.target.checked)}
                />
                <span>{t("oc.models.freeOnly")}</span>
              </label>

              <label className="flex items-center gap-1.5 text-xs text-[var(--text-1)] cursor-pointer">
                <input
                  type="checkbox"
                  className="u-checkbox"
                  disabled={mutating}
                  checked={activeProbes}
                  onChange={(e) => setActiveProbes(e.target.checked)}
                />
                <span>{t("oc.models.activeProbes")}</span>
              </label>
            </div>

            <div className="panel-subtle flex flex-col gap-1.5 p-2">
              <span className="text-xs font-medium text-[var(--text-1)]">
                {t("oc.models.anonBackoffTitle")}
              </span>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
                <div className="flex flex-col gap-0.5">
                  <label className="text-[11px] font-medium text-[var(--text-2)]">
                    {t("oc.models.backoffThreshold")}
                  </label>
                  <input
                    type="number"
                    min={1}
                    disabled={mutating}
                    placeholder="6"
                    value={backoffThreshold}
                    onChange={(e) => setBackoffThreshold(e.target.value)}
                    className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </div>
                <div className="flex flex-col gap-0.5">
                  <label className="text-[11px] font-medium text-[var(--text-2)]">
                    {t("oc.models.backoffBaseHours")}
                  </label>
                  <input
                    type="number"
                    min={1}
                    disabled={mutating}
                    placeholder="1"
                    value={backoffBaseHours}
                    onChange={(e) => setBackoffBaseHours(e.target.value)}
                    className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </div>
                <div className="flex flex-col gap-0.5">
                  <label className="text-[11px] font-medium text-[var(--text-2)]">
                    {t("oc.models.backoffMaxHours")}
                  </label>
                  <input
                    type="number"
                    min={1}
                    disabled={mutating}
                    placeholder="24"
                    value={backoffMaxHours}
                    onChange={(e) => setBackoffMaxHours(e.target.value)}
                    className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                  />
                </div>
              </div>
            </div>

            <div className="flex flex-col gap-1">
              <label className="text-xs font-medium text-[var(--text-2)]">
                {t("oc.models.protocols")}
              </label>
              <textarea
                rows={2}
                disabled={mutating}
                value={protocolsText}
                onChange={(e) => setProtocolsText(e.target.value)}
                className="resize-y rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>

            <div className="flex flex-col gap-1">
              <label className="text-xs font-medium text-[var(--text-2)]">
                {t("oc.models.aliases")}
              </label>
              <textarea
                rows={2}
                disabled={mutating}
                value={aliasesText}
                onChange={(e) => setAliasesText(e.target.value)}
                className="resize-y rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>

          <div className="panel-surface lg:col-span-2 xl:col-span-1 flex flex-col gap-2 p-3">
            <h3 className="text-sm font-semibold text-[var(--text-1)]">
              {t("oc.reasoning.title")}
            </h3>
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.reasoning.effort")}
              </label>
              <select
                disabled={mutating}
                value={reasoningEffort}
                onChange={(e) => setReasoningEffort(e.target.value)}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="">{t("oc.reasoning.effortFollow")}</option>
                <option value="auto">{t("oc.reasoning.effortAutoOption")}</option>
                <option value="minimal">{t("oc.reasoning.effortMinimal")}</option>
                <option value="low">low</option>
                <option value="medium">medium</option>
                <option value="high">high</option>
                <option value="xhigh">xhigh</option>
                <option value="max">{t("oc.reasoning.effortMax")}</option>
                <option value="none">none</option>
              </select>
            </div>
            <div className="flex-1 flex flex-col gap-1">
              <label htmlFor="oc-reasoning-by-model" className="text-xs font-medium text-[var(--text-2)]">
                {t("oc.reasoning.byModel")}
              </label>
              <textarea
                id="oc-reasoning-by-model"
                rows={5}
                disabled={mutating}
                value={reasoningByModelText}
                onChange={(e) => setReasoningByModelText(e.target.value)}
                className="flex-1 min-h-[112px] w-full resize-y rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] p-2 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className={hidden ? "hidden" : "shrink-0"}>
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5 items-stretch">
        <div className="panel-surface flex flex-col gap-2 p-3">
          <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.retry.title")}</h3>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.retry.maxAttempts")}
              </label>
              <input
                type="number"
                min={1}
                disabled={mutating}
                value={retryMaxAttempts}
                onChange={(e) => setRetryMaxAttempts(Number(e.target.value))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </div>
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.retry.timeoutSeconds")}
              </label>
              <input
                type="number"
                min={1}
                max={86400}
                disabled={mutating}
                value={retryTimeoutSeconds}
                onChange={(e) => setRetryTimeoutSeconds(Number(e.target.value))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>

          <div className="flex flex-col gap-0.5">
            <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer">
              <input
                type="checkbox"
                className="u-checkbox"
                disabled={mutating}
                checked={streamResumeEnabled}
                onChange={(e) => setStreamResumeEnabled(e.target.checked)}
              />
              <span>{t("oc.retry.streamResume")}</span>
            </label>
            <p className="text-[11px] leading-snug text-[var(--text-3)] pl-6">
              {t("oc.retry.resumeHint")}
            </p>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.retry.streamResumeAttempts")}
              </label>
              <input
                type="number"
                min={1}
                max={10}
                disabled={mutating}
                value={streamResumeMaxAttempts}
                onChange={(e) => setStreamResumeMaxAttempts(Number(e.target.value))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </div>
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.retry.streamResumeTimeout")}
              </label>
              <input
                type="number"
                min={1}
                max={86400}
                disabled={mutating}
                value={streamResumeTimeout}
                onChange={(e) => setStreamResumeTimeout(Number(e.target.value))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>
        </div>

        <div className="panel-surface flex flex-col gap-2 p-3">
          <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.log.title")}</h3>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.log.level")}
              </label>
              <select
                disabled={mutating}
                value={logLevel}
                onChange={(e) => setLogLevel(e.target.value)}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
              >
                <option value="debug">debug</option>
                <option value="info">info</option>
                <option value="warn">warn</option>
                <option value="error">error</option>
              </select>
            </div>

            <div className="flex flex-col gap-0.5">
              <label className="text-[11px] font-medium text-[var(--text-2)]">
                {t("oc.log.ringSize")}
              </label>
              <input
                type="number"
                min={100}
                max={50000}
                disabled={mutating}
                value={logRingSize}
                onChange={(e) => setLogRingSize(Number(e.target.value))}
                className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
              />
            </div>
          </div>

          <div className="flex flex-col gap-0.5">
            <label className="text-[11px] font-medium text-[var(--text-2)]">
              {t("oc.log.filePath")}
            </label>
            <input
              type="text"
              disabled={mutating}
              value={logFilePath}
              onChange={(e) => setLogFilePath(e.target.value)}
              placeholder="/var/log/opencode.log"
              className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 font-mono text-xs text-[var(--text-1)] outline-none focus:border-[var(--accent-border)]"
            />
            <p className="text-[11px] leading-snug text-[var(--text-3)]">
              {t("oc.log.rotateHint")}
            </p>
          </div>

          <label className="flex items-center gap-2 text-xs text-[var(--text-1)] cursor-pointer pt-0.5">
            <input
              type="checkbox"
              className="u-checkbox"
              disabled={mutating}
              checked={dumpBodies}
              onChange={(e) => setDumpBodies(e.target.checked)}
            />
            <span>{t("oc.log.dumpBodies")}</span>
          </label>
        </div>

        <div className="panel-surface lg:col-span-2 flex flex-col gap-2 p-3">
          <h3 className="text-sm font-semibold text-[var(--text-1)]">{t("oc.perf.title")}</h3>
          <div className="grid grid-cols-1 sm:grid-cols-3 lg:grid-cols-4 gap-2">
            {[
              { label: t("oc.perf.maxIdleConns"), val: maxIdleConns, set: setMaxIdleConns, max: undefined as number | undefined },
              { label: t("oc.perf.maxIdlePerHost"), val: maxIdleConnsPerHost, set: setMaxIdleConnsPerHost, max: undefined },
              { label: t("oc.perf.maxConnsPerHost"), val: maxConnsPerHost, set: setMaxConnsPerHost, max: undefined },
              { label: t("oc.perf.idleTimeout"), val: idleConnTimeout, set: setIdleConnTimeout, max: 86400 },
              { label: t("oc.perf.connectTimeout"), val: connectTimeout, set: setConnectTimeout, max: 86400 },
              { label: t("oc.perf.failureCooldown"), val: failureCooldown, set: setFailureCooldown, max: 86400 },
              { label: t("oc.perf.attemptTimeout"), val: attemptTimeout, set: setAttemptTimeout, max: 86400 },
              { label: t("oc.perf.firstEventTimeout"), val: firstEventTimeout, set: setFirstEventTimeout, max: 86400 },
              { label: t("oc.perf.streamIdleTimeout"), val: streamIdleTimeout, set: setStreamIdleTimeout, max: 86400 },
              { label: t("oc.perf.maxAnonExits"), val: maxAnonymousExits, set: setMaxAnonymousExits, max: undefined },
              { label: t("oc.perf.freeTierBlockSec"), val: freeTierBlockSeconds, set: setFreeTierBlockSeconds, max: 86400 },
            ].map((field) => (
              <div key={field.label} className="flex flex-col gap-0.5">
                <label
                  className="text-[11px] font-medium text-[var(--text-2)] truncate"
                  title={field.label}
                >
                  {field.label}
                </label>
                <input
                  type="number"
                  min={0}
                  max={field.max}
                  disabled={mutating}
                  value={field.val}
                  onChange={(e) => field.set(Number(e.target.value))}
                  className="rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--input-bg)] px-2.5 py-1 text-xs text-[var(--text-1)] tabular-nums outline-none focus:border-[var(--accent-border)]"
                />
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}
