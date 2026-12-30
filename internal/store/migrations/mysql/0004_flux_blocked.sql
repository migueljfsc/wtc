-- 0004 (mysql): the Flux objects that wait until others are ready, as in sqlite's 0015.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE IF NOT EXISTS flux_blocked (
  cluster VARCHAR(255) NOT NULL,
  object  VARCHAR(512) NOT NULL,
  reason  TEXT         NOT NULL,
  since   VARCHAR(32)  NOT NULL,
  heard   VARCHAR(32)  NOT NULL,
  env     VARCHAR(512) NOT NULL,
  service VARCHAR(512) NOT NULL,
  owner   VARCHAR(512) NOT NULL,
  PRIMARY KEY (cluster, object)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
