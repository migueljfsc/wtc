-- 0014 (postgres): the Kustomizations of Flux, which say after each run when the next one is due. One
-- that somebody suspends or deletes just stops, and Flux doesn't report that.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE flux_reconcilers (
  cluster  TEXT    NOT NULL,
  object   TEXT    NOT NULL,  -- Kustomization/<namespace>/<name>
  every_ms BIGINT  NOT NULL,  -- its interval
  heard    TEXT    NOT NULL,  -- RFC3339 UTC, when it last said anything
  expected TEXT    NOT NULL,  -- from when on its silence counts, which is later after an outage
  PRIMARY KEY (cluster, object)
);
