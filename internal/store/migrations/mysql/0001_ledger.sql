-- 0001 (mysql): the tables that the other databases got in steps. Timestamps are text
-- there, too (RFC3339 UTC, fixed ms precision), so that every query is the same.
-- MySQL commits after each CREATE. A migration that stopped halfway runs again from the
-- top, so its statements must not mind that they ran before.
-- Names are as long as fits an index together with a timestamp, and keys as an index can be.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE IF NOT EXISTS events (
  id          VARCHAR(64)  NOT NULL PRIMARY KEY, -- ULID
  ts          VARCHAR(32)  NOT NULL,
  ingested_at VARCHAR(32)  NOT NULL,
  source      VARCHAR(512) NOT NULL,
  kind        VARCHAR(32)  NOT NULL,
  status      VARCHAR(32)  NOT NULL,
  env         VARCHAR(512) NOT NULL,
  cluster     VARCHAR(512) NOT NULL,
  namespace   VARCHAR(512) NOT NULL,
  service     VARCHAR(512) NOT NULL,
  repo        VARCHAR(512) NOT NULL,
  owner       VARCHAR(512) NOT NULL,
  actor       VARCHAR(512) NOT NULL,
  ref         VARCHAR(512) NOT NULL,
  artifact    MEDIUMTEXT   NOT NULL,
  title       MEDIUMTEXT   NOT NULL,
  url         MEDIUMTEXT   NOT NULL,
  duration_ms BIGINT,
  dedup_key   VARCHAR(768) NOT NULL,
  payload     LONGTEXT,
  facts       LONGTEXT,
  places      LONGTEXT,
  -- There is no index on some rows only, so the few that have places get a mark.
  placed      TINYINT GENERATED ALWAYS AS (places IS NOT NULL) STORED,
  UNIQUE KEY idx_events_dedup_key (dedup_key),
  KEY idx_events_ts         (ts),
  KEY idx_events_env_ts     (env, ts),
  KEY idx_events_service_ts (service, ts),
  KEY idx_events_ref        (ref),
  KEY idx_events_kind_ts    (kind, ts),
  KEY idx_events_repo_ts    (repo, ts),
  KEY idx_events_owner_ts   (owner, ts),
  KEY idx_events_places_ts  (placed, ts)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS github_poll_state (
  repo       VARCHAR(512) NOT NULL,
  resource   VARCHAR(64)  NOT NULL,
  watermark  VARCHAR(32)  NOT NULL,
  updated_at VARCHAR(32)  NOT NULL,
  PRIMARY KEY (repo, resource)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS config_overrides (
  "key"      VARCHAR(255) NOT NULL PRIMARY KEY,
  value      LONGTEXT     NOT NULL,
  updated_at VARCHAR(32)  NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS flux_releases (
  cluster       VARCHAR(255) NOT NULL,
  namespace     VARCHAR(255) NOT NULL,
  name          VARCHAR(255) NOT NULL,
  kustomization VARCHAR(512) NOT NULL,
  applied       VARCHAR(512) NOT NULL,
  value_ref     VARCHAR(512) NOT NULL,
  applied_at    VARCHAR(32)  NOT NULL,
  prior_ref     VARCHAR(512) NOT NULL,
  prior_at      VARCHAR(32)  NOT NULL,
  waiting       INTEGER      NOT NULL,
  chart         VARCHAR(512) NOT NULL,
  last_ref      VARCHAR(512) NOT NULL,
  running_ref   VARCHAR(512) NOT NULL,
  early_id      VARCHAR(64)  NOT NULL,
  early_at      VARCHAR(32)  NOT NULL,
  early_failed  INTEGER      NOT NULL,
  PRIMARY KEY (cluster, namespace, name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
