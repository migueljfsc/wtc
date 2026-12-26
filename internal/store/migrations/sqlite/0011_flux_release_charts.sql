-- 0011: the commit of the chart that a Flux HelmRelease was last installed or upgraded
-- with, if it comes from git (reconcileStrategy: Revision). '' = unknown, or from elsewhere.
-- Append-only migration — never edit after it has been applied.
ALTER TABLE flux_releases ADD COLUMN chart TEXT NOT NULL DEFAULT '';
