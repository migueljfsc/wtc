import { useEffect, useState } from "react";
import { Link, NavLink, Outlet, useLocation } from "react-router-dom";
import { LogOut, Menu as MenuIcon, Moon, Search, Settings, SlidersHorizontal, Sun } from "lucide-react";
import { FindDialog } from "@/components/FindDialog";
import { FirstSource } from "@/components/FirstSource";
import { Logo } from "@/components/Logo";
import { Menu } from "@/components/Menu";
import { ScopeBar } from "@/components/ScopeBar";
import { useTheme } from "@/components/ThemeProvider";
import { useAuth } from "@/auth/AuthProvider";
import { config } from "@/lib/config";
import { DEFAULT_PREVIEWS, setEnvOrder, setPreviewEnvs } from "@/lib/envOrder";
import { pageFilters } from "@/lib/pageFilters";
import { useConfig, useFacets } from "@/lib/queries";
import { useLiveUpdates } from "@/lib/useLiveUpdates";
import { useScopedLink } from "@/lib/useScopedLink";
import { cn } from "@/lib/utils";

const NAV = [
  { to: "/", label: "Board" },
  { to: "/timeline", label: "Timeline" },
  { to: "/diff", label: "Diff" },
  { to: "/handoff", label: "Handoff" },
  { to: "/services", label: "Services" },
  { to: "/insights", label: "Insights" },
];

const FINDABLE = [...NAV, { to: "/configuration", label: "Configuration" }, { to: "/settings", label: "Settings" }];
const SHORTCUT = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘K" : "Ctrl K";

const menuItem =
  "flex items-center gap-2.5 rounded-lg px-3 py-2 text-left font-medium text-muted-foreground transition-colors hover:bg-band-strong hover:text-foreground aria-[current=page]:bg-band-strong aria-[current=page]:text-foreground [&_svg]:size-4";

function LiveIndicator({ connected }: { connected: boolean }) {
  return (
    <span
      className="flex items-center gap-1.5 px-2 text-[13px] text-muted-foreground"
      title={connected ? "New events appear as they happen" : "Reconnecting to the server"}
    >
      <span className={cn("size-2 rounded-full", connected ? "bg-primary" : "border-2 border-wait")} />
      {connected ? "Live" : "Reconnecting"}
    </span>
  );
}

export function AppShell() {
  const { logout } = useAuth();
  const { resolvedTheme, setTheme } = useTheme();
  const connected = useLiveUpdates();
  const { pathname } = useLocation();
  // Pages sort envs with these, so they start over in the rare case that they
  // differ from the defaults the pages first rendered with.
  const cfg = useConfig().data;
  const previews = cfg?.preview_envs ?? DEFAULT_PREVIEWS;
  const envOrder = cfg?.env_order ?? []; // an older server sends none
  setPreviewEnvs(previews);
  setEnvOrder(envOrder);
  const link = useScopedLink();
  const page = pageFilters(pathname);
  // Nothing has ever arrived, so every page about changes would be empty.
  const fresh = useFacets().data?.sources.length === 0;
  const dark = resolvedTheme === "dark";

  const [finding, setFinding] = useState(false);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== "k" || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
      e.preventDefault();
      setFinding(true);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  return (
    <div className="flex min-h-screen flex-col">
      <header className="flex items-center gap-2 px-4 py-3 sm:px-6 lg:gap-7">
        <Link to={link("/")} aria-label="wtc board" className="rounded-lg">
          <Logo />
        </Link>
        <nav aria-label="Pages" className="hidden gap-1 min-[1000px]:flex">
          {NAV.map(({ to, label }) => (
            <NavLink
              key={to}
              to={link(to)}
              end={to === "/"}
              className="rounded-lg px-3 py-1.5 font-medium text-muted-foreground transition-colors hover:text-foreground aria-[current=page]:bg-band-strong aria-[current=page]:text-foreground"
            >
              {label}
            </NavLink>
          ))}
        </nav>
        <div className="ml-auto flex items-center gap-1">
          <button
            type="button"
            aria-label="Search, or trace a commit"
            aria-keyshortcuts="Meta+K Control+K"
            onClick={() => setFinding(true)}
            className="flex h-9 items-center gap-2 rounded-lg px-2.5 text-muted-foreground transition-colors hover:bg-band-strong hover:text-foreground min-[1150px]:mr-2 min-[1150px]:bg-band min-[1150px]:px-3"
          >
            <Search className="size-4.5" />
            <span className="hidden min-[1150px]:inline">Search, or trace a commit</span>
            <span className="hidden text-[13px] min-[1150px]:inline">{SHORTCUT}</span>
          </button>
          <LiveIndicator connected={connected} />
          <button
            type="button"
            aria-label={dark ? "Use light theme" : "Use dark theme"}
            title={dark ? "Use light theme" : "Use dark theme"}
            onClick={() => setTheme(dark ? "light" : "dark")}
            className="flex size-9 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-band hover:text-foreground [&_svg]:size-4.5"
          >
            {dark ? <Sun /> : <Moon />}
          </button>
          <Menu label="Settings menu" icon={<Settings />}>
            <NavLink to={link("/configuration")} className={menuItem}>
              <SlidersHorizontal /> Configuration
            </NavLink>
            <NavLink to={link("/settings")} className={menuItem}>
              <Settings /> Settings
            </NavLink>
            {!config.demo && (
              <button type="button" onClick={logout} className={menuItem}>
                <LogOut /> Log out
              </button>
            )}
          </Menu>
          <Menu label="Pages" icon={<MenuIcon />} className="min-[1000px]:hidden">
            {NAV.map(({ to, label }) => (
              <NavLink key={to} to={link(to)} end={to === "/"} className={menuItem}>
                {label}
              </NavLink>
            ))}
          </Menu>
        </div>
      </header>
      {page && !fresh && <ScopeBar page={page} />}
      <main className="flex-1 px-4 pt-4 pb-12 sm:px-6">
        {page && fresh ? <FirstSource /> : <Outlet key={[...previews, "", ...envOrder].join(" ")} />}
      </main>
      {finding && <FindDialog pages={FINDABLE} onClose={() => setFinding(false)} />}
    </div>
  );
}
