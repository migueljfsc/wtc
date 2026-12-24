import { useCallback, useSyncExternalStore, type CSSProperties } from "react";
import { useTheme } from "@/components/ThemeProvider";
import { heatColor, heatText } from "@/lib/heat";

const MINUTE = 60_000;
const everyMinute = (tick: () => void) => {
  const timer = setInterval(tick, MINUTE);
  return () => clearInterval(timer);
};
const thisMinute = () => Math.floor(Date.now() / MINUTE);

/** Sets --heat / --heat-text for a timestamp. `now` is the "as of" moment.
 *  Re-renders each minute, so ages and colours keep moving on an idle page. */
export function useHeat(now?: number): (iso: string) => CSSProperties {
  const { resolvedTheme } = useTheme();
  useSyncExternalStore(everyMinute, thisMinute);
  return useCallback(
    (iso) => {
      const age = (now ?? Date.now()) - new Date(iso).getTime();
      return {
        "--heat": heatColor(age, resolvedTheme),
        "--heat-text": heatText(age, resolvedTheme),
      } as CSSProperties;
    },
    [now, resolvedTheme],
  );
}
