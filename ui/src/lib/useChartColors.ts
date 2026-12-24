import { useTheme } from "@/components/ThemeProvider";

/**
 * Chart colors, resolved per theme. SVG presentation attributes don't resolve
 * CSS variables, so Recharts gets the literal values of the index.css tokens.
 * "failed" is always paired with a legend label.
 */
export function useChartColors() {
  const { resolvedTheme } = useTheme();
  return resolvedTheme === "dark"
    ? { events: "#6f86e8", failed: "#ff8c9b", grid: "#343a58", axis: "#a3aac6", surface: "#171a2c" }
    : { events: "#5b75e6", failed: "#c81e3a", grid: "#d9ddea", axis: "#5b627c", surface: "#f5f6fb" };
}
