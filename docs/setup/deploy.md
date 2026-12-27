# Deploying wtc

One binary; the ledger is an embedded SQLite file by default, or an external
Postgres, MySQL or MariaDB for a stateless pod ([databases.md](databases.md)). Never scale
horizontally — single writer, per-pod pollers.
Images: `ghcr.io/migueljfsc/wtc` and `ghcr.io/migueljfsc/wtc-ui`, one tag per release
plus `latest` and `sha-<sha7>`.

## Kubernetes (Helm — the primary packaging)

The chart is installed from a clone of this repo. For the whole path with sources and
rules, follow [onboarding.md](onboarding.md).

```bash
git clone https://github.com/migueljfsc/wtc.git && cd wtc
kubectl create namespace wtc
# ONE operator-managed secret for everything — API tokens, source credentials,
# and (with a database server) DB auth. Opinionated key names; the full
# list is documented in values.yaml.
kubectl -n wtc create secret generic wtc-secrets \
  --from-literal=WTC_API_TOKEN=<random> \
  --from-literal=WTC_GH_API_TOKEN=<github PAT> \
  --from-literal=WTC_FLUX_HMAC_KEY=<shared key>
  # database server: add WTC_PG_PASSWORD (bundled postgres) or WTC_STORAGE_DSN (external)

helm install wtc ./deploy/helm/wtc -n wtc \
  --set existingSecret=wtc-secrets \
  --values my-values.yaml
```

Put the real `config:` (rules, sources, tag_patterns — SPEC §2) in
`my-values.yaml`. **Only reference `${VAR}`s the secret actually provides**:
an unset variable is a fatal startup error by design.

The chart pins `replicas: 1` + `Recreate` + a ReadWriteOnce PVC — that's the
SQLite contract, not a limitation to tune away. With
`storage.backend` set to `postgres` or `mysql` the pod goes stateless instead: no PVC,
RollingUpdate upgrades, ledger on a database server — see
[databases.md](databases.md).

**Upgrade:** `git pull`, then `helm upgrade` with the same values. The chart installs
the releases of wtc and the portal it belongs to; set `image.tag` and `ui.image.tag` to
choose others. An upgrade also restarts wtc when a Secret it reads has changed, except
from Argo CD or `helm template`, which can't look it up: run
`kubectl -n wtc rollout restart deploy/wtc` there.

In-cluster URLs: Flux Provider → `http://wtc.wtc:8484/ingest/flux`;
CLI from your machine: `kubectl port-forward -n wtc svc/wtc 8484:8484`; portal without an ingress:
`kubectl port-forward -n wtc svc/wtc-ui 8080:80`.

## VM / local (docker compose)

```bash
cd deploy/compose
cp wtc.example.yaml wtc.yaml   # edit: rules, sources
WTC_API_TOKEN=<random> docker compose up -d
```

The SQLite file lives in the `wtc-data` volume; `docker compose down` keeps
it, `down -v` deletes it. For a postgres-backed compose stack add the
`docker-compose.postgres.yaml` overlay — see [databases.md](databases.md).
