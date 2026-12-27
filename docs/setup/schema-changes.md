# Schema changes of databases

A migration that locks a table or drops a column breaks things like a deploy does. Put
`wtc wrap` in front of the command that runs your migrations, and they are in the log:

```bash
wtc wrap --env prod --service orders -- flyway migrate
```

```
TIME              ENV   KIND           STATUS     SERVICE  TITLE
2026-07-14 09:12  prod  schema_change  succeeded  orders   flyway migrate: 41 - add status, 42 - index status
```

The event is there from the start, so a migration that hangs on a lock shows up as
`started`. The names of the migrations are in `wtc show` and the portal, and `wtc blast`
and notifications about an alert take schema changes into account like deploys.

- **Nothing to do, nothing in the log.** Many setups run migrations with every deploy, and
  most of these runs change nothing. They become a `reconcile`, which every list leaves out
  unless you ask for it: `wtc log --kind reconcile`.
- **A failed run** says which migration failed, if the tool does. It doesn't list the ones
  before it, because some tools undo these as well. The error itself stays in the output of
  the command, as it can hold data.
- **Neither the arguments nor the output are stored**, only the command (`goose up`) and the
  names of the migrations. Many tools take the password as an argument.

Before they run, `wtc pending` marks the pull requests that
[bring a migration](pending.md#database-migrations).

## Tools that wtc knows

| tool | commands |
|---|---|
| Flyway | `flyway migrate`, `undo`; `mvn flyway:migrate`, `gradle -i flywayMigrate` |
| Liquibase | `liquibase update…`, `rollback…`; `mvn liquibase:update` |
| golang-migrate | `migrate up`, `down`, `goto`, `drop` |
| goose | `goose up…`, `down…`, `redo`, `reset` |
| dbmate | `dbmate up`, `migrate`, `rollback` |
| Atlas | `atlas migrate apply`, `migrate down`, `schema apply` |
| Alembic | `alembic upgrade`, `downgrade` |
| Django | `manage.py migrate` |
| Rails | `rails db:migrate…`, `db:rollback`, `db:prepare`, also with `rake` |
| Laravel | `php artisan migrate…` |
| Prisma | `prisma migrate deploy`, `db push` |
| Knex, Sequelize, TypeORM | `migrate:latest`, `db:migrate`, `migration:run` and their opposites |
| sqlx | `sqlx migrate run`, `revert` |
| Entity Framework | `dotnet ef database update` |

They may stand behind another program, as in `npx prisma migrate deploy`,
`bundle exec rails db:migrate` or `docker run flyway/flyway migrate`. A dry run is no change.
`atlas schema apply` is only read with `--auto-approve`, since it asks otherwise. Gradle
only shows what Flyway says with `-i`; without it, every run is in the log, and none names
its migrations.

For everything else, say what it is. wtc can't tell then whether there was anything to do:

```bash
wtc wrap --env prod --service orders --kind schema_change --title "0042 add index" -- ./migrate.sh
```

This includes a tool inside of a shell command, such as `sh -c "flyway migrate && …"`.
Without `--title`, the title is the command line. wtc removes the passwords that it
recognizes, but it can't know all of them.

## In CI

Set `WTC_SERVER` and `WTC_API_TOKEN` for the job. If wtc doesn't answer, the migrations
run nevertheless.

## In Kubernetes

The program has to be in the image that runs the migrations. It is a single file:

```dockerfile
FROM flyway/flyway:11
COPY --from=ghcr.io/migueljfsc/wtc:latest /wtc /usr/local/bin/wtc
COPY sql /flyway/sql
```

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: orders-migrations
spec:
  backoffLimit: 1
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: migrate
          image: registry.example.com/orders-migrations:1.4.2
          command: [wtc, wrap, --env, prod, --service, orders, --, flyway, migrate]
          env:
            - name: WTC_SERVER
              value: http://wtc.wtc.svc:8484
            - name: WTC_API_TOKEN
              valueFrom: {secretKeyRef: {name: wtc-client, key: token}}
```

Kubernetes runs a failed migration again until it works. As long as it fails at the same
place, that is one entry, with the time of the first try:

```
TIME              ENV   KIND           STATUS  SERVICE  TITLE
2026-07-14 09:12  prod  schema_change  failed  orders   flyway migrate: 43 - drop column, 7 times
```

`wtc show` says when the last try was, and notifications go out for the first one only.
A try that begins more than 15 minutes after the last one is an entry of its own, and so
is the one that works in the end. If one service runs the same command for several
databases, give each its own `--service`; otherwise their failures are counted together.

## Migrations that the application runs itself

At its start, for example. Let it report them, once it has applied any:

```bash
curl -H "Authorization: Bearer $WTC_API_TOKEN" "$WTC_SERVER/ingest/generic" -d '{
  "kind": "schema_change", "status": "succeeded", "env": "prod", "service": "orders",
  "title": "0042_add_status", "dedup_key": "orders:prod:0042_add_status"}'
```

With a `dedup_key` of its own, a migration is there once, even if several replicas report it.
