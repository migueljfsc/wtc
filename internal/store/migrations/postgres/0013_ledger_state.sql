-- 0013 (postgres): what the ledger knows about itself. complete_since is the moment before which
-- retention has deleted events, but for those that say how things still are.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE ledger_state (
  name  TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
