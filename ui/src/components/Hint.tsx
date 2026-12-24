import { useId, useState } from "react";

/**
 * Shows the full value behind a shortened label on hover and keyboard focus.
 * Fixed-positioned so a scrolling grid can't clip it.
 */
export function Hint({ text, children }: { text: string; children: React.ReactNode }) {
  const id = useId();
  const [at, setAt] = useState<{ x: number; y: number } | null>(null);
  const show = (e: React.SyntheticEvent<HTMLElement>) => {
    // The content itself: the wrapper has no box when that is positioned.
    const box = (e.currentTarget.firstElementChild ?? e.currentTarget).getBoundingClientRect();
    setAt({ x: Math.max(8, Math.min(box.left, window.innerWidth - 328)), y: box.top - 6 });
  };
  const hide = () => setAt(null);
  return (
    <span aria-describedby={id} onMouseEnter={show} onMouseLeave={hide} onFocus={show} onBlur={hide}>
      {children}
      <span
        id={id}
        role="tooltip"
        style={at ? { left: at.x, top: at.y } : undefined}
        className={
          at
            ? "pointer-events-none fixed z-50 -translate-y-full w-max max-w-80 rounded-lg bg-raised px-3 py-1.5 text-[13px] font-medium break-all text-foreground shadow-float"
            : "sr-only"
        }
      >
        {text}
      </span>
    </span>
  );
}
