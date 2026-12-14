import { useState, type FormEvent } from "react";
import { Monitor, Moon, ShieldCheck, Sun } from "lucide-react";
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

  const specRows: ReadonlyArray<{ name: string; route: string }> = [
    { name: t("login.spec.chat"), route: "POST /v1/chat/completions" },
    { name: t("login.spec.anthropic"), route: "POST /v1/messages" },
    { name: t("login.spec.models"), route: "GET /v1/models" },
    { name: t("login.spec.mirror"), route: "claude.ai · gemini.google.com" },
  ];

  return (
    <main className="min-h-dvh lg:h-dvh lg:min-h-[560px] lg:overflow-hidden grid grid-cols-1 lg:grid-cols-2 bg-[var(--surface)] text-[var(--text-1)]">
      {/* Left half: product architecture & protocol specs */}
      <section className="editorial-canvas flex flex-col justify-between gap-6 min-h-0 border-b lg:border-b-0 lg:border-r border-[var(--border-1)] px-6 py-6 sm:px-10 sm:py-8 lg:px-12 lg:py-10">
        <header className="h-11 shrink-0 flex items-center justify-between gap-3 pb-3 border-b border-[var(--border-1)]">
          <div className="inline-flex items-center gap-2.5 shrink-0">
            <img src="/favicon.svg" alt="" className="h-6 w-6 shrink-0" />
            <span className="text-[17px] font-semibold tracking-[-0.02em] leading-none text-[var(--text-1)] whitespace-nowrap">
              {t("app.name")}
            </span>
          </div>
          <span className="font-mono text-[13px] leading-none text-[var(--text-3)] truncate text-right min-w-0">
            {t("login.meta")}
          </span>
        </header>

        <div className="w-full max-w-[520px] mx-auto my-auto flex flex-col gap-4">
          <h2 className="text-[28px] sm:text-[32px] font-medium tracking-[-0.03em] leading-[1.18] text-[var(--text-1)]">
            {t("login.headline")}
          </h2>
          <p className="text-[15px] leading-[1.6] text-[var(--text-2)] max-w-[48ch]">
            {t("login.intro")}
          </p>

          <div className="mt-2 rounded-[var(--r-lg)] border border-[var(--border-1)] bg-[var(--surface)] divide-y divide-[var(--border-1)] px-4">
            {specRows.map((row) => (
              <div
                key={row.route}
                className="flex items-baseline justify-between gap-4 py-3 text-[13.5px]"
              >
                <span className="font-medium text-[var(--text-1)]">{row.name}</span>
                <span className="font-mono text-[12.5px] text-[var(--text-3)] tabular-nums">
                  {row.route}
                </span>
              </div>
            ))}
          </div>
        </div>

        <footer className="h-9 shrink-0 pt-3 border-t border-[var(--border-1)] flex items-center justify-between gap-4 font-mono text-[13px] leading-none text-[var(--text-3)]">
          <span>{t("login.footLeft")}</span>
          <span>{t("login.footRight")}</span>
        </footer>
      </section>

      {/* Right half: admin authentication form */}
      <form
        onSubmit={handleSubmit}
        className="flex flex-col justify-between gap-6 min-h-0 bg-[var(--surface)] px-6 py-6 sm:px-10 sm:py-8 lg:px-12 lg:py-10"
      >
        <div className="h-11 shrink-0 flex items-center justify-between gap-3 pb-3 border-b border-[var(--border-1)]">
          <span className="font-mono text-[13px] font-medium leading-none text-[var(--accent-text)]">
            {t("login.restricted")}
          </span>
          <div className="inline-flex items-center gap-2 shrink-0">
            <button
              type="button"
              onClick={onCycleTheme}
              title={t(`theme.${themeMode}`)}
              aria-label={t(`theme.${themeMode}`)}
              className="inline-flex h-7 items-center gap-1.5 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-2.5 text-xs font-medium text-[var(--text-2)] hover:bg-[var(--surface-2)] hover:text-[var(--text-1)] transition-colors cursor-pointer"
            >
              <ThemeIcon className="h-3.5 w-3.5 shrink-0" strokeWidth={1.75} />
              <span>{t(`theme.${themeMode}`)}</span>
            </button>

            <div
              role="group"
              aria-label="Language"
              className="inline-flex h-7 items-center rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--bg)] p-0.5 text-xs"
            >
              {(["vi", "en"] as const).map((code) => {
                const active = lang === code;
                return (
                  <button
                    key={code}
                    type="button"
                    onClick={() => setLang(code)}
                    aria-pressed={active}
                    className={`rounded-[4px] px-2 py-0.5 font-mono text-xs leading-none transition-colors cursor-pointer ${
                      active
                        ? "bg-[var(--surface)] text-[var(--text-1)] font-medium shadow-xs"
                        : "text-[var(--text-3)] hover:text-[var(--text-1)]"
                    }`}
                  >
                    {code.toUpperCase()}
                  </button>
                );
              })}
            </div>
          </div>
        </div>

        <div className="w-full max-w-[380px] mx-auto my-auto flex flex-col">
          <h1 className="text-[24px] font-medium tracking-[-0.02em] leading-[1.2] text-[var(--text-1)]">
            {t("login.title")}
          </h1>
          <p className="mt-1.5 mb-6 text-[14px] text-[var(--text-2)]">{t("login.sub")}</p>

          <div className="space-y-4">
            <label className="block space-y-1.5">
              <span className="block text-[13px] font-medium text-[var(--text-2)]">
                {t("login.username")}
              </span>
              <input
                type="text"
                required
                autoComplete="username"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                className="w-full h-10 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-[14px] text-[var(--text-1)]"
              />
            </label>

            <label className="block space-y-1.5">
              <span className="block text-[13px] font-medium text-[var(--text-2)]">
                {t("login.password")}
              </span>
              <input
                type="password"
                required
                autoFocus
                autoComplete="current-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="w-full h-10 rounded-[var(--r-md)] border border-[var(--border-2)] bg-[var(--surface)] px-3 text-[14px] text-[var(--text-1)]"
              />
            </label>

            {error && (
              <div
                role="alert"
                className="rounded-[var(--r-md)] border border-[var(--bad)]/25 bg-[var(--bad-bg)] px-3 py-2 text-[13px] text-[var(--bad)]"
              >
                {error}
              </div>
            )}

            <button
              type="submit"
              disabled={loading}
              className="btn-primary mt-2 w-full h-10 text-[14px] font-medium disabled:opacity-60 cursor-pointer"
            >
              {loading ? t("login.submitting") : t("login.submit")}
            </button>
          </div>
        </div>

        <footer className="h-9 shrink-0 pt-3 border-t border-[var(--border-1)] flex items-center gap-2 font-mono text-[13px] leading-none text-[var(--text-3)]">
          <ShieldCheck className="h-3.5 w-3.5 text-[var(--ok)] shrink-0" strokeWidth={1.75} />
          <span>{t("login.subtitle")}</span>
        </footer>
      </form>
    </main>
  );
}
