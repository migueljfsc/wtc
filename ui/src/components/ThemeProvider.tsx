import type { ResolvedTheme } from "@/lib/heat";
import { createContext, useContext, useLayoutEffect, useMemo, useState, useSyncExternalStore } from "react";

type Theme = "dark" | "light" | "system";

interface ThemeState {
  theme: Theme;
  /** What is actually on screen once "system" is resolved. */
  resolvedTheme: ResolvedTheme;
  setTheme: (t: Theme) => void;
}

const ThemeContext = createContext<ThemeState | null>(null);
const STORAGE_KEY = "wtc.theme";

const darkQuery = window.matchMedia("(prefers-color-scheme: dark)");

function subscribeSystem(onChange: () => void) {
  darkQuery.addEventListener("change", onChange);
  return () => darkQuery.removeEventListener("change", onChange);
}

export function ThemeProvider({ children }: { children: React.ReactNode }) {
  const [theme, setThemeState] = useState<Theme>(
    () => (localStorage.getItem(STORAGE_KEY) as Theme) || "system",
  );

  const systemDark = useSyncExternalStore(subscribeSystem, () => darkQuery.matches);
  const resolvedTheme: ResolvedTheme =
    theme === "system" ? (systemDark ? "dark" : "light") : theme;

  useLayoutEffect(() => {
    const { classList } = window.document.documentElement;
    classList.remove("light", "dark");
    classList.add(resolvedTheme);
  }, [resolvedTheme]);

  const value = useMemo<ThemeState>(
    () => ({
      theme,
      resolvedTheme,
      setTheme: (t: Theme) => {
        localStorage.setItem(STORAGE_KEY, t);
        setThemeState(t);
      },
    }),
    [theme, resolvedTheme],
  );

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}

// eslint-disable-next-line react-refresh/only-export-components
export function useTheme(): ThemeState {
  const ctx = useContext(ThemeContext);
  if (!ctx) {
    throw new Error("useTheme must be used within a ThemeProvider");
  }
  return ctx;
}
