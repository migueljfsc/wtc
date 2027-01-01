# wtc wrap — record manual and CI-driven changes

Wrap any command to record its lifecycle: a `started` event before, a
`succeeded`/`failed` upsert onto the same row after, with duration and exit
code. Stdio is inherited and the exit code passes through — wrap is
transparent to scripts and CI. **A dead wtc server prints a warning and the
command still runs**; wtc never blocks operations.

```bash
# feature-branch helm install (service/namespace/chart/tag sniffed)
wtc wrap --env pr-123 -- helm upgrade pr-123 ./chart -n pr-123 --set image.tag=sha-abc1234

# going back to the version before
wtc wrap --env prod -- helm rollback api -n shop

# a quick fix during an incident, and undoing it
wtc wrap --env prod -- kubectl set image deployment/api api=ghcr.io/acme/api:1.4.2 -n shop
wtc wrap --env prod -- kubectl rollout undo deployment/api -n shop

# the end of a release
wtc wrap --env pr-123 -- helm uninstall pr-123 -n pr-123

# terraform in CI (kind=infra_change; changes counted, plans never stored)
wtc wrap --env prod -- terraform apply -auto-approve

# database migrations (kind=schema_change; runs with nothing to do stay out of the log)
wtc wrap --env prod --service orders -- flyway migrate

# anything else lands as source=generic kind=manual
wtc wrap --env prod --title "manual db failover" -- ./scripts/failover.sh
```

Client config comes from `WTC_SERVER` and `WTC_API_TOKEN` — in CI, set both
as secrets/vars on the job. If the runners can't reach wtc, it can still
[read the deployments from GitHub](github-deployments.md).

## What the sniffers infer

| command | kind | service | namespace | artifact | extras |
|---|---|---|---|---|---|
| `helm upgrade\|install <release> <chart>` | deploy | release | `-n`/`--namespace` | the image, else the chart | all images, chart version and revision, see below |
| `helm rollback <release> [revision]` | rollback | release | `-n`/`--namespace` | the image | the same |
| `helm uninstall <release>` | removal | release | `-n`/`--namespace` | — | the service no longer counts as running |
| `kubectl set image <workload> <container>=<image>` | deploy | the workload | the workload's | the image | all images, see below |
| `kubectl rollout undo <workload>` | rollback | the workload | the workload's | the image | the same |
| any other `kubectl` command | manual | — | — | — | `--source kubectl` lists them all |
| `terraform\|tofu apply\|destroy` | infra_change | — | — | — | `(+a ~c -d)` in the title: resources added, changed and destroyed |
| `flyway migrate`, `goose up` and [others](schema-changes.md) | schema_change | — | — | — | names of the migrations; the arguments aren't stored |
| anything else | manual | — | — | — | — |

### What wtc asks Helm

The tag is often in a values file, and `helm rollback api 3` doesn't say which version that
is. So after an install, upgrade or rollback, wtc runs `helm history` and `helm get manifest`
for the release, with the same `--namespace`, `--kube-context` and other connection flags. It
records the images that the release runs now, its chart, its revision, and why it failed if it
did. `wtc diff`, `where` and the board then know what runs, also after a rollback.

- It needs no more access than the command itself.
- A manifest can contain secrets. wtc reads it on your machine, keeps the names of the
  images, and sends nothing else of it to the server.
- It waits for at most 10 seconds. If Helm doesn't answer, wtc records what the arguments
  say.
- `--dry-run` changes nothing, so it is recorded as `manual`, not as a deploy.

### What wtc asks kubectl

`kubectl rollout undo` doesn't say which version that is, and `kubectl set image` names only
one of the images. So wtc runs `kubectl get` for what the command changed, with the same
`--context`, `--kubeconfig` and other connection flags, under the same conditions as above:
it keeps the names of the images and of the Flux object that applies the workload, sends
nothing else, and waits for at most 10 seconds.

- The image of the container that is named like the workload or the service stands for it,
  or else that of the first container.
- A command that changes several workloads, such as `kubectl set image deploy --all …`, is
  one entry for each, since each is a service. With `--service` it is one for all.
- `succeeded` means that Kubernetes took the change, not that the new pods work. These
  commands don't wait for that.
- If the image was already set, or the workload already ran that revision, nothing changed,
  and the entry stays out of the log.
- `--dry-run` and `--local` change nothing, and what is changed on a Pod or ReplicaSet is
  gone with the next one. All of that is `manual`.
- `kubectl apply` is `manual`, too: it can change many things at once. To have a deploy in
  the log, add it with `wtc record --kind deploy --env prod --service api --artifact <image>`.

### When Flux manages the workload

Flux puts its own version back at the next reconcile. After a `kubectl set image` or
`rollout undo`, `wtc wrap` tells you so on stderr:

```
wtc wrap: Flux will undo this within 10m0s, since Kustomization shop/api manages api. To keep it until it is in git: flux suspend kustomization api -n shop
```

- It says nothing if the Kustomization is suspended, or if Flux leaves the image alone: with
  the annotations `kustomize.toolkit.fluxcd.io/reconcile: disabled` or `…/ssa:
  IfNotPresent` or `Ignore` on the workload, or with a rule for the image in the
  Kustomization's `spec.ignore`.
- A HelmRelease only undoes it with `spec.driftDetection.mode: enabled`. Without that, your
  version stays until the next upgrade.
- wtc runs `kubectl get` for that object as well. If you aren't allowed to see the
  Kustomization, it warns without saying when.

Once Flux has undone it, wtc says that Flux's version runs. See
[flux.md](flux.md#when-flux-undoes-a-change-by-hand). `wtc where` and `changes` then say that
your version was rolled back, if wtc knows the commit of theirs. For a HelmRelease that takes
an Alert that covers its Kustomization, too, and `changes` needs the commit from GitHub or
GitLab.

Argo CD with `selfHeal` puts its version back, too. wtc doesn't warn about that, and only
knows it if Argo CD sends a notification.

### Without a change

A `terraform apply` that changed no resource, or that somebody cancelled, stays out of the
log like a migration with nothing to do: it is a `reconcile`, which `wtc log --kind
reconcile` lists. New values of outputs alone count as no change. When an apply fails
halfway, the numbers are those of the resources that were done by then.

### Who ran it

The entry names who ran the command, so that `wtc log`, `wtc handoff` and the portal can
tell. wtc takes the first of these that it finds:

| | actor |
|---|---|
| `--actor alice` | that name |
| `WTC_ACTOR=alice` in the environment | that name, for `wtc record` and `wtc gone`, too |
| GitHub Actions, also Gitea and Forgejo | who started the workflow, or ran it again |
| GitLab CI | who started the pipeline, or the job if it is a manual one |
| a scheduled workflow or pipeline | nobody. GitHub and GitLab do name somebody there, but that is only who set it up |
| any other CI, a container or a pod | nobody, since the user there is that of an agent or an image. Pass the name on, such as `WTC_ACTOR="$BUILD_USER_ID"` in Jenkins with the user vars plugin |
| your own machine | your login name, also behind `sudo`. Never `root`, which can be anybody |

**A login name is sent to your wtc server and stored there.** Whoever can read the log sees
it, and it can end up in Slack: with an alert that names the change as a likely cause, and
with the [handoff](handoff.md), which names whoever changed something by hand. To leave it
out, set `WTC_ACTOR` to nothing, as in `export WTC_ACTOR=`, or use `--actor ""` once. To
have the same name as in the entries from GitHub, set it to your login there.

### Say it yourself

`--service`, `--env`, `--kind`, `--title` override anything sniffed. If an environment has
several clusters, `--cluster` says which one it was, with the name that Flux or Argo CD
events have there. Without it, wtc takes the change for one on any of them. Titles and
payloads pass the server-side redaction deny-list, so a `--set password=...`
in the command line is scrubbed before storage.
