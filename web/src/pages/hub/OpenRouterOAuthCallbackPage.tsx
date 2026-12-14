import { useEffect, useRef, useState } from "react";
import { AlertCircle, ArrowLeft, CheckCircle2, Loader2 } from "lucide-react";
import { ApiError, apiRequest, setCsrfToken } from "../../lib/api";
import { useI18n } from "../../i18n";
import { OpenRouterMark } from "../../components/BrandMark";
import { runExchangeOnce } from "../../providers/_shared/freekit/oauthExchange";
import type { SessionInfo } from "../../types/hub";

type ExchangePhase = "exchanging" | "success" | "auth_required" | "error";

class AuthRequiredError extends Error {
  constructor() {
    super("auth_required");
  }
}

function readCallbackParams(): { code: string; state: string; error: string } {
  if (typeof window === "undefined") {
    return { code: "", state: "", error: "" };
  }
  const searchParams = new URLSearchParams(window.location.search);
  const hashIdx = window.location.hash.indexOf("?");
  const hashParams = hashIdx >= 0 ? new URLSearchParams(window.location.hash.slice(hashIdx + 1)) : null;

  const code = (searchParams.get("code") ?? hashParams?.get("code") ?? "").trim();
  const state = (searchParams.get("state") ?? hashParams?.get("state") ?? "").trim();
  const err = (
    searchParams.get("error_description") ??
    searchParams.get("error") ??
    hashParams?.get("error_description") ??
    hashParams?.get("error") ??
    ""
  ).trim();
  return { code, state, error: err };
}

function redirectToOpenRouterKeys(onDone?: () => void): void {
  if (typeof window !== "undefined") {
    window.history.replaceState(null, "", "/#free/keys?provider=openrouter");
    window.location.hash = "#free/keys?provider=openrouter";
  }
  onDone?.();
}

export function OpenRouterOAuthCallbackPage({
  onComplete,
}: {
  onComplete?: () => void;
}) {
  const { t } = useI18n();
  const [phase, setPhase] = useState<ExchangePhase>("exchanging");
  const [message, setMessage] = useState("");
  const completedKeyRef = useRef<string>("");
  const onCompleteRef = useRef(onComplete);
  onCompleteRef.current = onComplete;

  useEffect(() => {
    const { code, state, error } = readCallbackParams();
    if (error) {
      setPhase("error");
      setMessage(t("hub.oauth.openrouter.failed", error));
      return;
    }
    if (!code || !state) {
      setPhase("error");
      setMessage(t("hub.oauth.openrouter.missingParams"));
      return;
    }

    const requestKey = `${state}:${code}`;
    if (completedKeyRef.current === requestKey) return;

    let redirectTimer: number | null = null;
    let cancelled = false;

    void runExchangeOnce(requestKey, async () => {
      let session: SessionInfo;
      try {
        session = await apiRequest<SessionInfo>("/api/hub/auth/session");
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          throw new AuthRequiredError();
        }
        throw err;
      }
      if (!session.authenticated) {
        throw new AuthRequiredError();
      }
      setCsrfToken(session.csrf_token);

      await apiRequest("/api/providers/openrouter/oauth/complete", {
        method: "POST",
        body: JSON.stringify({ code, state }),
      });
    }).then(
      () => {
        completedKeyRef.current = requestKey;
        if (cancelled) return;
        setPhase("success");
        setMessage(t("hub.oauth.openrouter.success"));
        redirectTimer = window.setTimeout(() => {
          redirectToOpenRouterKeys(onCompleteRef.current);
        }, 700);
      },
      (err: unknown) => {
        if (cancelled) return;
        if (err instanceof AuthRequiredError) {
          setPhase("auth_required");
          setMessage(t("hub.oauth.openrouter.authRequired"));
          return;
        }
        const msg = err instanceof Error ? err.message : String(err);
        setPhase("error");
        setMessage(t("hub.oauth.openrouter.failed", msg));
      },
    );

    return () => {
      cancelled = true;
      if (redirectTimer !== null) {
        window.clearTimeout(redirectTimer);
      }
    };
  }, [t]);

  return (
    <div className="min-h-screen flex items-center justify-center bg-[var(--bg)] p-4">
      <section className="panel-surface w-full max-w-md p-6 space-y-4 shadow-[var(--shadow-md)]">
        <div className="flex items-center gap-3">
          <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-[var(--r-md)] border border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-1)]">
            <OpenRouterMark className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <h1 className="text-sm font-semibold text-[var(--text-1)]">
              {t("hub.oauth.openrouter.title")}
            </h1>
            <p className="font-mono text-[11px] text-[var(--text-3)]">
              /oauth/openrouter/callback
            </p>
          </div>
        </div>

        <div
          role={phase === "error" ? "alert" : "status"}
          className={`flex items-start gap-2.5 rounded-[var(--r-md)] border px-3 py-2.5 text-xs leading-relaxed ${
            phase === "success"
              ? "border-[var(--ok)]/40 bg-[var(--ok-bg)] text-[var(--ok)]"
              : phase === "error"
                ? "border-[var(--bad)]/40 bg-[var(--bad-bg)] text-[var(--bad)]"
                : phase === "auth_required"
                  ? "border-[var(--warn)]/40 bg-[var(--warn-bg)] text-[var(--warn)]"
                  : "border-[var(--border-1)] bg-[var(--surface-2)] text-[var(--text-2)]"
          }`}
        >
          {phase === "exchanging" && (
            <Loader2 className="mt-0.5 h-4 w-4 shrink-0 animate-spin text-[var(--accent-text)]" />
          )}
          {phase === "success" && <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0" />}
          {(phase === "error" || phase === "auth_required") && (
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0" />
          )}
          <span className="break-words">
            {message || t("hub.oauth.openrouter.exchanging")}
          </span>
        </div>

        <div className="flex items-center justify-end gap-2">
          <button
            type="button"
            onClick={() => redirectToOpenRouterKeys(onComplete)}
            className="btn-primary inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium"
          >
            <ArrowLeft className="h-3.5 w-3.5" strokeWidth={1.75} />
            <span>{t("hub.oauth.openrouter.backToKeys")}</span>
          </button>
        </div>
      </section>
    </div>
  );
}
