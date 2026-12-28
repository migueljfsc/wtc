-- 0002 (mysql): what the ledger knows about itself, as in sqlite's 0013.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE IF NOT EXISTS ledger_state (
  name  VARCHAR(255) NOT NULL PRIMARY KEY,
  value LONGTEXT     NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
