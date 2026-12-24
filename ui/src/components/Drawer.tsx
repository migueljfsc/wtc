import { useEffect, useRef } from "react";
import { X } from "lucide-react";
import { Button } from "@/components/ui/button";

const FOCUSABLE = "a[href], button:not([disabled]), input, select, textarea, [tabindex='0']";

/**
 * Floating side panel for details. Hand-built (no Radix dependency): Escape or
 * an outside click closes it, the page behind doesn't scroll, Tab stays inside,
 * and focus goes back to whatever opened it.
 */
export function Drawer({
  open,
  onClose,
  title,
  children,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  children: React.ReactNode;
}) {
  const panel = useRef<HTMLDivElement>(null);

  // Separate from the key handler below so a new onClose doesn't move focus.
  useEffect(() => {
    if (!open) return;
    const opener = document.activeElement as HTMLElement | null;
    const overflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    panel.current?.focus();
    return () => {
      document.body.style.overflow = overflow;
      opener?.focus();
    };
  }, [open]);

  // Following a link inside swaps the content and drops the focused element.
  useEffect(() => {
    if (open && !panel.current?.contains(document.activeElement)) panel.current?.focus();
  }, [open, title]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      // The search dialog can open on top; its keys are its own.
      if (document.querySelector("dialog[open]")) return;
      if (e.key === "Escape") onClose();
      if (e.key !== "Tab" || !panel.current) return;
      const items = [...panel.current.querySelectorAll<HTMLElement>(FOCUSABLE)];
      const first = items[0];
      const last = items[items.length - 1];
      const at = document.activeElement;
      if (e.shiftKey && (at === first || at === panel.current)) {
        e.preventDefault();
        last?.focus();
      } else if (!e.shiftKey && at === last) {
        e.preventDefault();
        first?.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  if (!open) return null;

  return (
    <div className="fixed inset-0 z-50">
      <div className="absolute inset-0 bg-black/35 motion-safe:animate-in motion-safe:fade-in" onClick={onClose} aria-hidden />
      <div
        ref={panel}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="absolute inset-0 flex flex-col bg-raised outline-none motion-safe:animate-in motion-safe:slide-in-from-right-8 motion-safe:fade-in sm:inset-y-3 sm:right-3 sm:left-auto sm:w-[30rem] sm:rounded-[18px] sm:shadow-float"
      >
        <div className="flex items-start justify-between gap-3 px-5 pt-5 pb-3">
          <h2 className="min-w-0 pt-1 text-lg leading-tight font-semibold tracking-tight break-words">{title}</h2>
          <Button variant="ghost" size="icon" aria-label="Close" className="-mt-1 -mr-2 shrink-0" onClick={onClose}>
            <X />
          </Button>
        </div>
        <div tabIndex={0} role="region" aria-label="Details" className="flex-1 overflow-auto px-5 pb-6 focus-visible:-outline-offset-2">{children}</div>
      </div>
    </div>
  );
}
