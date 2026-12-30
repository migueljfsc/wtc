import { useState } from "react";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { PageHead } from "@/components/Page";
import { Button } from "@/components/ui/button";
import { useTheme } from "@/components/ThemeProvider";
import { useAuth } from "@/auth/AuthProvider";
import { useVersion } from "@/lib/queries";
import { isDemo } from "@/lib/config";
import { deleteFilter, loadSavedFilters } from "@/lib/savedFilters";

/** One label/value line, matching the Configuration tab's row style. */
function KV({ k, v, mono = true }: { k: string; v: string; mono?: boolean }) {
  return (
    <div className="flex items-baseline gap-3 text-[13px]">
      <span className="w-32 shrink-0 text-muted-foreground">{k}</span>
      <span className={mono ? "break-all" : ""}>{v}</span>
    </div>
  );
}

function About() {
  const version = useVersion();

  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-base">About</CardTitle>
      </CardHeader>
      <CardContent className="space-y-1.5">
        <KV k="Version" v={version.data?.version ?? (version.error ? "The server doesn’t answer" : "…")} mono={!!version.data} />
        <div className="flex items-baseline gap-3 text-[13px]">
          <span className="w-32 shrink-0 text-muted-foreground">Project</span>
          <a
            className="text-primary underline-offset-4 hover:underline"
            href="https://github.com/migueljfsc/wtc"
            target="_blank"
            rel="noreferrer"
          >
            github.com/migueljfsc/wtc
          </a>
        </div>
      </CardContent>
    </Card>
  );
}

const THEMES = ["light", "system", "dark"] as const;

function Appearance() {
  const { theme, setTheme } = useTheme();
  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-base">Appearance</CardTitle>
      </CardHeader>
      <CardContent>
        <div className="flex gap-2">
          {THEMES.map((t) => (
            <Button
              key={t}
              size="sm"
              variant={theme === t ? "default" : "secondary"}
              onClick={() => setTheme(t)}
            >
              <span className="capitalize">{t}</span>
            </Button>
          ))}
        </div>
        <p className="mt-3 text-[13px] text-muted-foreground">
          Saved in this browser. System follows your computer’s setting.
        </p>
      </CardContent>
    </Card>
  );
}

function SessionData() {
  const { logout } = useAuth();
  const [filters, setFilters] = useState(() => loadSavedFilters());

  function clearFilters() {
    for (const f of filters) deleteFilter(f.name);
    setFilters([]);
  }

  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-base">This browser</CardTitle>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="flex items-center justify-between gap-2">
          <p className="text-[13px] text-muted-foreground">
            {filters.length === 0
              ? "No saved timeline filters."
              : `${filters.length} saved timeline ${filters.length === 1 ? "filter" : "filters"}.`}
          </p>
          <Button size="sm" variant="secondary" onClick={clearFilters} disabled={filters.length === 0}>
            Delete filters
          </Button>
        </div>
        {!isDemo && (
          <div className="flex items-center justify-between gap-2">
            <p className="text-[13px] text-muted-foreground">
              Logging out removes the API token from this browser.
            </p>
            <Button size="sm" variant="secondary" onClick={logout}>
              Log out
            </Button>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export function Settings() {
  return (
    <div className="max-w-5xl">
      <PageHead title="Settings" note="Your preferences in this browser. The server’s own setup is under Configuration." />

      <div className="grid gap-1.5 lg:grid-cols-3">
        <About />
        <Appearance />
        <SessionData />
      </div>
    </div>
  );
}
