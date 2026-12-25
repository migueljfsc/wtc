-- 0007 (postgres): find the latest event about one object by the beginning of its
-- dedup key. The UNIQUE index can't serve that in a database whose collation isn't
-- "C". SQLite compares bytes anyway, so it needs none of this.
-- Append-only migration — never edit after it has been applied.
CREATE INDEX idx_events_dedup_key_c ON events(dedup_key COLLATE "C");
