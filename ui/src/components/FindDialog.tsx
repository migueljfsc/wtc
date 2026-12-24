import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { Search } from "lucide-react";
import { find, type Result } from "@/lib/find";
import { daysAgoISO, relativeTime, shortSha } from "@/lib/format";
import { useChangesets, useFacets } from "@/lib/queries";
import { useScopedLink } from "@/lib/useScopedLink";
import type { components } from "@/api/schema";

type Changeset = components["schemas"]["Changeset"];

const KIND = { service: "Service", change: "Change", page: "Page", trace: "Trace" };

/**
 * Find a service, change or page, or trace any commit. A native modal dialog,
 * so the browser handles Escape, the focus trap and returning focus.
 */
export function FindDialog({ pages, onClose }: { pages: { to: string; label: string }[]; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const navigate = useNavigate();
  const link = useScopedLink();
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);

  const facets = useFacets();
  const [since] = useState(() => daysAgoISO(30));
  const recent = useChangesets(since);

  const results = useMemo(
    () =>
      find<Changeset>(query, {
        services: facets.data?.services ?? [],
        changes: recent.data?.changesets ?? [],
        pages: pages.map((p) => p.label),
      }),
    [query, facets.data, recent.data, pages],
  );
  const current = Math.min(active, results.length - 1);

  useEffect(() => {
    dialog.current?.showModal();
  }, []);
  useEffect(() => {
    dialog.current?.querySelector("[aria-selected=true]")?.scrollIntoView({ block: "nearest" });
  }, [current]);

  function open(r: Result<Changeset>) {
    dialog.current?.close();
    if (r.kind === "service") navigate(link("/services", { svc: r.key }));
    else if (r.kind === "page") navigate(link(pages.find((p) => p.label === r.key)!.to));
    else navigate(link("/", { change: r.key }));
  }

  function onKeyDown(e: React.KeyboardEvent) {
    const move = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (move && results.length > 0) {
      e.preventDefault();
      setActive((current + move + results.length) % results.length);
    } else if (e.key === "Enter" && results[current]) {
      e.preventDefault();
      open(results[current]);
    }
  }

  return (
    <dialog
      ref={dialog}
      onClose={onClose}
      onClick={(e) => e.target === dialog.current && dialog.current.close()}
      aria-label="Search"
      className="mx-auto mt-[12vh] w-[min(38rem,calc(100vw-2rem))] rounded-[18px] bg-raised p-0 text-foreground shadow-float backdrop:bg-black/35 max-sm:mt-4"
    >
      <div className="relative border-b border-border">
        <Search className="pointer-events-none absolute top-1/2 left-4.5 size-4.5 -translate-y-1/2 text-muted-foreground" />
        <input
          autoFocus
          role="combobox"
          aria-expanded
          aria-controls="find-results"
          aria-activedescendant={results.length > 0 ? `find-${current}` : undefined}
          aria-label="Search services, changes and pages, or paste a commit"
          placeholder="Service, change, page or commit"
          autoComplete="off"
          spellCheck={false}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
          onKeyDown={onKeyDown}
          className="w-full bg-transparent py-4 pr-4 pl-12 text-base outline-none"
        />
      </div>
      <ul id="find-results" role="listbox" aria-label="Results" className="max-h-[min(26rem,60vh)] overflow-auto p-2">
        {results.map((r, i) => (
          <li
            key={`${r.kind}-${r.key}`}
            id={`find-${i}`}
            role="option"
            aria-selected={i === current}
            onClick={() => open(r)}
            onPointerMove={() => i !== current && setActive(i)}
            className="flex cursor-pointer items-baseline gap-3 rounded-lg px-3 py-2 aria-selected:bg-band-strong"
          >
            <span className="w-14 shrink-0 text-[13px] text-muted-foreground">{KIND[r.kind]}</span>
            {r.kind === "change" ? (
              <>
                <span className="min-w-0 flex-1 truncate">
                  <span className="font-semibold">{r.change.services.join(", ") || shortSha(r.key)}</span>{" "}
                  <span className="text-muted-foreground">
                    {shortSha(r.key)} {r.change.title}
                  </span>
                </span>
                <span className="shrink-0 text-[13px] text-muted-foreground">{relativeTime(r.change.last_ts)}</span>
              </>
            ) : (
              <span className="min-w-0 truncate font-semibold">{r.key}</span>
            )}
          </li>
        ))}
      </ul>
      {results.length === 0 && (
        <p role="status" className="px-5 pb-5 text-muted-foreground">
          {facets.isLoading || recent.isLoading
            ? "Loading…"
            : `Nothing matches “${query.trim()}”. Paste a commit sha or an image tag to trace it.`}
        </p>
      )}
    </dialog>
  );
}
