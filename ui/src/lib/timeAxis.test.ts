import { test } from "node:test";
import assert from "node:assert/strict";
import { position, ticks } from "./timeAxis.ts";

process.env.TZ = "Europe/Lisbon";
const t = (s: string) => new Date(s).getTime();
const at = (list: { at: number }[]) => list.map((x) => new Date(x.at).toTimeString().slice(0, 5));

test("a day gets round hours", () => {
  const list = ticks(t("2026-12-23T11:20:00"), t("2026-12-24T11:20:00"), 6);
  assert.deepEqual(at(list), ["12:00", "18:00", "00:00", "06:00"]);
});

test("a week gets midnights, a quarter gets fewer", () => {
  const week = ticks(t("2026-12-17T11:20:00"), t("2026-12-24T11:20:00"), 8);
  assert.equal(week.length, 7);
  assert.ok(at(week).every((x) => x === "00:00"));
  assert.ok(ticks(t("2026-09-24T00:00:00"), t("2026-12-24T00:00:00"), 8).length <= 8);
});

test("midnights stay midnights when the clocks change", () => {
  const list = ticks(t("2026-10-23T12:00:00"), t("2026-10-28T12:00:00"), 8);
  assert.ok(at(list).every((x) => x === "00:00"), at(list).join());
});

test("labels name the day at midnight and the hour otherwise", () => {
  const labels = ticks(t("2026-12-23T11:20:00"), t("2026-12-24T11:20:00"), 6).map((x) => x.label);
  assert.match(labels[0], /12/);
  assert.match(labels[2], /24/);
});

test("an empty or backwards range has no ticks", () => {
  assert.deepEqual(ticks(5, 5, 6), []);
  assert.deepEqual(ticks(9, 5, 6), []);
});

test("position is a share of the range, or nothing outside it", () => {
  assert.equal(position(50, 0, 100), 50);
  assert.equal(position(-1, 0, 100), undefined);
  assert.equal(position(101, 0, 100), undefined);
});
