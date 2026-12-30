-- 0015 (postgres): the Flux objects that wait until others are ready. They say so every few minutes, and
-- each time takes the place of the one before.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE flux_blocked (
  cluster TEXT NOT NULL,
  object  TEXT NOT NULL,  -- <kind>/<namespace>/<name>
  reason  TEXT NOT NULL,  -- which one it waits for, if it says so
  since   TEXT NOT NULL,  -- RFC3339 UTC, the first time
  heard   TEXT NOT NULL,  -- and the last time that it said that it waits
  env     TEXT NOT NULL,
  service TEXT NOT NULL,
  owner   TEXT NOT NULL,
  PRIMARY KEY (cluster, object)
);
