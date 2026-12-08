import { useState, type FormEvent } from "react";
import { Globe, Moon, Sun, Monitor, ShieldCheck } from "lucide-react";
import { apiRequest, setCsrfToken } from "../lib/api";
import { useI18n } from "../i18n";
import type { SessionInfo } from "../types/hub";
import type { ThemeMode } from "../lib/theme";

export function LoginView({
  themeMode,
  onCycleTheme,
  onSuccess,
}: {
  themeMode: ThemeMode;
  onCycleTheme: () => void;
  onSuccess: (session: SessionInfo) => void;
}) {
  const { t, lang, setLang } = useI18n();
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    setLoading(true);
    try {
      const session = await apiRequest<SessionInfo>("/api/hub/auth/login", {
        method: "POST",
        body: JSON.stringify({ username, password }),
      });
      setCsrfToken(session.csrf_token);
      onSuccess(session);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("status.error"));
    } finally {
      setLoading(false);
    }
  };

  const ThemeIcon = themeMode === "dark" ? Moon : themeMode === "light" ? Sun : Monitor;

  return (
    <div className="min-h-screen flex items-center justify-center p-4 bg-[var(--bg)]">
      <div className="panel-surface w-full max-w-4xl grid grid-cols-1 md:grid-cols-[1.15fr_1fr] overflow-hidden shadow-[var(--shadow-md)]">
        <div className="flex flex-col justify-between gap-6 border-b md:border-b-0 md:border-r border-[var(--border-1)] bg-[var(--surface-2)] p-6 sm:p-7">
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2.5">
              <img src="/favicon.svg" alt="" className="h-7 w-7" />
              <span className="text-base font-semibold tracking-tight text-[var(--text-1)]">
                {t("app.name")}
              </span>
            </div>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => setLang(lang === "vi" ? "en" : "vi")}
                className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-1 text-xs font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
              >
                <Globe className="h-3.5 w-3.5" strokeWidth={1.75} />
                <span>{lang.toUpperCase()}</span>
              </button>
              <button
                type="button"
                onClick={onCycleTheme}
                className="inline-flex items-center gap-1 rounded-[var(--r-sm)] border border-[var(--border-1)] bg-[var(--surface)] px-2 py-1 text-xs font-medium text-[var(--text-2)] hover:text-[var(--text-1)]"
                title={t(`theme.${themeMode}`)}
                aria-label={t(`theme.${themeMode}`)}
              >
                <ThemeIcon className="h-3.5 w-3.5" strokeWidth={1.75} />
              </button>
            </div>
          </div>

          <div className="space-y-3">
            <p className="text-xs font-semibold text-[var(--accent-text)]">
              {t("login.eyebrow")}
            </p>
            <h1 className="text-[22px] font-semibold leading-snug tracking-tight text-[var(--text-1)]">
              {t("login.headline")}
            </h1>
            <p className="text-[13px] leading-relaxed text-[var(--text-2)]">{t("login.intro")}</p>
          </div>

          <div className="space-y-2 border-t border-[var(--border-1)] pt-4 text-xs text-[var(--text-2)]">
            <div className="flex items-center justify-between">
              <span>{t("login.spec.gateway")}</span>
              <span className="font-mono text-[var(--text-1)]">/v1/*</span>
            </div>
            <div className="flex items-center justify-between">
              <span>{t("login.spec.dashboard")}</span>
              <span className="font-mono text-[var(--text-1)]">vi / en</span>
            </div>
            <div className="flex items-center justify-between">
              <span>{t("login.spec.mirror")}</span>
              <span className="font-mono text-[var(--text-1)]">claude.ai</span>
            </div>
          </div>
        </div>

        <div className="flex flex-col justify-center p-6 sm:p-7">
          <div className="mb-5">
            <div className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--ok)] mb-1">
              <ShieldCheck className="h-3.5 w-3.5" strokeWidth={1.75} />
              <span>{t("login.subtitle")}</span>
            </div>
            <h2 className="text-lg font-semibold text-[var(--text-1)]">{t("login.title")}</h2>
          </div>

          <form onSubmit={handleSubmit} className="space-y-4">
            <label className="block space-y-1.5">
              <span className="block text-xs font-medium text-[var(--text-2)]">{t("login.username")}</span>
              <input
                type="text"
                required
                autoComplete="username"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-2 text-[13px] text-[var(--text-1)]"
              />
            </label>

            <label className="block space-y-1.5">
              <span className="block text-xs font-medium text-[var(--text-2)]">{t("login.password")}</span>
              <input
                type="password"
                required
                autoFocus
                autoComplete="current-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="w-full rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 py-2 text-[13px] text-[var(--text-1)]"
              />
            </label>

            {error && (
              <div
                role="alert"
                className="rounded-[var(--r-md)] bg-[var(--bad-bg)] px-3 py-2 text-[13px] text-[var(--bad)]"
              >
                {error}
              </div>
            )}

            <button
              type="submit"
              disabled={loading}
              className="btn-primary w-full py-2 text-[13px] font-medium disabled:opacity-60 cursor-pointer"
            >
              {loading ? t("login.submitting") : t("login.submit")}
            </button>
          </form>
        </div>
      </div>
    </div>
  );
}
