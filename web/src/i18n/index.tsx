import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { hubVi } from "./vi";
import { hubEn } from "./en";
import { getProviderModules } from "../providers/registry";

export type Lang = "vi" | "en";

const LANG_STORAGE_KEY = "unified2api.ui.lang";

function readInitialLang(): Lang {
  try {
    const saved = localStorage.getItem(LANG_STORAGE_KEY);
    if (saved === "vi" || saved === "en") return saved;
  } catch {
    // ignore storage failures
  }
  return "vi";
}

function formatArgs(template: string, args: ReadonlyArray<string | number>): string {
  return template.replace(/\{(\d+)\}/g, (match, indexStr: string) => {
    const idx = Number(indexStr);
    const val = args[idx];
    return val !== undefined ? String(val) : match;
  });
}

export interface I18nContextValue {
  lang: Lang;
  locale: string;
  setLang: (next: Lang) => void;
  t: (key: string, ...args: Array<string | number>) => string;
}

const I18nContext = createContext<I18nContextValue | null>(null);

export function I18nProvider({ children }: { children: ReactNode }) {
  const [lang, setLangState] = useState<Lang>(readInitialLang);

  const setLang = useCallback((next: Lang) => {
    setLangState(next);
    try {
      localStorage.setItem(LANG_STORAGE_KEY, next);
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    document.documentElement.lang = lang;
  }, [lang]);

  const dictionary = useMemo(() => {
    const merged: Record<string, string> = { ...(lang === "vi" ? hubVi : hubEn) };
    for (const mod of getProviderModules()) {
      const table = lang === "vi" ? mod.i18n.vi : mod.i18n.en;
      Object.assign(merged, table);
    }
    return merged;
  }, [lang]);

  const t = useCallback(
    (key: string, ...args: Array<string | number>): string => {
      const template = dictionary[key] ?? key;
      return args.length > 0 ? formatArgs(template, args) : template;
    },
    [dictionary],
  );

  const value = useMemo<I18nContextValue>(
    () => ({
      lang,
      locale: lang === "vi" ? "vi-VN" : "en-US",
      setLang,
      t,
    }),
    [lang, setLang, t],
  );

  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext);
  if (!ctx) {
    throw new Error("useI18n must be used within I18nProvider");
  }
  return ctx;
}
