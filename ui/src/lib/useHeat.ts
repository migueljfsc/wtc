import { useCallback, type CSSProperties } from "react";
import { useTheme } from "@/components/ThemeProvider";
import { heatColor, heatText } from "@/lib/heat";

/** Sets --heat / --heat-text for a timestamp. `now` is the "as of" moment. */
export function useHeat(now?: number): (iso: string) => CSSProperties {
  const { resolvedTheme } = useTheme();
  return useCallback(
    (iso) =>
      ({
        "--heat": heatColor((now ?? Date.now()) - new Date(iso).getTime(), resolvedTheme),
        "--heat-text": heatText(resolvedTheme),
      }) as CSSProperties,
    [now, resolvedTheme],
  );
}
