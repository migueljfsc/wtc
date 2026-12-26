-- 0008: every place a change reaches, for those that reach more than the env,
-- cluster, service and owner columns can say: one pull request often changes several
-- environments. A JSON array of [env, cluster, service, owner]; NULL for all others.
-- Append-only migration — never edit after it has been applied.
ALTER TABLE events ADD COLUMN places TEXT;

CREATE INDEX idx_events_places_ts ON events(ts, kind) WHERE places IS NOT NULL;
