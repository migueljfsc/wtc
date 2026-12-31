# Ledger on a database server (Postgres, MySQL, MariaDB)

SQLite is the default and stays the single-binary story. Opt into a database
server when you want the wtc pod **stateless**: no PVC, RollingUpdate upgrades,
instant reschedule on node loss, and your standard database backup/HA story
(RDS, CloudNativePG, …). The driver is operational posture, not scale —
SQLite handles wtc's volumes for years.

| Database | `storage.backend` | Versions |
|---|---|---|
| PostgreSQL | `postgres` | 14 and newer |
| MySQL | `mysql` | 8.0 and newer |
| MariaDB | `mysql` | 10.6 and newer |

Still **one replica**: pollers, suppression windows, and the digest are
per-pod. Idempotent ingest makes an accidental second replica safe but
wasteful — it is not a supported topology.

## Config

```yaml
storage:
  backend: postgres          # or mysql; default: sqlite (server.db stays the file path)
  dsn: ${WTC_STORAGE_DSN}    # carries credentials — inject via env/secret
```

Or pure env (no config change): `WTC_STORAGE_BACKEND` and `WTC_STORAGE_DSN`. The
address is one of

```
postgres://user:password@host:5432/wtc?sslmode=verify-full
mysql://user:password@host:3306/wtc?tls=true
```

A backend without an address, or with that of another kind of database, is a startup
error — fail fast, never a silently-wrong ledger. wtc creates its tables at the start
and changes them when a new version needs it, so its user needs all rights on the
database `wtc`, and none on others.

### MySQL and MariaDB

```sql
CREATE DATABASE wtc;
CREATE USER 'wtc'@'%' IDENTIFIED BY '<random>';
GRANT ALL ON wtc.* TO 'wtc'@'%';
```

- **Special characters in the password** have to be percent-encoded in an address that
  begins with `mysql://`. The other form takes them as they are:
  `wtc:${WTC_DB_PASSWORD}@tcp(host:3306)/wtc?tls=true`.
- **Encryption:** by default wtc encrypts the connection if the server can, but doesn't
  check who answers. `tls=true` insists on it and checks the certificate against the
  usual public CAs. RDS and private servers have another CA, see below. `tls=false`
  turns encryption off.
- **Memory:** `innodb_buffer_pool_size` should be about as large as the ledger, which
  `wtc doctor` shows. With the default of 128 MB and a ledger of 200 MB, reports take
  several times as long.
- The character set of the database doesn't matter. wtc sets its own for its tables.

### The CA of the database

`sslmode=verify-full` (Postgres) and `tls=true` (MySQL, MariaDB) only work if wtc trusts the
CA that signed the server's certificate. In the Helm chart, name a Secret or ConfigMap that
has it:

```bash
curl -O https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem   # for RDS
kubectl create configmap rds-ca --from-file=ca.crt=global-bundle.pem
```

```yaml
ca:
  configMap: rds-ca      # or secret: <name>, such as one of cert-manager
```

wtc still trusts the public CAs, too. The setting is for all connections, so it also
helps with a GitLab or GitHub Enterprise that has a private CA. Without the chart, set
`SSL_CERT_DIR` to a directory that has the file.

## Helm

Secrets follow the chart's single-`existingSecret` contract: one
operator-managed Secret with **opinionated keys** carries API tokens, source
credentials, and DB auth together (see `values.yaml` for the full key list).
A quick chart-managed path exists for the bundled postgres password.

**Bundled postgres pod** (single-node StatefulSet; there is none for MySQL or MariaDB). The chart renders wtc's
DSN into the ConfigMap referencing `${WTC_PG_PASSWORD}`; wtc's own config
loader expands it at startup (unset = fatal), so the password never appears in
the Deployment spec or ConfigMap. Password, one of:

```bash
# operator-managed (recommended): one Secret for everything
kubectl -n wtc create secret generic wtc-secrets \
  --from-literal=WTC_API_TOKEN=<random> \
  --from-literal=WTC_PG_PASSWORD=<random, URL-safe>
```

```yaml
storage: { backend: postgres }
postgresql: { enabled: true }
existingSecret: wtc-secrets
```

or the quick path — `postgresql.auth.password: <value>` and the chart manages
the Secret itself. Either way the wtc PVC is dropped and the Deployment
switches to RollingUpdate.

**Bring your own database** (managed/HA — recommended for production). Point
at CloudNativePG, RDS, or any other server from the table above. Two shapes:

```yaml
# a) URL in values, password from the secret (config ${VAR} expansion):
storage:
  backend: postgres            # or mysql, with mysql://...
  externalDatabase:
    url: postgres://wtc:${WTC_DB_PASSWORD}@your-db:5432/wtc
existingSecret: wtc-secrets    # provides WTC_DB_PASSWORD

# b) whole DSN out-of-band: no url, and the full DSN in the
#    secret as WTC_STORAGE_DSN — it reaches wtc as an env override.
storage:
  backend: postgres
existingSecret: wtc-secrets    # provides WTC_STORAGE_DSN
```

**Changing the password of the bundled postgres:** it only reads the password when its
volume is new, so change it in the database first, then in the Secret:

```bash
NEW=<random, URL-safe>
kubectl -n wtc exec wtc-postgresql-0 -- psql -U wtc -d wtc -c "ALTER ROLE wtc PASSWORD '$NEW'"
kubectl -n wtc patch secret wtc-secrets --type merge -p "{\"stringData\":{\"WTC_PG_PASSWORD\":\"$NEW\"}}"
helm upgrade wtc oci://ghcr.io/migueljfsc/charts/wtc -n wtc -f values.yaml   # restarts wtc
```

With `postgresql.auth.password` instead of the Secret, change that value in the last step.

## docker-compose

```bash
cd deploy/compose
WTC_PG_PASSWORD=change-me docker compose \
  -f docker-compose.yaml -f docker-compose.postgres.yaml up -d
```

The overlay adds a `postgres` service and flips wtc to it via `WTC_STORAGE_*`
env — `wtc.yaml` needs no storage section. For MySQL or MariaDB, set the same two
variables to your own server.

## Migrating an existing sqlite ledger

Poller backfill is bounded (≈24h), so switching backends without a copy would
lose history. One-shot, offline, idempotent:

```bash
# 1. stop `wtc serve`
wtc migrate --from ./wtc.db --to 'postgres://wtc:...@host:5432/wtc'   # or mysql://...
# 2. set storage.backend (+ dsn), start serve
```

Copies events, poller watermarks, and DB-backed config overrides; re-running
skips existing rows. With `--config` it defaults
`--from`/`--to` from `server.db`/`storage.dsn`. This is the one deliberate
exception to "the CLI never opens the DB file" — an offline admin operation on
a stopped ledger.

## Behavioral differences vs sqlite

- **Search** (`wtc log --query`, portal search): sqlite uses an FTS5 index, which finds
  words by how they begin. The servers find a term anywhere in a word, ignoring case —
  deliberately unindexed, the events table is small. On postgres, add `pg_trgm` yourself
  only if search ever measurably hurts.
- **Retention**: sqlite gives freed space back to the disk. The servers keep it for later
  events.
- **Backup**: `wtc backup` is for sqlite. See [backup.md](backup.md).
- **Size** (`wtc doctor`, `wtc_db_size_bytes`): MySQL updates its own figure once a day.
- Everything else — dedup/upsert semantics, queries, API, CLI output — is
  identical: CI runs the same tests on every database, with the oldest and the newest
  version of each server.
