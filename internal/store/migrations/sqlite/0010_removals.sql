-- 0010: what Flux uninstalled is a removal. It was stored as a deploy, so the service
-- still seemed to run. Append-only migration — never edit after it has been applied.
UPDATE events SET kind = 'removal'
WHERE source = 'flux' AND kind = 'deploy'
  AND (dedup_key LIKE 'flux:%:HelmRelease/%:UninstallSucceeded%' OR dedup_key LIKE 'flux:%:HelmRelease/%:UninstallFailed%');
