-- 0003 (mysql): when the Kustomizations of Flux last reported, as in sqlite's 0014.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE IF NOT EXISTS flux_reconcilers (
  cluster  VARCHAR(255) NOT NULL,
  object   VARCHAR(512) NOT NULL,
  every_ms BIGINT       NOT NULL,
  heard    VARCHAR(32)  NOT NULL,
  expected VARCHAR(32)  NOT NULL,
  PRIMARY KEY (cluster, object)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
