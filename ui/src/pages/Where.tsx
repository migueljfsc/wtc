import { useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Search } from "lucide-react";
import { useWhere } from "@/lib/queries";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";
import { WherePipeline } from "@/components/where/WherePipeline";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";

export function Where() {
  // The ref lives in the URL (?ref=) so Diff cells can deep-link here.
  const [params, setParams] = useSearchParams();
  const ref = params.get("ref");
  const [input, setInput] = useState(ref ?? "");
  // Resync the box when the URL ref changes under us (Diff deep-links here).
  // Adjusting during render rather than in an effect avoids a cascading pass.
  const [lastRef, setLastRef] = useState(ref);
  if (ref !== lastRef) {
    setLastRef(ref);
    setInput(ref ?? "");
  }

  const where = useWhere(ref);

  function submit(e: React.FormEvent) {
    e.preventDefault();
    const v = input.trim();
    setParams((prev) => {
      const next = new URLSearchParams(prev);
      if (v) next.set("ref", v);
      else next.delete("ref");
      return next;
    });
  }

  return (
    <div className="max-w-5xl">
      <PageHead title="Where is this commit?">
        <HeatKey />
      </PageHead>

      <form onSubmit={submit} className="mb-6 flex gap-2">
        <div className="relative flex-1">
          <Search className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            className="pl-9"
            aria-label="Commit, image tag or artifact"
            placeholder="Commit sha, image tag or artifact"
            value={input}
            onChange={(e) => setInput(e.target.value)}
          />
        </div>
        <Button type="submit" disabled={!input.trim()}>
          Trace
        </Button>
      </form>

      {!ref && <Notice>Enter a commit to see when it was built, merged and deployed to each environment.</Notice>}
      {where.isLoading && <Notice>Tracing {ref}…</Notice>}
      {where.error && (
        <Notice tone="failed">
          wtc couldn’t trace “{ref}”. Check it for typos, use at least 7 characters of the sha, or copy it from an event in
          the timeline.
        </Notice>
      )}
      {where.data && <WherePipeline report={where.data} />}
    </div>
  );
}
