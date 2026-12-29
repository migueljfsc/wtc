# Previews of pull requests

Many teams deploy every open pull request to an environment of its own, which goes away
with the pull request. wtc keeps these apart from the environments that last:

| | Previews |
|---|---|
| Timeline, `wtc log`, `wtc where` | included |
| Portal | in a line or group of their own |
| Environment matrix, `wtc overdue` | left out |
| `wtc handoff` and the Slack digest | one number for all previews, unless you ask for one with `--env` |
| `wtc dora` | left out, unless you ask for one with `env` |

What counts as a preview goes by the environment's name:

```yaml
preview_envs: ["pr-*", "mr-*", "preview-*", "review-*", "review/*"]   # the default
```

Your own list replaces this one. `*` stands for anything and `?` for one character.
[Retention](retention.md) can delete previews earlier than the rest.

## Flux

### Annotate the previews

Flux copies annotations that begin with `event.toolkit.fluxcd.io/` into its events. The
[guide of the Flux Operator](https://fluxoperator.dev/docs/resourcesets/github-pull-requests/)
uses the following ones, and so do Flux's own comments on pull requests. Put them on the
HelmRelease or Kustomization of the preview:

```yaml
# in a ResourceSet
- apiVersion: helm.toolkit.fluxcd.io/v2
  kind: HelmRelease
  metadata:
    name: shop-<< inputs.id >>
    namespace: app-preview
    annotations:
      event.toolkit.fluxcd.io/change_request: << inputs.id | quote >>
      event.toolkit.fluxcd.io/commit: << inputs.sha | quote >>
      event.toolkit.fluxcd.io/branch: << inputs.branch | quote >>
      event.toolkit.fluxcd.io/author: << inputs.author | quote >>
      event.toolkit.fluxcd.io/preview-url: "https://shop-<< inputs.id >>.example.com"
```

| Annotation | In wtc |
|---|---|
| `change_request` | makes it a preview, with the environment `pr-<number>` |
| `commit` | the commit that `wtc where` finds it by |
| `branch` | a fact for [rules](../SPEC.md#3-normalization-rules-engine) |
| `author` | who did it, instead of `flux` |
| `preview-url` | the link of the deploy |

This needs no rule. A rule for the cluster, such as `cluster: dev` → `env: dev`, doesn't
apply to the environment of a preview.

If the number is a part of the object's name as above, take it out of the service. A rule
that matches `change_request` goes before all others and can name the environment, too:

```yaml
rules:
  - match: { source: flux, change_request: "*" }
    set:   { service: '{{ trimSuffix .ObjectName (print "-" .ChangeRequest) }}' }
```

Pull requests of different repos can have the same number, and share `pr-12` then. With a
namespace for each preview you can use its name instead:

```yaml
preview_envs: ["feat-*"]
rules:
  - match: { source: flux, change_request: "*" }
    set:   { env: "{{ .Namespace }}" }
```

### Without annotations

Go by the namespace, in a rule **above** the one for the cluster:

```yaml
preview_envs: ["feat-*"]
rules:
  - match: { source: flux, namespace: "feat-*" }     # such as feat-12-new-cart
    set:   { env: "{{ .Namespace }}" }
  - match: { source: flux, cluster: dev }
    set:   { env: dev }
```

wtc can't tell the commit of a HelmRelease that a `ResourceSet` creates, so `wtc where`
doesn't find these previews.

Without any of this, a preview counts as a deploy to the environment of its cluster, and
the end of the preview as the removal of the service there. `wtc doctor` and the portal's
Configuration page point out services that run in several namespaces.

### The Alert

An Alert lists every namespace by name. If all previews share one, add it once. If each has
a namespace of its own, let the `ResourceSet` create an Alert for each as well:

```yaml
- apiVersion: notification.toolkit.fluxcd.io/v1
  kind: Alert
  metadata:
    name: wtc-feat-<< inputs.id >>
    namespace: flux-system                  # where the Provider is
  spec:
    providerRef: { name: wtc }
    eventSeverity: info
    eventMetadata: { cluster: dev }
    eventSources:
      - { kind: HelmRelease, name: '*', namespace: "feat-<< inputs.id >>-<< inputs.branch >>" }
```

`wtc init flux --skip-namespace 'feat-*'` leaves them out of the Alert that it writes.

### No previews at all

```yaml
sources:
  flux:
    scope:
      deny:
        - { change_request: "*" }           # or by namespace: { namespace: "feat-*" }
```

## Argo CD

With the pull request generator of an ApplicationSet, set the label that wtc takes the
environment from:

```yaml
spec:
  template:
    metadata:
      labels:
        env: "pr-{{.number}}"
```

This uses the rule `env: "{{ .EnvLabel }}"` in [argocd.md](argocd.md#3-rules-that-make-argo-events-useful).

## Helm from a script or CI

```bash
wtc wrap --env pr-123 -- helm upgrade --install shop ./chart -n pr-123 --set image.tag=sha-abc1234
wtc wrap --env pr-123 -- helm uninstall shop -n pr-123
```

See [wrap.md](wrap.md).
