-- 0009: which commit a Flux HelmRelease is at. Its own events name only the chart's
-- version; the commit comes from the Kustomization that applies the release.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE flux_releases (
  cluster       TEXT NOT NULL,
  namespace     TEXT NOT NULL,
  name          TEXT NOT NULL,
  kustomization TEXT NOT NULL,             -- namespace/name; '' = unknown
  applied       TEXT NOT NULL,             -- last commit that changed the HelmRelease
  value_ref     TEXT NOT NULL,             -- a later one that may have changed its values
  applied_at    TEXT NOT NULL,             -- RFC3339 UTC, of the later of both
  waiting       INTEGER NOT NULL,          -- commits since the last install or upgrade
  last_ref      TEXT NOT NULL,             -- commit of the last install or upgrade
  running_ref   TEXT NOT NULL,             -- of the last one that worked
  early_id      TEXT NOT NULL,             -- event that may have overtaken its commit's
  early_at      TEXT NOT NULL,
  early_failed  INTEGER NOT NULL,          -- 0 | 1
  PRIMARY KEY (cluster, namespace, name)
);
