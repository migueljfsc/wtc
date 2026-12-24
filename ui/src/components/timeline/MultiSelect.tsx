import { useEffect, useRef, useState } from "react";
import { Check, ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";

/**
 * Compact multi-select for a timeline facet. The selection is a comma-joined
 * OR-set string (so the whole filter/saved-filter plumbing stays string-based);
 * onChange returns the new comma-joined value. A trigger button shows the label
 * + a count badge; the panel is a checkbox list, searchable for long facets
 * (service/actor). No popover dependency — outside-click / Escape close it.
 */
export function MultiSelect({
  label,
  value,
  options,
  onChange,
  searchable = false,
}: {
  label: string;
  value: string | undefined;
  options: string[];
  onChange: (v: string) => void;
  searchable?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const [alignRight, setAlignRight] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const selected = new Set((value ?? "").split(",").filter(Boolean));

  useEffect(() => {
    if (!open) return;
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", onDoc);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDoc);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  function toggle(o: string) {
    const next = new Set(selected);
    if (next.has(o)) next.delete(o);
    else next.add(o);
    onChange([...next].join(","));
  }

  const filtered =
    searchable && q
      ? options.filter((o) => o.toLowerCase().includes(q.toLowerCase()))
      : options;

  return (
    <div ref={ref} className="relative">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => {
          // Open towards the middle, so the widest panel (16rem) stays on screen.
          const box = ref.current?.getBoundingClientRect();
          setAlignRight(!!box && box.left + 256 > window.innerWidth && box.right >= 256);
          setOpen((v) => !v);
        }}
        className={cn(
          "flex h-8 items-center gap-1.5 rounded-lg bg-band px-3 font-medium transition-colors hover:bg-band-strong aria-expanded:bg-band-strong",
          selected.size > 0 && "bg-band-strong",
        )}
      >
        <span className={cn("capitalize", selected.size === 0 && "text-muted-foreground")}>{label}</span>
        {selected.size > 0 && (
          <span className="rounded-full bg-primary px-1.5 text-xs font-semibold leading-5 text-primary-foreground">
            {selected.size}
          </span>
        )}
        <ChevronDown className="size-3.5 text-muted-foreground" />
      </button>

      {open && (
        <div
          className={cn(
            "absolute z-20 mt-1 max-h-72 w-max max-w-[16rem] min-w-full overflow-auto rounded-2xl bg-raised p-2 shadow-float",
            alignRight ? "right-0" : "left-0",
          )}
        >
          {searchable && (
            <input
              autoFocus
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder={`Filter ${label}…`}
              className="mb-1 w-full rounded-lg bg-band px-2.5 py-1.5 text-[13px]"
            />
          )}
          {filtered.length === 0 ? (
            <p className="px-2.5 py-1.5 text-[13px] text-muted-foreground">No match.</p>
          ) : (
            filtered.map((o) => {
              const on = selected.has(o);
              return (
                <button
                  key={o}
                  type="button"
                  onClick={() => toggle(o)}
                  className={cn(
                    "flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[13px] transition-colors hover:bg-band-strong",
                    on ? "text-foreground" : "text-muted-foreground",
                  )}
                >
                  <span className="min-w-0 truncate">{o}</span>
                  {on && <Check className="size-3.5 shrink-0" />}
                </button>
              );
            })
          )}
        </div>
      )}
    </div>
  );
}
