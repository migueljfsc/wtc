-- 0016 (postgres): the git tags of the repos. The version of an image, such as 1.4.2, often is the name
-- of one, and leads to its commit that way.
-- Append-only migration — never edit after it has been applied.
CREATE TABLE git_tags (
  repo       TEXT NOT NULL,
  name       TEXT NOT NULL,
  commit_sha TEXT NOT NULL,
  source     TEXT NOT NULL,  -- github, gitlab
  PRIMARY KEY (repo, name)
);
