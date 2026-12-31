# Deploying wtc

One binary; the ledger is an embedded SQLite file by default, or an external
Postgres, MySQL or MariaDB for a stateless pod ([databases.md](databases.md)). Never scale
horizontally — single writer, per-pod pollers.
The [portal](portal.md) is in it, too. Image: `ghcr.io/migueljfsc/wtc`, one tag per release
plus `latest` and `sha-<sha7>`.

## Kubernetes (Helm — the primary packaging)

The chart is in the registry next to the image, with the same version as wtc. For the
whole path with sources and rules, follow [onboarding.md](onboarding.md).

```bash
kubectl create namespace wtc
# ONE operator-managed secret for everything — API tokens, source credentials,
# and (with a database server) DB auth. Opinionated key names; the full
# list is documented in values.yaml.
kubectl -n wtc create secret generic wtc-secrets \
  --from-literal=WTC_API_TOKEN=<random> \
  --from-literal=WTC_GH_API_TOKEN=<github PAT> \
  --from-literal=WTC_FLUX_HMAC_KEY=<shared key>
  # database server: add WTC_PG_PASSWORD (bundled postgres) or WTC_STORAGE_DSN (external)

helm install wtc oci://ghcr.io/migueljfsc/charts/wtc -n wtc \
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

**Upgrade:** `helm upgrade` with the same values. It takes the newest version; add
`--version X.Y.Z` for another. The chart installs the release of wtc it belongs to. An
upgrade also restarts wtc when a Secret it reads has changed, except from Argo CD or
`helm template`, which can't look it up: run `kubectl -n wtc rollout restart deploy/wtc`
there.

`helm show values oci://ghcr.io/migueljfsc/charts/wtc` lists what you can set.

### With Flux

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata:
  name: wtc
  namespace: wtc
spec:
  type: oci
  interval: 1h
  url: oci://ghcr.io/migueljfsc/charts
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: wtc
  namespace: wtc
spec:
  interval: 1h
  chart:
    spec:
      chart: wtc
      version: "*"        # or a version, to upgrade by hand
      sourceRef:
        kind: HelmRepository
        name: wtc
  values:
    existingSecret: wtc-secrets
    config: {}            # as in my-values.yaml
```

Flux upgrades wtc when a new version is out.

In-cluster URLs: Flux Provider → `http://wtc.wtc:8484/ingest/flux`;
CLI from your machine, and the portal without an ingress:
`kubectl port-forward -n wtc svc/wtc 8484:8484`.

## VM / local (docker compose)

```bash
cd deploy/compose
cp wtc.example.yaml wtc.yaml   # edit: rules, sources
WTC_API_TOKEN=<random> docker compose up -d
```

The SQLite file lives in the `wtc-data` volume; `docker compose down` keeps
it, `down -v` deletes it. For a postgres-backed compose stack add the
`docker-compose.postgres.yaml` overlay — see [databases.md](databases.md).
