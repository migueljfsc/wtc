// Recency as colour: a fixed scale from "now" to "4 days or older", so a colour
// means the same age whatever time range is on screen. Always shown next to the
// age as text. No "@/" imports: Node's test runner loads this file directly.
export type ResolvedTheme = "light" | "dark";

const HOUR = 3_600_000;
// Orange turns pink quickly: the way there passes red, which means trouble.
const HOURS = [0, 8, 12, 30, 60, 96];
// Hot to cold: yellow, orange, pink, violet, blue, grey.
const SCALE: Record<ResolvedTheme, number[][]> = {
  // #F7B500 #F2762E #D91C84 #8F3BD6 #3355E0 #66708F
  light: [[247, 181, 0], [242, 118, 46], [217, 28, 132], [143, 59, 214], [51, 85, 224], [102, 112, 143]],
  // #FFD84D #FF9D45 #FF5CA0 #B06CF5 #6482FF #7C88B4
  dark: [[255, 216, 77], [255, 157, 69], [255, 92, 160], [176, 108, 245], [100, 130, 255], [124, 136, 180]],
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

/**
 * Text on a heat colour: dark on the hot end, white on the cold end of the light
 * theme, whichever keeps AA contrast. The dark theme's colours all take dark text.
 */
export function heatText(ageMs: number, theme: ResolvedTheme): string {
  if (theme === "dark") return "#14172A";
  const [r, g, b] = heatColor(ageMs, theme).match(/\d+/g)!.map((v) => {
    const s = Number(v) / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b > 0.18 ? "#000000" : "#FFFFFF";
}
