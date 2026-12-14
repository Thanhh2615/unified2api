import { OpenRouterMark } from "../../components/BrandMark";
import { createFreeKitModule, FREE_MIRROR_PROVIDER_MAP } from "../_shared/freekit";
import type { ProviderModule } from "../registry";

export const openrouterVi = {
  "openrouter.name": "OpenRouter",
  "openrouter.subtitle": "Hỗ trợ model :free, bảo vệ free_only và đăng nhập 1 chạm OAuth PKCE",
  "openrouter.rateLimit": "20 RPM · 50/1k RPD :free",
  "openrouter.quotaNote":
    "Hạn mức :free tính theo tài khoản (20 RPM, 50 RPD hoặc 1,000 RPD khi lifetime credits >= $10).",
} as const;

export const openrouterEn: Record<keyof typeof openrouterVi, string> = {
  "openrouter.name": "OpenRouter",
  "openrouter.subtitle": "Supports :free routing, free_only protection, and 1-click OAuth PKCE",
  "openrouter.rateLimit": "20 RPM · 50/1k RPD :free",
  "openrouter.quotaNote":
    ":free limits are account-scoped (20 RPM, 50 RPD, or 1,000 RPD when lifetime credits >= $10).",
};

const meta = FREE_MIRROR_PROVIDER_MAP.openrouter;

export const openrouterModule: ProviderModule = createFreeKitModule({
  id: "openrouter",
  name: meta.name,
  shortCode: "OR",
  icon: OpenRouterMark,
  getKeyUrl: meta.getKeyUrl,
  docsUrl: meta.docsUrl,
  rateLimitSummary: meta.rateLimitSummary,
  i18nVi: openrouterVi,
  i18nEn: openrouterEn,
});
