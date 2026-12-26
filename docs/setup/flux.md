# Wiring Flux notification-controller

Flux pushes reconcile events to wtc from inside the cluster — outbound only,
works in fully private deployments.

## 1. Config (wtc side)

```yaml
sources:
  flux:
    hmac_key: ${WTC_FLUX_HMAC_KEY}
    suppression_window: 10m     # drop re-emits of the same (object,revision,reason)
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
share, wtc compares the commits and says `same commit` instead of `in sync`. A tag that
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
- A rollback gets the commit of the version that it goes back to.
- When a second commit arrives before the upgrade for the first is over, that upgrade has
  no commit, because it could be either. The next one has it again.
- `wtc diff` and `pending` compare the images, and the chart's version as well.
- Without a commit, `wtc diff` says `same chart`. After an update from wtc 0.57 or older
  that is so until the manifest of the HelmRelease changes for the first time. It stays so
  for releases that no Kustomization applies, and for manifests from an OCI registry whose
  commit isn't known (see below).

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
  applied.
- severity `info` → status succeeded, `error` → failed. Reconciles never
  produce `started`.
- A Kustomization repeats its state on every reconcile interval. wtc stores an entry
  when the state (revision and reason) differs from the last one it has for that
  object, so a recovery or a rollback to an earlier commit is an entry of its own. The
  suppression window sheds most repeats before the ledger is asked.
- Flux retries a delivery for a short time only. After a longer outage of wtc, the
  next reconcile brings the current state of each Kustomization, but the states in
  between are lost, and so is every HelmRelease action.
- A HelmRelease reports each install, upgrade, rollback and test once, and each is an
  entry, also when only values changed and the chart version is the same.
- An uninstalled HelmRelease and a deleted Kustomization are recorded as `removal`, and
  the service no longer counts as running there, unless another object of the same
  service still is. Flux also uninstalls a release by itself when an install fails and
  `remediation` has retries.
- Flux says nothing about an object that is suspended when you delete it, and leaves its
  resources in the cluster. For wtc it keeps running, too. A Kustomization with
  `prune: false` is the same. `wtc record --kind removal --env <env> --service <service>
  --status succeeded --title "..."` tells wtc that a service is gone.
- Flux doesn't send the same message twice within five minutes. A release that you
  install, uninstall and install again faster than that counts as removed until its next
  upgrade.
- `Progressing` and `DependencyNotReady` are skipped: the outcome follows. What a
  Kustomization changed about HelmReleases is remembered, but is no entry.
- An `ImageUpdateAutomation` is recorded when it pushes a commit, as a `push`. If its
  commit message lists the changes, wtc also knows the image tags:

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
