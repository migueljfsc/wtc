# wtc wrap — record manual and CI-driven changes

Wrap any command to record its lifecycle: a `started` event before, a
`succeeded`/`failed` upsert onto the same row after, with duration and exit
code. Stdio is inherited and the exit code passes through — wrap is
transparent to scripts and CI. **A dead wtc server prints a warning and the
command still runs**; wtc never blocks operations.

```bash
# feature-branch helm install (service/namespace/chart/tag sniffed)
wtc wrap --env pr-123 -- helm upgrade pr-123 ./chart -n pr-123 --set image.tag=sha-abc1234

# and its end
wtc wrap --env pr-123 -- helm uninstall pr-123 -n pr-123

# terraform in CI (kind=infra_change; changes counted, plans never stored)
wtc wrap --env prod -- terraform apply -auto-approve

# database migrations (kind=schema_change; runs with nothing to do stay out of the log)
wtc wrap --env prod --service orders -- flyway migrate

# anything else lands as source=generic kind=manual
wtc wrap --env prod --title "manual db failover" -- ./scripts/failover.sh
```

Client config comes from `WTC_SERVER` and `WTC_API_TOKEN` — in CI, set both
as secrets/vars on the job.

## What the sniffers infer

| command | kind | service | namespace | artifact | extras |
|---|---|---|---|---|---|
| `helm upgrade\|install <release> <chart>` | deploy | release | `-n`/`--namespace` | chart | `--set image.tag=` → payload + artifacts |
| `helm uninstall <release>` | removal | release | `-n`/`--namespace` | — | the service no longer counts as running |
| `terraform\|tofu apply\|destroy` | infra_change | — | — | — | `(+a ~c -d)` in the title: resources added, changed and destroyed |
| `flyway migrate`, `goose up` and [others](schema-changes.md) | schema_change | — | — | — | names of the migrations; the arguments aren't stored |
| anything else | manual | — | — | — | — |

An apply that changed no resource, or that somebody cancelled, stays out of the log like a
migration with nothing to do: it is a `reconcile`, which `wtc log --kind reconcile` lists.
New values of outputs alone count as no change. When an apply fails halfway, the numbers
are those of the resources that were done by then.

`--service`, `--env`, `--kind`, `--title` override anything sniffed. Titles and
payloads pass the server-side redaction deny-list, so a `--set password=...`
in the command line is scrubbed before storage.
