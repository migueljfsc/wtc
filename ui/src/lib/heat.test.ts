import { test } from "node:test";
import assert from "node:assert/strict";
import { heatColor, heatText } from "./heat.ts";

const H = 3_600_000;

test("hits the spec's anchor colours", () => {
  assert.equal(heatColor(0, "dark"), "rgb(255, 216, 77)"); // yellow
  assert.equal(heatColor(8 * H, "dark"), "rgb(255, 157, 69)"); // orange
  assert.equal(heatColor(12 * H, "light"), "rgb(217, 28, 132)"); // pink
  assert.equal(heatColor(30 * H, "light"), "rgb(143, 59, 214)"); // violet
  assert.equal(heatColor(60 * H, "dark"), "rgb(100, 130, 255)"); // blue
  assert.equal(heatColor(96 * H, "dark"), "rgb(124, 136, 180)");
});

test("clamps future and very old ages", () => {
  assert.equal(heatColor(-5 * H, "light"), heatColor(0, "light"));
  assert.equal(heatColor(9000 * H, "light"), heatColor(96 * H, "light"));
});

test("an unparseable age falls back to the oldest colour", () => {
  assert.equal(heatColor(NaN, "dark"), heatColor(96 * H, "dark"));
});

const lum = (c: number[]) => {
  const [r, g, b] = c.map((v) => {
    const s = v / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const hex = (h: string) => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));

test("text stays at 4.5:1 or better at every age", () => {
  for (const theme of ["light", "dark"] as const) {
    for (let h = 0; h <= 96; h += 0.25) {
      const bg = lum(heatColor(h * H, theme).match(/\d+/g)!.map(Number));
      const fg = lum(hex(heatText(h * H, theme)));
      const ratio = (Math.max(bg, fg) + 0.05) / (Math.min(bg, fg) + 0.05);
      assert.ok(ratio >= 4.5, `${theme} ${h}h is ${ratio.toFixed(2)}`);
    }
  }
});
