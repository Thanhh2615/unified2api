import { NvidiaMark } from "../../components/BrandMark";
import { createFreeKitModule, FREE_MIRROR_PROVIDER_MAP } from "../_shared/freekit";
import type { ProviderModule } from "../registry";

export const nvidianimVi = {
  "nvidianim.name": "NVIDIA NIM",
  "nvidianim.subtitle": "ID nvidia-nim tách khỏi tiền tố nvidia/*, thực thi 40 RPM và 6 slot concurrency xoay tức thì",
  "nvidianim.rateLimit": "40 RPM · 6 slots",
  "nvidianim.quotaNote":
    "Thực thi 40 RPM + 6 slot concurrency không chặn và cô lập cooldown cho lỗi 400 Function DEGRADED.",
} as const;

export const nvidianimEn: Record<keyof typeof nvidianimVi, string> = {
  "nvidianim.name": "NVIDIA NIM",
  "nvidianim.subtitle": "nvidia-nim ID avoids nvidia/* prefix collision with 40 RPM and 6 instant-rotation slots",
  "nvidianim.rateLimit": "40 RPM · 6 slots",
  "nvidianim.quotaNote":
    "Enforces 40 RPM + 6 non-blocking concurrency slots and model-scoped cooldown for 400 Function DEGRADED.",
};

const meta = FREE_MIRROR_PROVIDER_MAP["nvidia-nim"];

export const nvidianimModule: ProviderModule = createFreeKitModule({
  id: "nvidia-nim",
  name: meta.name,
  shortCode: "NIM",
  icon: NvidiaMark,
  getKeyUrl: meta.getKeyUrl,
  docsUrl: meta.docsUrl,
  rateLimitSummary: meta.rateLimitSummary,
  i18nVi: nvidianimVi,
  i18nEn: nvidianimEn,
});
