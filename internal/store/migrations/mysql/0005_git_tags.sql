-- 0005 (mysql): the git tags of the repos, as in sqlite's 0016.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE IF NOT EXISTS git_tags (
  repo       VARCHAR(255) NOT NULL,
  name       VARCHAR(255) NOT NULL,
  commit_sha VARCHAR(64)  NOT NULL,
  source     VARCHAR(64)  NOT NULL,
  PRIMARY KEY (repo, name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
