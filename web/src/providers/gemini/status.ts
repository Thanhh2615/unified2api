import type { BadgeTone } from "../../components/Badge";
import type { GeminiCookieAccount } from "./types";

// Shared health presentation for Gemini cookie accounts. Used by the accounts
// table and the mirror rail so both surfaces describe the same state the same way.
export function geminiCookieTone(account: GeminiCookieAccount): BadgeTone {
  if (account.status === "disabled" || account.health === "disabled") return "neutral";
  if (account.health === "ok") return "ok";
  if (account.health === "dead") return "bad";
  return "warn";
}

export function geminiCookieLabel(
  account: GeminiCookieAccount,
  t: (key: string) => string,
): string {
  if (account.status === "disabled" || account.health === "disabled") {
    return t("gemini.accounts.healthDisabled");
  }
  if (account.health === "ok") return t("gemini.accounts.healthOk");
  if (account.health === "dead") return t("gemini.accounts.healthDead");
  return t("gemini.accounts.healthUnknown");
}
