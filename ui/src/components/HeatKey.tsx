import { useTheme } from "@/components/ThemeProvider";
import { heatStops } from "@/lib/heat";

/** Legend for the recency scale. */
export function HeatKey() {
  const { resolvedTheme } = useTheme();
  return (
    <div className="flex items-center gap-2 text-[13px] text-muted-foreground">
      Just now
      <span
        aria-hidden
        className="h-1.5 w-24 rounded-full"
        style={{ background: `linear-gradient(90deg, ${heatStops(resolvedTheme).join(", ")})` }}
      />
      4 days or older
    </div>
  );
}
