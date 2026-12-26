-- 0012: the commit that the latest one of a Flux HelmRelease replaced, and when that one was
-- applied. An upgrade that began before the latest commit came is about this one.
-- Append-only migration — never edit after it has been applied.
ALTER TABLE flux_releases ADD COLUMN prior_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE flux_releases ADD COLUMN prior_at TEXT NOT NULL DEFAULT '0001-01-01T00:00:00.000Z';
