export type ThemeMode = "auto" | "light" | "dark";

const THEME_STORAGE_KEY = "unified2api.ui.theme";

export function getStoredThemeMode(): ThemeMode {
  try {
    const saved = localStorage.getItem(THEME_STORAGE_KEY);
    if (saved === "light" || saved === "dark" || saved === "auto") {
      return saved;
    }
  } catch {
    // ignore storage failures
  }
  return "auto";
}

export function resolveDarkTheme(mode: ThemeMode): boolean {
  if (mode === "dark") return true;
  if (mode === "light") return false;
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-color-scheme: dark)").matches
  );
}

export function applyThemeMode(mode: ThemeMode): void {
  try {
    localStorage.setItem(THEME_STORAGE_KEY, mode);
  } catch {
    // ignore
  }
  if (typeof document !== "undefined") {
    const root = document.documentElement;
    const nextTheme = resolveDarkTheme(mode) ? "dark" : "light";
    const prevTheme = root.getAttribute("data-theme");
    const isThemeSwitch = prevTheme !== null && prevTheme !== nextTheme;
    if (isThemeSwitch) {
      root.setAttribute("data-theme-switching", "1");
    }
    root.setAttribute("data-theme", nextTheme);
    root.setAttribute("data-theme-mode", mode);
    if (isThemeSwitch) {
      // Flush style recalc while transitions are suppressed so dark/light surfaces snap together cleanly.
      void root.offsetHeight;
      root.removeAttribute("data-theme-switching");
    }
  }
}
