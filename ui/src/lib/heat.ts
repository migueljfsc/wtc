// Recency as colour: a fixed scale from "now" to "4 days or older", so a colour
// means the same age whatever time range is on screen. Always shown next to the
// age as text. No "@/" imports: Node's test runner loads this file directly.
export type ResolvedTheme = "light" | "dark";

const HOUR = 3_600_000;
const HOURS = [0, 12, 36, 96];
const SCALE: Record<ResolvedTheme, number[][]> = {
  // #D91C84 #8F3BD6 #3355E0 #66708F
  light: [[217, 28, 132], [143, 59, 214], [51, 85, 224], [102, 112, 143]],
  // #FF4FA8 #A968F5 #5F7DFF #7C88B4
  dark: [[255, 79, 168], [169, 104, 245], [95, 125, 255], [124, 136, 180]],
};

/** The scale's anchor colours, newest first, for drawing a legend. */
export function heatStops(theme: ResolvedTheme): string[] {
  return SCALE[theme].map((c) => `rgb(${c.join(", ")})`);
}

export function heatColor(ageMs: number, theme: ResolvedTheme): string {
  const max = HOURS[HOURS.length - 1];
  const h = Number.isNaN(ageMs) ? max : Math.min(max, Math.max(0, ageMs / HOUR));
  const i = Math.max(1, HOURS.findIndex((stop) => h <= stop));
  const k = (h - HOURS[i - 1]) / (HOURS[i] - HOURS[i - 1]);
  const [from, to] = [SCALE[theme][i - 1], SCALE[theme][i]];
  return `rgb(${from.map((v, j) => Math.round(v + (to[j] - v) * k)).join(", ")})`;
}

/** Text on a heat colour. One value per theme keeps AA contrast at every age. */
export function heatText(theme: ResolvedTheme): string {
  return theme === "light" ? "#FFFFFF" : "#14172A";
}
