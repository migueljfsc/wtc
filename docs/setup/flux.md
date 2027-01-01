# Wiring Flux notification-controller

Flux pushes reconcile events to wtc from inside the cluster — outbound only,
works in fully private deployments.

## 1. Config (wtc side)

```yaml
sources:
  flux:
    hmac_key: ${WTC_FLUX_HMAC_KEY}
    suppression_window: 10m     # drop what an object repeats within this time
```

Unset key ⇒ `/ingest/flux` fails closed (503).

## 2. Cluster side

Apply [`flux-provider.yaml`](flux-provider.yaml) per cluster after editing:

- the Secret `token` (= `hmac_key`; deliveries are HMAC-SHA256 signed via
  `X-Signature: sha256=<hex>`)
- `Provider.spec.address` — wtc's `/ingest/flux` URL reachable from the cluster
- `Alert.spec.eventMetadata.cluster` — the cluster's name; a rule like
  `match: {source: flux, cluster: prod} → set: {env: prod}` turns it into env

## 3. Rules that make Flux events useful

```yaml
rules:
  - match: { source: flux, cluster: prod }
    set:   { env: prod }
  - match: { source: flux }
    set:   { service: "{{ .ObjectName }}" }
```

Pull requests with an environment of their own have a page: [previews.md](previews.md).

### A certificate from your own CA

If wtc's address has a certificate that isn't publicly trusted, give Flux the CA:

```bash
kubectl -n flux-system create secret generic wtc-ca --from-file=ca.crt
```

```yaml
# in the Provider
spec:
  certSecretRef:
    name: wtc-ca
```

Without it, notification-controller logs `x509: certificate signed by unknown
authority` and wtc never hears of the event.

## 4. Verify

```bash
flux reconcile kustomization <name> -n flux-system
wtc log --env <env> --kind deploy --since 10m
```

### Flux objects in several namespaces

The Alert in the template covers the Flux objects of its own namespace. Flux has no
wildcard for namespaces, so the Alert has to list all others. Let wtc write it:

```bash
kubectl get ks,hr -A -o json |
  wtc init flux --cluster prod --address https://wtc.example.com > wtc-alert.yaml
```

The output is a Provider and an Alert without any secrets, so it can go into git. It covers
the sources that the objects name, too. Add `iua` to the kinds if you use image automation.
wtc reads the objects on your machine and sends them nowhere.

New namespaces have to be added, too:

- `kubectl get ks,hr,alerts -A -o json | wtc init flux --check` lists the objects that
  the Alert leaves out, and exits with an error if there are any.
- `wtc doctor` and the portal's Configuration page name the objects that a Kustomization
  changed more than an hour ago, but that never reported anything.

`--skip-namespace 'feat-*'` leaves out namespaces that come and go.

If something generates the namespaces, such as a Crossplane composition, a `ResourceSet`
of the Flux Operator or a chart, let it create an Alert as well. An Alert per namespace
needs no list, and they can all use the same Provider if they are in its namespace:

```yaml
apiVersion: notification.toolkit.fluxcd.io/v1
kind: Alert
metadata:
  name: wtc-shop
  namespace: flux-system         # where the Provider is
spec:
  providerRef: { name: wtc }
  eventSeverity: info
  eventMetadata: { cluster: prod }
  eventSources:
    - { kind: Kustomization, name: '*', namespace: shop }
    - { kind: HelmRelease, name: '*', namespace: shop }
```

With `--no-cross-namespace-refs=true`, Flux ignores other namespaces in an Alert. Each
one needs a Provider, a Secret and an Alert of its own then. An object that two Alerts
cover is recorded once.

## What counts as a deploy

Flux applies each commit to every Kustomization that uses the repo, and reports success
for each of them, whether the commit changed anything there or not. wtc goes by the
objects that Flux says it changed:

| Flux reports | wtc records |
|---|---|
| changed objects, then success or failure | one `deploy`, from `started` to its end. Its title and `wtc show <event-id>` name the objects |
| success, and nothing changed | a `reconcile`, which only `--kind reconcile` lists |
| only HelmReleases or other Kustomizations changed | a `reconcile` as well, since these report what they do. Without them in the Alert, it stays a `deploy` |
| only its own set-up changed: sources, image automations, or an `Alert`, `Provider` or `Receiver` | a `config_change` |
| the first success wtc ever hears of an object | a `deploy` with the title `already running`. It tells what runs where, but counts as no deploy: DORA, `wtc handoff`, `wtc blast`, metrics and notifications leave it out |
| success after a failure | a `deploy` with the title `recovered`, unless it says what it changed |
| a failure without any change, such as `BuildFailed` | a failed `deploy`. Later commits that fail for the same reason are a failed `reconcile` each |
| changed objects at the commit that is there already | a `deploy`, `at the same commit`: somebody had changed them by hand, or the Kustomization itself is another now. If it goes on, it is recorded once, unless somebody [deployed there](wrap.md) in between |
| success after somebody [deployed there](wrap.md) by hand | a `deploy`, `put its own version back`, see below |
| `DriftDetected`, `DriftCorrected` of a HelmRelease | one `manual` change, `undone` if Flux changed it back. After a deploy with `wtc wrap`, the correction is a `deploy`, since the version of the release runs again |

### When Flux undoes a change by hand

A Kustomization puts its own version back at the next reconcile, and says so with the same
message as when it deployed that version. The notification-controller drops a message that
it sent about an object within the last 5 minutes (`--rate-limit-interval`), so it says
nothing about a hotfix that comes minutes after a bad deploy.

[`wtc wrap`](wrap.md#when-flux-manages-the-workload) finds out which Kustomization applies
the workload. The next time that one finishes a reconcile that began after your change, wtc
records a `deploy` with the title `put its own version back`. For that, the Alert must cover
the Kustomization with `eventSeverity: info`, and its events must have the same environment
and service as yours.

wtc doesn't know that Flux undid a change in these cases:

- It was made without `wtc wrap`, less than 5 minutes after the deploy.
- A HelmRelease with drift detection undid a second change within 5 minutes. It says nothing
  about reconciles that change nothing, so wtc hears only of the first.

A shorter `--rate-limit-interval` helps with both, but then everybody who gets
notifications from Flux gets more of them.

`wtc where <sha>` says in which environments a commit changed nothing, and where something
still fails that it may have been meant to repair. A `reconcile` is
kept for 30 days, or for as long as everything else if that is less.

`eventSeverity: info` is needed for all of this.

### When Flux can't fetch something

If a `GitRepository` has a wrong key or a chart version doesn't exist, Flux deploys nothing
new, and Kustomizations and HelmReleases don't say why. So the Alert should cover the
sources, too: `GitRepository`, `OCIRepository`, `HelmRepository`, `HelmChart` and `Bucket`.
The template and `wtc init flux` have them.

A source that fails is no failed deploy, and DORA doesn't count it. After 15 minutes it is in
[`wtc overdue`](overdue.md) and `wtc handoff`, with the error, and it goes away once the
source works again. `kind: overdue` sends it [to Slack](overdue.md#get-told). wtc stores only
failures and recoveries, as a `reconcile`, and not each new commit.

Flux names a HelmChart `<namespace>-<name>` after its HelmRelease. If wtc knows the release,
the item has the service and environment of that.

## Which image an environment runs

Flux only names the commit it applied. When one repo holds the overlays of all
environments, each of them applies every commit, whatever image its own overlay asks
for. `wtc diff`, `where`, `pending` and the portal therefore look for the last merged
pull request or image automation push that set the image tag of that service in that
environment. They need three things:

- the GitHub or GitLab poller for the repo, since the tags come from the pull request's
  diff, which a webhook doesn't have. The webhook can be on as well
- rules that give those pull requests an environment and a service:

  ```yaml
  rules:
    - match: { source: github, paths: ["infrastructure/overlays/prod/**"] }
      set:   { env: prod, service: "{{ trimPrefix .Repo \"your-org/\" }}" }
  ```

- the same service name on the Flux deploys

One pull request can change several environments and services: the rules run for each
file that sets a tag, so give every overlay its own path rule. In a repo with several
services, let rules set the service by path, too, or name it in the same rule as the
environment. `wtc log`, the portal's filters and notifications find the pull request
under each environment and service it changes, whether it sets a tag or not.

### How the version is written

In the YAML files of a pull request, wtc looks for:

| Line | Counts |
|---|---|
| `newTag: 1.4.0`, `tag: 1.4.0` | always |
| `image: ghcr.io/acme/api:1.4.0` | if the image's name fits the service or the repo, and the rules give the file an environment and a service |
| `digest: sha256:…` | together with a `tag` or `newTag` that changed too; by itself under the same conditions as `image` |

The conditions keep databases and sidecars out: an update of `postgres:16.2` isn't a new
version of `api`. A name fits if it contains the service's as a whole word (`shop-api`
for `api`), begins it (`payments` for `payments-service`) or equals the repo's. A version
can have both a tag and a digest, as in `1.4.0@sha256:…`.

Anything else goes into `image_patterns`, by key or by regex:

```yaml
image_patterns:
  - key: imageTag                       # imageTag: 1.4.0
  - key: API_VERSION                    # API_VERSION=1.4.0
    files: [".env", "**/.env"]
  - regex: 'image_version\s*=\s*"(?P<tag>[^"]+)"'
    files: ["**/*.tfvars"]
```

For a file that holds the tags of several environments or services, see
[below](#one-file-for-several-environments).

- `key` is the name before a `:` or `=`, exactly as written, in YAML, JSON, TOML, HCL
  or `.env` files. `regex` is tried on each line, without its indentation, and needs a
  group named `tag`.
- `files` are globs: `*` is one path segment and `**` any number of them. Without
  `files`, all YAML files are searched.
- The version can be a tag, a digest or a whole image name. It always counts, whatever
  the image is called.
- The patterns add to the built-in ones and apply to pull requests that wtc reads from
  then on. They can also be edited on the portal's Configuration page, without a restart.
- The value that is found gets stored, so don't name a key that holds a secret.

### One file for several environments

The path of the file can't say which environment a tag belongs to if they are all in it.
A `path` can, in YAML and JSON files:

```yaml
image_patterns:
  # staging:
  #   image: { tag: 1.5.0 }
  # production:
  #   image: { tag: 1.4.0 }
  - path: "{env}.image.tag"
    files: ["apps/*/values.yaml"]
    names: { production: prod }         # only for names that differ from yours
  # prod: { api: 1.4.0, web: 2.0.0 }
  - path: "{env}.{service}"
    files: ["versions.yaml"]
  # an ApplicationSet, with elements such as { env: prod, tag: 1.4.0 }
  - path: "spec.generators[].list.elements[env={env}].tag"
    files: ["appsets/*.yaml"]
  # manifests of several environments in one file
  - path: "[kind=HelmRelease,metadata.namespace={env},metadata.name={service}].spec.values.image.tag"
    files: ["releases.yaml"]
  # prod_image_tag = "1.4.0", in a file that is neither
  - regex: '^(?P<env>\w+)_image_tag\s*=\s*"(?P<tag>[^"]+)"'
    files: ["**/*.tfvars"]
```

| In a path | Means |
|---|---|
| `{env}`, `{service}` | the name that is there. It can be a part of a key, as in `{env}Tag` |
| `*` | any key, or any part of one |
| `"api.tag"` | a key with a dot in it |
| `[]` | every item of a list |
| `[env={env},app={service}]` | the items with these keys. `[name=image.tag]` asks for a fixed value |
| `[kind=HelmRelease]` at the start | the documents of the file, which `---` separates, with these keys |

- What the path doesn't name comes from the rules, such as the service in
  `apps/*/values.yaml`. A name from the file goes before one from a rule.
- `names` says what an environment or a service in the file is called in wtc. Names that
  it doesn't list stay as they are. An empty name is for a key that is no environment,
  as in `names: { defaults: "" }`. A tag that changes there makes the image unknown
  until the next change that names the environment.
- `files` is required. In a file that a path is for, only what paths lead to counts, and
  no other line with a `tag`.
- wtc reads these files whole, once per pull request that changes them. The token for the
  poller is enough for that. Only the versions are stored, never the file.
- A path also helps without any names in it, where a tag isn't on a line of its own:
  `image.tag` finds `image: { tag: 1.4.0 }`.
- A path goes on into YAML that is written as a string, as in a ConfigMap:
  `data."values.yaml".image.tag`. It follows anchors and `<<`, too.
- A file that can't be read, such as a Helm template or one over 1 MiB, leads to a line
  in wtc's log. Its image is unknown until the next change.
- `wtc explain <event-id>` shows `file` next to an environment or service that a file
  named.

If the tag can't be told, for example because it is set in a `base` that all overlays
share, wtc compares the manifests and says `same manifests` instead of `in sync`, also
[for two commits with nothing in between](pending.md#infrastructure-and-other-manifests) that
is about either environment. A tag that
somebody pushes to the branch without a pull request stays unnoticed.

### HelmReleases

A HelmRelease reports its chart's version, which stays the same when only an image tag in
its values changes. Its git commit comes from the Kustomization that applies it: after a
change, Flux sends an event such as `HelmRelease/apps/api configured` with the commit.
wtc keeps the commit and gives it to the next install or upgrade of that release. For
this, the Alert needs `Kustomization` in its `eventSources` and `eventSeverity: info`, as
in the template. It works with a `scope` that leaves the Kustomizations out, too.

- Values in a ConfigMap or Secret count as well, if the same Kustomization applies it to
  the release's namespace.
- A rollback is an entry of kind `rollback`. It gets the commit of the version that it goes
  back to, which is what runs from then on.
- When a second commit arrives before the upgrade for the first is over, that upgrade has
  no commit, because it could be either. The next one has it again.
- An annotation `event.toolkit.fluxcd.io/commit` on the release comes first. It is taken for
  the application's commit, so put none of the manifests there.
- `wtc diff` and `pending` compare the images, and the chart's version as well.
- With `reconcileStrategy: Revision` and a chart from a `GitRepository`, the chart's
  version has its commit in it, such as `1.4.0+448665d2d977`. wtc reads it from there, so
  `wtc where` finds commits to the chart as well as those to the release. The deploy is
  listed with the one that caused it. Flux upgrades such a release after every commit to
  the chart's repo, even if that only changed a README, and wtc can't tell the difference.
  When the image is known and stays the same, DORA doesn't count these upgrades.
- A chart from a `Bucket` has a checksum in the same place, which looks like a commit. The
  annotation below names the right one.
- A commit that changes a HelmRelease without a need for an upgrade, such as its
  interval, doesn't count as a second one when the Kustomization has `wait: true`.
- Without a commit, `wtc diff` says `same chart`. That is so for releases that no
  Kustomization applies, and for manifests from an OCI registry whose commit isn't known
  (see below).

### Releases that keep failing

Flux tries a failed install or upgrade again and again: every few minutes with
`strategy: { name: RetryOnFailure }`, a few times with `remediation.retries`, and with
growing breaks when a chart doesn't render. That is one failed deploy for wtc, and one
notification. Its time is that of the first attempt, and its title says how often Flux
tried, as in `HelmRelease shop/api: UpgradeFailed, 7 times`. `wtc show` and the portal add
when that was last, and why if the reason changed. Rollbacks in between are counted in
the same way.

- It is a new deploy when the commit or the chart changed, or when the release had worked
  in between.
- A fix often lands while Flux still waits for the broken version. That attempt then fails
  as well, but not because of the fix: wtc reads from Helm's log when it began, and counts
  it for the commit before.
- If no commit is known, attempts with the same chart version and the same reason count as
  one deploy. Another image that fails in the same way is taken for a retry then.
- When Helm tests fail, every round is listed, since the new version did run each time.
- `wtc handoff` names what is still broken, however long ago that began.

### Manifests from an OCI registry

With an `OCIRepository`, Flux deploys a digest. wtc still finds the commit if CI wrote it
into the artifact, and if Flux is 2.5 or newer:

```bash
flux push artifact oci://ghcr.io/acme/manifests:latest \
  --path=./deploy \
  --source="$(git config --get remote.origin.url)" \
  --revision="$(git branch --show-current)@sha1:$(git rev-parse HEAD)"
```

Other tools do the same with the annotation `org.opencontainers.image.revision`. Its value
can be `main@sha1:<sha>`, `main/<sha>` or the full sha alone. For any other format, add a
regex with a group named `sha` to [`tag_patterns`](../SPEC.md); it is tried on that value
and on the artifact's tag. For an `ArtifactGenerator`, set `originRevision: "@<alias>"`.

Without a commit, wtc compares the digests. That is enough for `wtc diff`, also when
staging and prod follow different tags of the same artifact, but `wtc where` and the image
tags need the commit.

## Scope: keep third-party reconciles out of the ledger

A cluster's notification-controller fires for *everything* Flux reconciles —
cert-manager, external-dns, operator CRDs, and so on. Restrict what enters the
ledger with an allow/deny list matched on **raw facts** (`namespace`,
`object_name` = involvedObject.name, `object_kind`, `cluster`); it is the
push-source analog of the GitHub/GitLab poller's repo scope.

```yaml
sources:
  flux:
    hmac_key: ${WTC_FLUX_HMAC_KEY}
    suppression_window: 10m
    scope:
      allow:                         # empty ⇒ ingest everything
        - { namespace: "team-*" }    # fields within an entry are AND
        - { object_kind: "HelmRelease", namespace: "apps" }
      deny:                          # empty ⇒ deny nothing; deny wins over allow
        - { namespace: "flux-system" }
        - { object_name: "*-canary" }
```

Semantics: **deny wins** over allow; an empty `allow` allows everything; an
empty `deny` denies nothing; fields within one entry are AND, entries are OR.
Globs use `*` (one segment) / `**` (any depth). Non-matching events are dropped
at ingest (never stored) and counted by `wtc_filtered_total{source="flux"}`;
a bad pattern or an all-empty entry fails `wtc serve` at startup.

> This is a scope declaration, not a query filter — dropped events are not
> stored, and Flux has no poller to backfill them, so widening the scope later
> does not recover past events.

## Behavior notes (from captured payloads)

- Kustomization events carry `metadata.revision` like
  `master@sha1:<full-sha>`; wtc extracts the bare sha into `ref` — the join
  `wtc where` uses. If the revision is a digest, the sha comes from
  `metadata.originRevision`. HelmRelease revisions are chart versions and land in
  `artifact` as `<release>@<version>`; their `ref` is the commit that the Kustomization
  applied, or that of a chart from git, if that is what changed.
- severity `info` → status succeeded, `error` → failed.
- A Kustomization repeats its state on every reconcile interval. wtc stores an entry
  when the revision or the status differs from the last one it has for that object, so a
  recovery or a rollback to an earlier commit is an entry of its own. The suppression
  window sheds most repeats before the ledger is asked.
- Flux retries a delivery for about half a minute, so it can deploy without wtc hearing of
  it, for example during a restart. wtc finds out afterwards. When a Kustomization has worked
  at a commit twice, it runs what the commit says, and git tells what came in since the last
  commit that wtc knew. What that is about gets a deploy named `deployed while wtc wasn't
  listening`, usually one interval of the Kustomization after wtc is back. This has limits:
  - The commits have to come from [GitHub](github-poller.md) or [GitLab](gitlab.md), and your
    rules have to give them an environment and a service. The pollers don't read the files of
    a commit that was pushed without a pull request; webhooks name them.
  - If a Kustomization applies several HelmReleases, the rules have to name the one that a
    commit is about.
  - A Kustomization only knows that a HelmRelease works if it has `wait: true` or a health
    check for it. Without that, an upgrade that failed and isn't tried again counts as
    deployed.
  - The version of the Helm chart isn't known, nor is a deploy that another one replaced
    before wtc was back, or a failure that was over by then.
- If the end of a deploy gets lost, the next success of the Kustomization ends it.
- A HelmRelease reports each install, upgrade, rollback and test once, and each is an
  entry, also when only values changed and the chart version is the same. What Flux tries
  again after a failure is no new one, see below.
- An uninstalled HelmRelease and a deleted Kustomization are recorded as `removal`, and
  the service no longer counts as running there, unless another object of the same
  service still is. Flux also uninstalls a release by itself when an install fails and
  `remediation` has retries.
- Flux says nothing when somebody suspends an object or resumes it. `wtc overdue` and
  `wtc handoff` name a Kustomization that has [stopped reconciling](overdue.md), after an
  hour and three of its intervals. This needs the messages about each run, so don't put
  `Reconciliation finished` into the Alert's `exclusionList`. wtc can't notice a suspended
  HelmRelease or source.
- Flux says nothing about an object that is suspended when you delete it, and leaves its
  resources in the cluster. For wtc it keeps running, too. A Kustomization with
  `prune: false` is the same. `wtc gone --env <env> --service <service>` tells wtc that a
  service is gone, and [works for a whole cluster](retention.md#when-something-is-gone).
- Flux doesn't send the same message twice within five minutes. A release that you
  install, uninstall and install again faster than that counts as removed until its next
  upgrade.
- A `Progressing` that lists no objects is skipped: the outcome follows.
- `DependencyNotReady` is no entry either, but an object that waits for over 15 minutes is
  [overdue](overdue.md). Flux repeats the message every 5 minutes, so don't put it into the
  Alert's `exclusionList`.
- An `ImageUpdateAutomation` is recorded when it pushes a commit, as a `push`. While it
  fails, it is [overdue](overdue.md), with the error, and new images don't get to its
  environment. If its commit message lists the changes, wtc also knows the image tags:

  ```yaml
  spec:
    git:
      commit:
        messageTemplate: |
          Automated image update
          {{ range .Changed.Changes }}
          - {{ .OldValue }} -> {{ .NewValue }}
          {{ end }}
  ```
