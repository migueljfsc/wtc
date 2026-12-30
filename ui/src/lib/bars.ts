// The scale of a bar chart. No "@/" imports: Node's test runner loads this file directly.

/** Round steps from 0 to at least `max`, at most five of them. Counts, so whole numbers. */
export function ticks(max: number): number[] {
  const rough = Math.max(1, max / 4);
  const size = 10 ** Math.floor(Math.log10(rough));
  const step = Math.ceil([1, 2, 5, 10].map((n) => n * size).find((n) => n >= rough)!);
  return Array.from({ length: Math.ceil(Math.max(max, 1) / step) + 1 }, (_, i) => i * step);
}

/** Which of `n` columns get a label, so that no more than `most` do. */
export function labelled(n: number, most: number): number[] {
  const every = Math.max(1, Math.ceil(n / most));
  return Array.from({ length: Math.ceil(n / every) }, (_, i) => i * every);
}
