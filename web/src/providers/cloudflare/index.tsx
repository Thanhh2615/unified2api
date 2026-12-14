import { CloudflareMark } from "../../components/BrandMark";
import { createFreeKitModule, FREE_MIRROR_PROVIDER_MAP } from "../_shared/freekit";
import type { ProviderModule } from "../registry";

export const cloudflareVi = {
  "cloudflare.name": "Cloudflare Workers AI",
  "cloudflare.subtitle": "Chạy mô hình theo Account ID với Bearer API Token hoặc Global Key và tự dò tài khoản",
  "cloudflare.rateLimit": "10k Neurons / ngày",
  "cloudflare.quotaNote":
    "Miễn phí 10,000 Neurons mỗi ngày theo Account ID (reset 00:00 UTC).",
} as const;

export const cloudflareEn: Record<keyof typeof cloudflareVi, string> = {
  "cloudflare.name": "Cloudflare Workers AI",
  "cloudflare.subtitle": "Runs models per Account ID with Bearer API Token or Global Key and auto-detect account",
  "cloudflare.rateLimit": "10k Neurons / day",
  "cloudflare.quotaNote":
    "10,000 free Neurons per day per Account ID (resets 00:00 UTC).",
};

const meta = FREE_MIRROR_PROVIDER_MAP.cloudflare;

export const cloudflareModule: ProviderModule = createFreeKitModule({
  id: "cloudflare",
  name: meta.name,
  shortCode: "CF",
  icon: CloudflareMark,
  getKeyUrl: meta.getKeyUrl,
  docsUrl: meta.docsUrl,
  rateLimitSummary: meta.rateLimitSummary,
  i18nVi: cloudflareVi,
  i18nEn: cloudflareEn,
});
