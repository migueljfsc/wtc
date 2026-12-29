import { lazy, Suspense } from "react";
import { BrowserRouter, Navigate, Route, Routes, useLocation } from "react-router-dom";
import { useAuth } from "@/auth/AuthProvider";
import { AppShell } from "@/components/AppShell";
import { oldLink } from "@/lib/scopeParams";
import { LoginPage } from "@/auth/LoginPage";

// Route-level code splitting: each page is its own chunk, so heavy deps
// (Recharts in Insights) don't weigh down first load or the other views.
const Board = lazy(() => import("@/pages/Board").then((m) => ({ default: m.Board })));
const Insights = lazy(() => import("@/pages/Insights").then((m) => ({ default: m.Insights })));
const Timeline = lazy(() => import("@/pages/Timeline").then((m) => ({ default: m.Timeline })));
const Diff = lazy(() => import("@/pages/Diff").then((m) => ({ default: m.Diff })));
const Handoff = lazy(() => import("@/pages/Handoff").then((m) => ({ default: m.Handoff })));
const Services = lazy(() => import("@/pages/Services").then((m) => ({ default: m.Services })));
const Configuration = lazy(() => import("@/pages/Configuration").then((m) => ({ default: m.Configuration })));
const Settings = lazy(() => import("@/pages/Settings").then((m) => ({ default: m.Settings })));

function PageFallback() {
  return <p className="text-muted-foreground">Loading…</p>;
}

/** Changes and Where are part of the board now; their links keep working. */
function ToBoard() {
  return <Navigate to={oldLink(useLocation().search)} replace />;
}

export function App() {
  const { isAuthenticated } = useAuth();

  if (!isAuthenticated) {
    return <LoginPage />;
  }

  return (
    <BrowserRouter>
      <Routes>
        <Route element={<AppShell />}>
          <Route
            index
            element={
              <Suspense fallback={<PageFallback />}>
                <Board />
              </Suspense>
            }
          />
          <Route path="timeline" element={<Suspense fallback={<PageFallback />}><Timeline /></Suspense>} />
          <Route path="insights" element={<Suspense fallback={<PageFallback />}><Insights /></Suspense>} />
          <Route path="changes" element={<ToBoard />} />
          <Route path="where" element={<ToBoard />} />
          <Route path="diff" element={<Suspense fallback={<PageFallback />}><Diff /></Suspense>} />
          <Route path="handoff" element={<Suspense fallback={<PageFallback />}><Handoff /></Suspense>} />
          <Route path="services" element={<Suspense fallback={<PageFallback />}><Services /></Suspense>} />
          <Route path="configuration" element={<Suspense fallback={<PageFallback />}><Configuration /></Suspense>} />
          <Route path="settings" element={<Suspense fallback={<PageFallback />}><Settings /></Suspense>} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  );
}
