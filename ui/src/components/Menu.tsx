import { useEffect, useRef, useState } from "react";
import { cn } from "@/lib/utils";

/**
 * A button that opens a small panel of links or actions. Closes on Escape, an
 * outside click, focus leaving, or picking an item. Hand-built, like Drawer
 * and MultiSelect, to avoid a popover dependency.
 */
export function Menu({
  label,
  icon,
  className,
  children,
}: {
  label: string;
  icon: React.ReactNode;
  className?: string;
  children: React.ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (!root.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      setOpen(false);
      trigger.current?.focus();
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  return (
    <div
      ref={root}
      className={cn("relative", className)}
      onBlur={(e) => {
        if (e.relatedTarget && !root.current?.contains(e.relatedTarget)) setOpen(false);
      }}
    >
      <button
        ref={trigger}
        type="button"
        aria-label={label}
        aria-expanded={open}
        title={label}
        onClick={() => setOpen((v) => !v)}
        className="flex size-9 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-band hover:text-foreground aria-expanded:bg-band-strong aria-expanded:text-foreground [&_svg]:size-4.5"
      >
        {icon}
      </button>
      {open && (
        <div
          className="absolute right-0 z-40 mt-2 flex w-52 flex-col rounded-2xl bg-raised p-2 shadow-float"
          onClick={(e) => {
            if (!(e.target as HTMLElement).closest("a, button")) return;
            setOpen(false);
            trigger.current?.focus();
          }}
        >
          {children}
        </div>
      )}
    </div>
  );
}
