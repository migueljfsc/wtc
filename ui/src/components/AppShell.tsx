import { Link, NavLink, Outlet, useLocation } from "react-router-dom";
import { LogOut, Menu as MenuIcon, Moon, Settings, SlidersHorizontal, Sun } from "lucide-react";
import { Logo } from "@/components/Logo";
import { Menu } from "@/components/Menu";
import { ScopeBar } from "@/components/ScopeBar";
import { useTheme } from "@/components/ThemeProvider";
import { useAuth } from "@/auth/AuthProvider";
import { useLiveUpdates } from "@/lib/useLiveUpdates";
import { useScopedLink } from "@/lib/useScopedLink";
import { cn } from "@/lib/utils";

const NAV = [
  { to: "/", label: "Dashboard" },
  { to: "/changes", label: "Changes" },
  { to: "/timeline", label: "Timeline" },
  { to: "/where", label: "Where" },
  { to: "/diff", label: "Diff" },
  { to: "/services", label: "Services" },
];

// Pages the shared filters don't apply to.
const NO_SCOPE = ["/where", "/configuration", "/settings"];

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
  const link = useScopedLink();
  const dark = resolvedTheme === "dark";

  return (
    <div className="flex min-h-screen flex-col">
      <header className="flex items-center gap-2 px-4 py-3 sm:px-6 lg:gap-7">
        <Link to={link("/")} aria-label="wtc dashboard" className="rounded-lg">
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
            <button type="button" onClick={logout} className={menuItem}>
              <LogOut /> Log out
            </button>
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
      {!NO_SCOPE.some((p) => pathname.startsWith(p)) && <ScopeBar />}
      <main className="flex-1 px-4 pt-4 pb-12 sm:px-6">
        <Outlet />
      </main>
    </div>
  );
}
