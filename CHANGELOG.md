# Changelog

Notable changes to wtc. Format loosely follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); SemVer once releases begin.

## [Unreleased]

### Added

- **Deploys by GitHub Actions**, for what no GitOps tool deploys. GitHub keeps a deployment for
  every job with an `environment`, and wtc now reads those that a rule names
  (`match: { environment: production }`), with a poller or a webhook. The workflow stays as it
  is, and the runner doesn't have to reach wtc. Without such a rule nothing changes: no
  request, and no permission that the token would need. See
  `docs/setup/github-deployments.md`.
- **A version such as `0.6.0` leads to its commit**, through the git tag of that name. The
  pollers for GitHub and GitLab read the tags with the permissions they already have, and
  webhooks bring new ones (GitLab needs "Tag push events" for that). Without a commit,
  `wtc pending` could only say that the changes are unknown, and the board stopped at dev.
  `wtc where 0.6.0` works, too.
- **The Helm chart is in the registry**, at `oci://ghcr.io/migueljfsc/charts/wtc`, so you
  don't need a clone of the repo to install wtc. Its version is that of wtc. It used to be
  0.1.0 all the time, which kept Flux from ever upgrading a wtc that it installed from git.
  See `docs/setup/deploy.md`.
- **`wtc resolve` ends an alert** that nobody reported the end of, for example because wtc
  was down at that moment. Without an id, it lists the alerts that fire. In the portal, it is
  "Mark as over". If you don't say when the alert ended, it doesn't count for the time to
  recover. What Alertmanager reports afterwards goes before it. See
  `docs/setup/alertmanager.md`.
- **The portal has a page for the handoff**, with what needs a look, what is new in prod and
  what else happened. The time ranges now start at 8 hours.
- **`wtc overdue` finds Kustomizations that stopped reconciling**, for example because
  somebody suspended them and forgot. Flux doesn't report that, so wtc goes by the runs that
  don't come. There is an alert rule for it, too (`FluxStoppedReconciling`). See
  `docs/setup/overdue.md`.
- **`wtc overdue` finds what Flux can't fetch**, such as a GitRepository with a wrong key or a
  HelmRelease that asks for a chart version that doesn't exist. It says why, and for a chart
  which service waits for it. The handoff and the portal have it, too, and there is an alert
  rule (`FluxSourceFailing`). The Alert has to cover the sources, as the template and `wtc init
  flux` now do; `wtc init flux --check` lists the ones that it leaves out. See
  `docs/setup/flux.md`.
- **`wtc overdue` finds image automations that fail**, for example because the deploy key may
  only read: nothing else says why new images don't get to an environment. The handoff and
  the portal have it, too, and there is an alert rule (`FluxImageUpdateFailing`).
- **`wtc overdue` finds what is held up by a dependency.** A Kustomization or HelmRelease with
  `dependsOn` waits for good if the other one fails, is suspended or doesn't exist, and nothing
  said so. All that wait in one environment are one item, which names what fails there. There
  is an alert rule for it, too (`FluxDependencyNotReady`). See `docs/setup/overdue.md`.
- **The handoff names what is overdue**: promotions that were merged and never deployed, runs
  that never finished and Kustomizations that stopped. If somebody deployed by hand and Flux
  may be suspended there, it says so.
- **AI assistants can ask for the handoff** with the new MCP tool `handoff`. It includes why a
  deploy failed. See `docs/setup/mcp.md`.

### Changed

- **`wtc pending` needs no arguments** for the last step to production, such as staging to
  prod. That goes for the API and AI assistants, too.
- **A change names its author**, and its journey who brought it to each environment. The
  board used to say "by alice, bob, carol" about a change that alice wrote and the others
  promoted. `wtc changes` has the author, too, and so do AI assistants.
- **A promotion is one entry.** The merge that bumps an image and the deploy that follows
  were two lines in `wtc log` and the timeline, and two rival likely causes of an alert. Now
  there is only the deploy, with the name of whoever opened the pull request. In the API,
  `deploys` of a merge has the ids.
- **The portal is part of the wtc binary and its image**, on the same port as the API. There
  is no second image, pod or version number any more, and it replaces the small timeline that
  wtc served before. In the chart, `ui.*` and `ingress.ingest` are gone, and the ingress sends
  everything to wtc. For a port-forward, use `svc/wtc 8484`. See `docs/setup/portal.md`.
- **Less to download:** the portal draws its own chart instead of loading a library for it.
- **`wtc handoff` begins with what needs a look**: alerts that fire, what is broken, and what
  somebody rolled back or deployed by hand past Flux, however long ago that was. It used to
  be mostly numbers. Now it also names the pull requests that are new in prod, what was
  resolved and how, and what was changed by hand. `--env`, `--cluster`, `--service` and
  `--owner` narrow it down. It prints plain text, and Markdown with `--markdown`. The Slack
  digest says the same, and why something failed unless `digest.omit_reason` is set. The
  list of the busiest people is gone. See `docs/setup/handoff.md`.
- **A deploy goes by what it brought.** Flux names only the commit of the manifests, so
  `wtc log`, Slack and the likely cause of an alert said `Kustomization prod/api: Deployment
  api configured`. They now have the version and the newest pull request in it, as in
  `103-d129238  Fix the price cache (#6 by bob)`. The same goes for Argo CD and `wtc wrap`,
  and for `blast`, `where`, `show`, the feed, the MCP tools and the portal. The API has it
  as `deployed`.
- **One message per deploy.** Notifications came when a deploy began and when it ended. Now
  only the end is sent, unless the subscription has a `status`. `kind: deploy` includes
  rollbacks. Messages about alerts say "firing" and "resolved", not "started" and
  "succeeded". See `docs/setup/notifications.md`.
- `wtc diff` shows the tag of an image and leaves out its name where both sides have the
  same one.
- **Rules go for stored events, too**, whether they are saved in the portal or come with a
  changed config file. They used to apply only to what arrived afterwards, so a rule for a
  wrong name left two services in the history. See `docs/setup/onboarding.md`.
- **A setting that doesn't exist is refused at the start**, with its line and what was
  probably meant. It used to be ignored, so a mistyped `serivce:` in a notification's match
  sent everything. The API refuses such keys in rules, too.
- **Only what changed something counts as a Flux deploy.** Flux applies every commit to
  all Kustomizations of a repo and reports success for each, and wtc recorded all of them
  as deploys. It now goes by the objects that Flux says it changed. One entry covers a
  deploy from its start to its end, names the objects, and has its duration. A commit
  that changed nothing is a `reconcile`, which lists, `diff`, DORA and notifications leave
  out. `wtc where` and the board say where a commit changed nothing. A Kustomization that
  only applies HelmReleases no longer adds an entry of its own to theirs. See
  `docs/setup/flux.md`.
- **What was changed outside of git is a `manual` entry**, when Flux's drift detection
  finds it. It used to be a failed deploy, and undoing it another deploy.
- **A Kustomization that stays broken is one failed deploy**, not one for every commit that
  somebody merges meanwhile. `wtc where` and the portal say whether a commit repaired it.
- **A HelmRelease that Flux keeps retrying is one failed deploy** and one notification, not
  one every few minutes. The entry says how often it was tried, `wtc show` and the portal
  when it was last and whether the reason changed, and `wtc handoff` names what broke
  before its period and still fails. See `docs/setup/flux.md`.
- **A database migration that Kubernetes keeps restarting is one failed change**, too. Each
  try used to be an entry and a notification. `wtc handoff` names the ones that still fail.
  See `docs/setup/schema-changes.md`.
- **A `terraform apply` that changed nothing stays out of the log**, and so does one that
  was cancelled. The numbers in the title no longer need `-json`, and those of a failed
  apply are what it had really changed; they used to be what the plan said.
- **What ran before wtc was connected to Flux doesn't count as a deploy** in DORA, deploy
  statistics, `wtc handoff`, metrics and notifications, and `wtc blast` doesn't blame it for
  an alert. On the first day, that was one deploy for every Kustomization.
- The board calls a change that has no pull request by its commit message, not by its build
  or deploy.
- New commits in a GitRepository or another Flux source are no deploys.
- **Previews of pull requests don't count as deploys to a lasting environment.** Flux
  previews with the usual annotations get an environment `pr-<number>`, their commit,
  author and link, without any rule. DORA leaves previews out, and `wtc handoff` and the
  Slack digest sum them up in one line. See `docs/setup/previews.md`.
- **`preview_envs` replaces `retention.ephemeral_env_pattern`.** It is a list and also knows
  `mr-*`, `preview-*` and `review-*` by default. `retention.ephemeral_keep` is now
  `preview_keep`.

- **Polling GitHub costs nothing for repos where nothing changed.** Every repo took 3
  requests per poll, so 28 of them used up a token's hourly limit at the default interval.

### Removed

- **`wtc around`** and `GET /api/v1/around`. `wtc blast` takes the same event or time and puts
  the likely causes first; `wtc log --since … --until …` lists everything in a period.
- **The API without a version**, such as `/api/events`. It was the same as `/api/v1/events`.
  `/api/openapi.json` stays where it is.
- **Old portal links** to `/changes` and `/where`.
- **`server.cors`**, since the portal always comes from the same address as the API.

### Fixed

- **The board shows at a glance which services have changes that wait.** Each has one row with
  its newest change, and "15 more" shows the others. Before, the first screen could be full of
  changes to a single service. Long service names aren't cut off any more on the board, the
  timeline and the list of services, and a row begins with what changed instead of a sha.
- **A change that runs somewhere isn't "Not deployed yet".** The board said so if it was only
  deployed to an environment beside the way to production. It is under "Only in other
  environments" now.
- **What waits on the board has its whole journey**, also the steps from before the time range,
  and says since when the change is there instead of when it was deployed last. A hotfix that
  was in prod before it came to staging doesn't wait for prod any more.
- **`wtc doctor` fits on a screen again.** It listed three lines for each polled repo, below
  which nobody saw what was wrong. Now it says how many repos are polled, and `--json` has the rest.
- **The Slack digest comes at the same time every day.** It was posted some hours after the
  start of wtc, so that each restart moved it, and one a day was enough that none ever came. Now
  `digest.at` lists times of day, `timezone` says where, and each digest covers what happened
  since the one before. Both replace `interval` and `window`.
- **Who hears that a deploy failed also hears that it works again**, and how long it was
  broken. A Slack subscription with `status: failed` only brought bad news, and nobody knew when
  it was over. The API has it as `repaired` of an event.
- **The first start doesn't announce old news.** With a `backfill` of some weeks, Slack got a
  message for every merge and failure of that time. Now nothing is sent that is from before the
  ledger began, or older than a day. What happened while wtc was down says how long ago.
- **A Kustomization that was repaired isn't broken any more.** If the commit that repaired it
  only changed a HelmRelease, or where charts come from, wtc never counted that as its next
  deploy. So the handoff, `wtc show` and the metrics had it as failed until something else was
  deployed, and nobody who waited for the end was told.
- **The lead time is that of releases.** Changes to manifests, which Flux applies minutes after
  the merge, counted as well, so a team whose features take weeks to get to prod could read
  "3m". They are left out now wherever images are deployed, and `wtc dora` and Insights say
  how many that were.
- **A release brings the same changes whatever the period.** When the version before it was
  older than the ledger, `wtc changes`, the board and the lead time only had those of its
  changes that were merged within the period.
- **A version that is applied again isn't a new arrival**, so the lead time no longer counts a
  change twice when somebody only edits the settings next to it.
- **Alerts know their service.** wtc only read the label `service`, which in the alerts of
  kube-prometheus-stack names the exporter: a crash loop of `checkout-api` was filed under
  `kube-state-metrics`, and its deploy got no points as the likely cause. Now the workload
  counts that the alert names, in `deployment`, `pod` and the like. Rules see it as
  `object_kind` and `object_name`, the name of the alert as `event`, and any label in
  templates, as in `env: "{{ .Labels.env }}"`. See `docs/setup/alertmanager.md`.
- **The board shows everything that waits for prod, whatever the time range.** It only knew the
  changes of the range, so "9 changes are waiting for prod" could become 197 over 30 days,
  and a service could be "behind" with nothing waiting. It now has the same changes as
  `wtc pending`. Changes to services that prod doesn't have are a group of their own and
  aren't counted. In the API, it is `waiting=true` for `/api/v1/changesets`.
- **A change isn't taken for replaced because newer manifests were applied.** If a version is
  older than the ledger, the board said that prod runs something newer, although only the
  manifests were.
- **Commits that were pushed without a pull request have an environment.** The pollers for
  GitHub and GitLab only read the changed files of pull requests, so `wtc log --env prod`
  left out every change that somebody pushed to the default branch. It takes one more request
  for each of these commits. See `docs/setup/github-poller.md`.
- **A deploy of infrastructure no longer gets credit for everything in the repo.** `wtc show`,
  `wtc pending`, `wtc diff` and the handoff listed all commits since the Kustomization last
  changed something, often more than a hundred. Now they leave out those that are only for
  other environments and those that Flux applied without a change, and `wtc diff` says
  `same manifests` if nothing is left. `same_commit` in the API is called `same_manifests`.
  See `docs/setup/pending.md`.
- **Changes that are only for staging don't wait for prod any more.** The board has them under
  "Only for other environments", and `wtc where` says whom a commit is for. See
  `docs/setup/changesets.md`.
- **Merges to infrastructure are one entry with their deploys**, also if the Kustomization
  has another name than the folder. `wtc log` and the timeline listed them as if they had
  never been deployed.
- **The handoff names deploys that keep the version**, such as another memory limit or the
  values of a chart. It only counted them. See `docs/setup/handoff.md`.
- **The diff page shows the whole name of a service**, which it cut off after 160 pixels.
- **`wtc where` says "no deploy of it is known"** instead of "not applied to any environment
  yet", which was wrong for what CI applies.
- **A deploy brings everything that was merged before it.** Only the very commit that an
  image was built from counted as deployed. If staging and prod get releases, that was the
  last commit before each one, and all other pull requests seemed to wait for ever. wtc now
  follows the parents of the commits, which leaves out what was merged to another branch.
  The board, `wtc changes`, `wtc where`, lead time, `wtc pending` and `wtc overdue` go by
  the same rules. See `docs/setup/changesets.md`.
- **What Flux deploys while wtc is down isn't lost any more.** Flux gives up on a message after
  half a minute, and `wtc diff` stayed wrong until the next deploy. Now wtc learns from the
  next runs of a Kustomization and from git which services were deployed, and records it as
  `deployed while wtc wasn't listening`. See `docs/setup/flux.md`.
- **Flux putting its own version back went unnoticed** if there had been 20 commits since the
  service's last deploy.
- **The board lists only changes.** Version bumps, promotions and commits that skip CI made
  up half of it. Changes to manifests that are in the repo of the service no longer get
  lost, and a commit that Flux applied without any effect doesn't count as arrived.
- **The board no longer guesses that a change was replaced** because something newer is in
  prod. If the newer version doesn't have it, it waits. If nobody can tell, the API says so
  in `replaced`.
- **`wtc log --env prod` could still list a promotion twice**, if its pull request was for
  staging as well.
- **The change failure rate is that of production.** Insights and `wtc dora` mixed in dev and
  staging, whose many deploys made it look much better than it was. The same goes for the
  time to recover and the numbers per team, and for the deploys a week on the page of a
  service. They now name the environment that they are about. See `docs/setup/dora.md`.
- **The handoff doesn't call a service new that wtc only hadn't heard of yet.** In its first
  days, it said "new here" and "never deployed to prod before" about all of them.
- **`wtc changes` and the board have pull requests that changed only the configuration**, such
  as a memory limit, once they are deployed. They were left out unless wtc had also heard of a
  push or a build of the same commit.
- **`wtc where` finds the version that ran before the first promotion** that wtc heard of. It
  said that nothing was recorded about it, although `wtc diff` showed it. All views now work
  out in the same way which commit a deploy brought.
- **A large ledger could take more memory than the chart allows** when several people opened
  the portal at once. Only two of the queries that read a whole period run at a time now.
  With 40,000 events, 24 of them at once got the container killed at the chart's 256 MB. Now
  all are answered, the last after about 4 seconds.
- **A Flux source that failed counted as a failed deploy**, also in DORA, and stayed in the
  handoff although it worked again seconds later. It deploys nothing, so it is a `reconcile`
  now, as is its recovery. If a notification for failed deploys told you about sources, use
  `kind: overdue` for that.
- **`wtc where` said that an environment had applied a commit, which changed nothing there**,
  when Flux had only fetched it. Fetched commits aren't stored any more.
- Flux objects that only fetch charts, pass commits on or update image tags are no services:
  not in the list of new ones in the handoff, nor in the filters, nor among those without an
  owner.
- **An image automation that failed was a failed push for good**: wtc said nothing when it
  worked again without anything to push. Both are a `reconcile` now. If a notification for
  failed pushes told you about it, use `kind: overdue` for that.
- What `wtc overdue` and Slack say about a Flux object now names its environment.
- **A commit that only changes Flux's image automation or its alerts is no deploy.** It is a
  `config_change`, as for sources. A commit that only changes a Crossplane `Bucket` is one: it
  was taken for a source of Flux, which has a kind of the same name.
- **A Kustomization that stays unhealthy for over 10 minutes is one failed deploy.** Kubernetes
  gives up on a rollout then and Flux words the failure differently, so the next commit
  counted as another one.
- A commit message such as `auth-token: fix login` lost its verb, since that looked like the
  value of a secret.
- **Titles of Flux objects and Argo CD applications whose names end in `token` or `secret`**
  said `[REDACTED]` instead of what happened to them.
- **`storage.dsn` without `storage.backend` is an error.** wtc ignored the address and wrote
  everything to a SQLite file.
- **`wtc where` says when a newer version replaced a commit**, and counts the delay to its
  first arrival. If the version was undone and came back, it used to count to the return.
- **The last version without alerts is an image tag**, not a commit of the manifests that
  nobody could deploy.
- An alert keeps its title when it resolves. Alertmanager's text for that has the last
  value, which is below the threshold by then.
- `wtc init flux --cluster staging` suggests a rule for `staging`. It always said `prod`.
- **wtc notices when Flux undoes a hotfix minutes after a bad deploy.** Flux says nothing
  about that, since it already sent the same message within the last 5 minutes. wtc went on
  saying that the hotfix runs, and named the hotfix as the likely cause of the next alert.
  `wtc wrap` now finds out which Kustomization applies the workload, and the end of its next
  reconcile is recorded as a deploy. See `docs/setup/flux.md`.
- **A pull request that releases a version is no longer a change of its own.** `wtc changes`
  and the board listed its commit as "in progress" for good, next to the change that it
  released. The same goes for the commits of Flux's image automation.
- **A merged pull request is listed once.** `wtc log`, `around`, `blast`, `handoff` and the
  activity chart had it twice, as a merge and as a commit. `--kind push` still lists all
  commits.
- **An alert counts against one deploy in DORA.** It counted against every deploy in the
  environment within the hour before, even if it named the service. See
  `docs/setup/dora.md`.
- **After a rollback, wtc says what really runs.** It only looked at deploys, so `wtc diff`,
  the board, `wtc pending` and the metrics went on showing the version that somebody had
  rolled back from. `wtc where`, `wtc changes` and the portal now say where a change was
  rolled back, and since when. DORA counts a rollback against the deploy of that service,
  not against others in the environment.
- **`wtc wrap -- helm rollback` is a rollback.** It was recorded as a manual change without a
  service.
- **`wtc wrap` knows which images a Helm release runs**, also when the tag is in a values
  file or the release was rolled back. It asks Helm after the command. Before, two
  environments with different tags of `./chart` were "in sync". A failed upgrade says why.
  See `docs/setup/wrap.md`.
- `helm upgrade --dry-run` is no longer recorded as a deploy.
- **wtc puts what somebody did by hand and what Flux did together.** Flux names its cluster
  and its own object, and `wtc wrap` doesn't, so wtc took a rollback with Helm and the
  deploy by Flux before it for two different things. `wtc where`, `changes`, `show`,
  `handoff`, `blast` and the metrics now know that one follows the other, and the portal's
  timeline no longer says that the clusters differ.
- **After Flux undoes a deploy by hand, wtc says that Flux's version runs again.** It only
  did the first time, and never for a HelmRelease with drift detection. See
  `docs/setup/flux.md`.
- **A merged revert is a merge**, not a rollback: nothing has changed yet where the service
  runs. It still counts for the change failure rate.
- `wtc diff` compares all images of a deploy that lists several, not only the first.
- Titles with `<`, `>` or `&` come out right in the Slack digest.
- Retention keeps alerts that still fire.
- "Did you mean" takes two swapped letters for one mistake, so it suggests `prod` for `pord`.
- **Retention keeps what still runs.** `retention.keep` deleted the last deploy of every
  service that hadn't been deployed for that long, and `wtc diff`, the board and the metrics
  then said that it didn't run there. It now also keeps what is still broken, and the pull
  requests that tell which image a deploy brought. `wtc pending` and `wtc show` say when
  changes between two versions are deleted already. See `docs/setup/retention.md`.
- `wtc diff`, `wtc dora` and `wtc blast` write long durations as `90 days`, not `2160h0m0s`.
- **A GitHub repo without any commits is no longer reported as failing.** GitHub answers with
  an error when asked for its commits.
- The Helm chart's ServiceMonitor keeps the `service` label of wtc's metrics. The Prometheus
  Operator replaced it with the name of the Kubernetes Service.
- **Secrets are redacted even if a rule fails.** A rule whose template failed for an event,
  such as one with an invalid pattern in `regexReplace`, made wtc store the payload as it
  arrived.
- **Passwords for MySQL are redacted** in `mysql -psecret`, `MYSQL_PWD=secret` and the
  address `user:secret@tcp(host)/db` that Go programs take.
- Saving rules in the portal no longer detaches unchanged tag patterns from the config file.
- **The pollers respect GitHub's and GitLab's limits.** They went on asking and failing.
  Now they wait for as long as the API says, go on with the repo they stopped at, and don't
  store a merge without its image tags because of it. `wtc doctor` and the new metric
  `wtc_poll_requests_remaining` tell.
- **HelmReleases whose chart comes from git have the right commit.** With
  `reconcileStrategy: Revision`, an upgrade that only brought another chart was listed with
  an old commit of the release's manifests, and `wtc where` didn't find the chart's. Now it
  finds both, `wtc show` and `pending` list what changed in the chart, and `diff` no longer
  calls two environments different that only have the same chart version from another commit
  and run the same image. See `docs/setup/flux.md`.
- **A fix is no longer listed as failed because it landed during a retry.** The attempt that
  was still under way failed for the version before, but was recorded with the commit of the
  fix.
- Flux objects whose source is pinned to a commit have that commit, and `wtc where` finds
  them.
- With more than 500 previews, `prod` and `staging` no longer vanish from the portal's
  lists of environments.

### Added

- **`wtc show <alert>` names the likely cause** and the last version without alerts, as the
  Slack message does.
- **GitHub Enterprise**, on your own server or with data residency: set
  `sources.github.base_url` or `WTC_GH_BASE_URL`. See `docs/setup/github-poller.md`.
- **`wtc wrap` warns when Flux will undo a `kubectl set image` or `rollout undo`.** It says
  how soon, and which command keeps that from happening. See `docs/setup/wrap.md`.
- **`wtc wrap` says who ran the command.** In GitHub Actions and GitLab CI that is who
  started the pipeline, and on your own machine your login name. It names nobody for
  scheduled pipelines, in containers or for `root`. `--actor` and the new variable
  `WTC_ACTOR` set another name, or none if they are empty. See `docs/setup/wrap.md`.
- `WTC_ACTOR` also sets who `wtc record` and `wtc gone` name.
- **`wtc wrap` understands `kubectl set image` and `kubectl rollout undo`.** The quick fixes
  of an incident are now a deploy and a rollback of the workload, so `wtc diff`, `where` and
  the board know what runs. wtc asks kubectl for the images afterwards and keeps only their
  names. A command that changed nothing stays out of the log, and a failed one says why.
  `wtc log --source kubectl` lists everything that was done with kubectl through `wtc wrap`.
  See `docs/setup/wrap.md`.
- `wtc wrap --cluster` says on which cluster of an environment a command ran.
- **`wtc gone` says that an environment, a cluster or a service is gone.** Nobody reports a
  cluster that was switched off, so what ran there counted as running for good.
  `wtc gone --cluster eks-1` lists what that means, and `--yes` records it as one entry.
  The portal no longer has a column for an environment that is gone. See
  `docs/setup/retention.md`.
- **Prometheus learns about your platform**, not only about wtc: which version runs where,
  whether the latest deploy failed, what waits to be promoted and since when, what is
  overdue, the four DORA metrics per environment, and a counter of all changes with their
  outcome and duration. See `docs/setup/metrics.md`, which has queries and alerts.
- **Two Grafana dashboards and 14 alert rules** come with the Helm chart
  (`metrics.dashboards` and `metrics.prometheusRule`), and as files for everybody else.
  wtc doesn't record these alerts when Alertmanager sends them back, since they would count
  as incidents in DORA.
- **`wtc pending` marks the changes that bring a database migration**, with its name, and so
  do `wtc show`, the Markdown for the promotion PR, the portal and the `about_to_ship` tool.
  It knows the folders and file names of about 20 tools, `migration_files` adds others, and
  it works for changes that were recorded before. Going back to an older version says that
  migrations stay. See `docs/setup/pending.md`.
- `/ingest/generic` takes the `files` that a merge or push changed.
- **More metrics about wtc itself**: refused deliveries, repos that a poller can't read,
  what `wtc doctor` finds, how long writes to the database take and how many wait or
  fail, its connections, the notification queue, and the prune job.
- **Database migrations are in the log.** `wtc wrap -- flyway migrate` records a
  `schema_change` that names the migrations. wtc knows 16 tools, among them Liquibase,
  goose, Alembic, Django, Rails, Prisma and Entity Framework. A run with nothing to do stays
  out of the log, and neither arguments nor output are stored. `wtc blast` and the cause
  next to an alert count it like a deploy. See `docs/setup/schema-changes.md`.
- The portal marks a failed change on the timeline also when it isn't a deploy.
- `wtc wrap --kind` says what a command is that wtc doesn't recognize.
- **The Helm chart can trust another CA**: `ca.secret` or `ca.configMap` names the
  certificate of a private CA or of RDS. With it, wtc can check who the database server is.
  It is for GitLab and GitHub Enterprise with a private CA, too.
- **The ledger can be in MySQL or MariaDB**, besides SQLite and Postgres: set
  `storage.backend: mysql` for either and `storage.dsn` to the address of the database.
  `wtc migrate` copies an existing SQLite ledger there, and the Helm chart takes a database
  of your own. See `docs/setup/databases.md`.
- **`wtc config check <file>` and *See what changes* in the portal** show what a set of rules
  would change about the stored events, before anything is saved.
- **`wtc doctor` and the portal find services that have another name in their repo**, such
  as a Kustomization `shop` from the repo `shop-frontend`, and give the rule that joins
  them.
- **`wtc doctor` and the portal name services that run in several namespaces** and overwrite
  each other in one environment.
- **`wtc where` and the portal say when a deploy was removed again.**
- The annotation `event.toolkit.fluxcd.io/commit` on a HelmRelease or Kustomization tells
  wtc which commit of the application it runs, in `where`, `diff`, `pending`, `overdue`
  and DORA.
- Rules and `sources.flux.scope` can match `change_request`, and `wtc init flux` has
  `--skip-namespace`.
- **`wtc init flux` writes the Flux Alert for all namespaces** that have Flux objects,
  from what `kubectl get ks,hr -A -o json` prints. Flux has no wildcard for namespaces, and
  wtc hears nothing of one that isn't listed. `--check` lists what an Alert leaves out.
- **`wtc doctor` and the portal name the Flux objects that never report**, although a
  Kustomization changed them.
- **`wtc show`, the portal and the API list the objects that Flux changed.**
- **wtc finds the commit in more image tags by itself**: `102-abc1234`, `main-abc1234`,
  `main-abc1234-1700000000`, `1.4.2-14-gabc1234` and a sha alone. It used to know only
  `sha-abc1234` and `1.4.2-abc1234`, and took a date behind a version for a commit.
  `tag_patterns` now adds to that and no longer replaces it.
- Environments called `tst`, `stg`, `acc`, `prd` or `live` have a place in the promotion
  order without `env_order`.
- **Flux deploys from OCI artifacts know their git commit**, and so do the HelmReleases
  in them. `wtc where`, `pending`, `overdue` and the image tags in `diff` now work as with
  a git repository. It needs Flux 2.5 and the commit in the artifact, as
  `flux push artifact --revision` puts it there; `tag_patterns` can read your own format.
  See `docs/setup/flux.md`.
- **Flux HelmReleases know their git commit and image tag.** Two environments with the same
  chart version and different image tags used to look the same: `wtc pending` had
  nothing to ship, `wtc where` found the commit nowhere, and `wtc overdue` said it was never
  deployed. wtc now takes the commit from the Kustomization that applied the release,
  without anything to set up. Where it isn't known, `diff` and `pending` say that the
  images aren't. It starts when the manifest of a HelmRelease first changes after the
  update.
- **More ways to write an image version are recognised in pull requests**: `image:` lines
  of plain manifests, and digests, alone or with a tag. Images of databases and sidecars
  are left out.
- **One file can hold the image tags of several environments and services.** An image
  pattern with a `path`, such as `{env}.image.tag` or
  `spec.generators[].list.elements[env={env}].tag`, says where in a YAML or JSON file they
  are, and a `regex` can have groups named `env` and `service`. `names` translates names
  like `production`. Before, all tags in such a file had one environment at most, and
  `wtc diff` said `same commit`. See `docs/setup/flux.md`.
- **The pollers ask GitHub and GitLab less often**: the files of a merged pull request are
  fetched once, and no longer on every round while the pull request is among the latest.
- **`image_patterns` teaches wtc your own**, by key (`imageTag`, `API_VERSION`) or by regex,
  in any kind of file. They can be edited on the portal's Configuration page, too. See
  `docs/setup/flux.md`.
- **A pull request that changes several environments or services** gives each of them its
  own image tag in `wtc diff`, `where`, `pending`, `overdue`, DORA and the portal. The
  path rules now run for every file that sets a tag. Only the first match counted
  before, and environments fell back to `same commit`. Pull requests recorded earlier
  stay as they are.
- **`wtc doctor` and the portal say which sources don't get through, and why**: a poller
  whose token is wrong, deliveries refused because of a wrong key, and sources that are
  set up but have sent nothing yet. All of these used to look like a source that isn't
  there. The API has them as `poll_failures`, `refused` and `waiting`.
- **The portal works through `kubectl port-forward`**, without an ingress. Its container
  passes `/api` on to `WTC_API_UPSTREAM`, which the chart sets.
- **`wtc show <event-id>` says why something failed**, in the source's own words, which
  version worked there before, whether anything has worked since, and which pull
  requests a deploy brought. The portal shows the same at the top of a change and an
  event, and the API has it at `GET /api/events/{id}`. `wtc show <Tab>` lists the newest
  events.
- **Slack messages about failures say why** and name the last version that worked.
  Error messages can hold internal details: `omit_reason: true` on a sink leaves them
  out of that channel.
- `wtc record --reason` records why something failed. The Argo CD template now sends the
  reason, too; add its `message` line to a template you applied earlier.
- **Tab completes the names in your ledger**: environments, services, people, sources
  and more, in filters and in `wtc diff` and `wtc pending`. It used to offer file names.
  Set it up with `wtc completion zsh` (or bash, fish, powershell); see the README.
- **`wtc blast <Tab>` lists the newest alerts** with their time, env and title, so
  there is no id to look up first. `wtc around` does the same, and `wtc explain` lists
  the newest events.
- `wtc doctor` and the portal say which source sent events dated in the future, with
  the title and time of the latest one.
- **A new installation shows how to connect the first source** instead of empty pages,
  says which ones are set up already, and switches to the Board when something arrives.
- **The CLI says what went wrong and what to do.** A name the ledger has never seen
  gets a hint (`no environment is called "prdo"; did you mean prod?`), an empty server
  points to `wtc doctor` and `wtc demo`, and a missing or wrong token names
  `WTC_API_TOKEN`. Hints go to stderr and are left out with `--json`.
- **`wtc log` and `wtc export` filter by `--source` and `--actor`**, `wtc export` also
  by `--cluster` and `--owner`, and `wtc changes` by `--env`, `--cluster`, `--service`
  and `--owner`.
- `--since`, `--until` and `--at` also take `today`, `yesterday`, `2026-07-01` and
  `"2026-07-01 09:30"`, in local time.
- **`wtc overdue` lists what should have happened by now and didn't**: promotions
  that were merged and never deployed, runs that never finished, versions that wait
  longer than usual for the next environment, and sources that went quiet. It learns
  what is usual from the last 30 days, so there is nothing to set up. The Board shows
  it under the open alerts, the API has `GET /api/v1/overdue`, `wtc mcp` an `overdue`
  tool, and a notification with `kind: overdue` sends each one to Slack or a webhook.
  See [docs/setup/overdue.md](docs/setup/overdue.md).
- **`wtc pending staging prod` lists what a promotion would ship.** Per service: the
  merged pull requests and their authors, how long the new version has been in
  staging, and the alerts and failures it had. `--markdown` makes it ready to paste
  into the promotion PR. The portal's Diff page shows the same list, the API has
  `GET /api/v1/pending`, and `wtc mcp` a new `about_to_ship` tool. See
  [docs/setup/pending.md](docs/setup/pending.md).
- **Alerts name their likely cause.** When an alert starts firing, the Slack message
  says which change probably set it off, who made it and which version last ran
  without alerts. Webhooks get the same in a new `cause` field, and Grafana
  annotations get the cause. `wtc blast`, the portal's Investigate view and `wtc mcp`
  show the last version without alerts, too.
- **`server.portal_url`** (`WTC_PORTAL_URL`) adds an Investigate link to those
  messages.
- **`wtc mcp` lets AI assistants ask wtc questions.** Claude Code, Cursor and
  others can ask what changed, where a commit is, how environments differ, what
  waits for prod and what probably caused an alert. It can only look. See
  [docs/setup/mcp.md](docs/setup/mcp.md).
- **Read-only tokens.** Tokens in `auth.read_tokens` (or `WTC_READ_TOKEN`) can see
  everything but not change rules, post events or download a backup. The portal
  leaves out its Edit buttons for them. In the Helm chart,
  `metrics.serviceMonitor.tokenKey` lets Prometheus use one.
- **A live demo at [wtc.migueljfsc.dev](https://wtc.migueljfsc.dev).** The portal
  and the real server run in the visitor's browser on made-up data, so there is
  nothing to install or sign in to.
- **`GET /api/v1/changesets` says where each change stands per environment.** New
  `stages` (env, status, time and link of its latest deploy) and `build` fields;
  existing fields are unchanged. When an environment has several clusters or
  services, one that is still failing is what shows. `wtc changes --json`
  includes both.
- **The portal opens on a promotion board.** One row per commit shows how far it
  has got, grouped into what waits for prod, what stopped, what reached it and
  what a newer change replaced. Alerts that are still firing stay on top whatever
  the time range is. Selecting a change shows its journey and the alerts that
  followed it.
- **The Timeline shows what was deployed when.** Above the event list, every
  service has a line with a dot per deploy, its commit title and the alerts that
  fired, one environment at a time. Drag to zoom, open a service to see its other
  environments and clusters, or point at a dot to find its event.
- **Investigating an alert opens the Timeline** from 8 hours before it began, with
  the likely causes numbered on the lines and in the list. For an alert that has
  resolved, causes now come from before it began, not from before it ended.
- **The Services page shows a service's whole story**: deploys and alerts on a
  time axis per environment, how long changes take from build to prod, what is
  waiting, recent alerts and the people behind its changes.
- **Filters narrow each other.** The order is now Owner, Repo, Service; choosing
  an owner or repo leaves only the repos and services that belong to it. Insights
  and Diff now follow the Repo filter too. `GET /api/v1/facets` returns the
  combinations in a new `links` field.
- **`env_order` sets the promotion order.** The portal sorts environments by it and
  treats the last one as where changes are heading. Only needed when yours aren't
  called dev, staging, prod or similar.
- **`wtc demo` tells a fuller story**: real-looking commit titles, a failed
  rollout, a change stuck before prod and an alert that came and went.
- **⌘K (Ctrl+K) search in the portal** finds services, changes and pages, and
  traces any commit or image tag.

### Changed

- **The Helm chart's ingress also routes `/ingest` and `/feed` to wtc.** Webhooks and
  Flux or Argo CD in other clusters were told to use that address, but the portal
  answered them with a 405. Every source there needs its key or token, and one that isn't
  configured is refused. `ingress.ingest: false` keeps `/ingest` inside the cluster.
- **The Helm chart installs fixed releases** of wtc and the portal instead of `latest`,
  so an upgrade of the chart upgrades both. `image.tag` and `ui.image.tag` still choose
  others.
- `docs/setup/flux-provider.yaml` uses the `v1` notification API of Flux 2.10; it says
  what to change for an older Flux. The guides all use the namespace `wtc`.
- **The portal's filter bar only has the filters the page uses.** Diff asks for a
  moment (Now, or In the past) instead of a period. Filters set elsewhere are kept for
  the next page.
- Diff lists the services that differ first, those behind in prod at the top. Long
  lists on Diff and the Board start with 20 entries, and the rest is one click away.
- Insights explains why the change failure rate is higher than the share of failed
  deploys.
- `wtc log` and `wtc export` refuse a `--kind` or `--status` that doesn't exist, and
  commands refuse arguments they used to ignore, such as `wtc log prod`.
- `wtc changes` lists at most three services per change; `--json` has all of them.
- **Large answers are compressed.** The API sends JSON gzipped to clients that accept
  it, which makes the Board's data about 13 times smaller.
- The Board and `wtc changes` show the title and author of the pull request a
  change came from, not only the build's title and who deployed it. The title of the
  pull request that promoted it no longer hides it.
- **The portal has a new look and a new logo.** Color now shows how recent a
  change is, hot to cold from yellow to blue, on one fixed scale across every
  page. Red is reserved for open alerts and failures.
- Navigation moved to a top bar that also works on phones, and every page fits a
  phone screen without sideways scrolling.
- Diff and Services draw one bar across environments that run the same version,
  so whatever is behind stands out.
- The Timeline list starts with the deploys and other changes of one environment,
  grouped by day. One button adds builds and the other environments; a search or
  filter looks through everything.
- The board replaces the Changes and Where pages; their links still work. The
  dashboard is now called Insights and starts with your environments in promotion
  order.
- **One setting decides which environments are short-lived.**
  `retention.ephemeral_env_pattern` (default `pr-*`) now also decides what the
  env matrix and the portal leave out, and applies with retention off too.
- **Faster over long windows.** `diff`, the env matrix, DORA and changesets no
  longer load raw payloads: 10 to 18 times faster over 20,000 events.
- **`GET /api/v1/stream` sends an event again when its status changes**, so a
  running deploy turns green or red in the portal without a reload.
- **The chart drops privileges the pods don't need**: no Linux capabilities, no
  privilege escalation and no cluster API token for wtc. New values
  `podSecurityContext` and `securityContext`; running as another user stays
  opt-in, because existing volumes belong to root.
- wtc and the portal send basic security headers, so other sites can no longer
  show them in a frame. The portal image also compresses its responses.
- `GET /api/v1/feed` takes the same filters as `/events`. CSV exports have an
  `owner` column at the end.
- `wtc handoff --json` lists failures without their raw payload.
- **`infra_path` is gone** from the GitHub and GitLab settings. It never had any
  effect. Configs that still set it keep loading.

### Fixed

- **Manifests from an OCI registry are compared by digest.** `wtc diff` reported drift when
  staging and prod followed different tags of the same artifact. The portal did the
  opposite: it showed two versions as one when both had the same tag, like `latest`.
- `wtc diff` shortens digests, which made its table too wide to read.
- **Services of a deleted Argo CD app still counted as running.** Deleting an app together
  with its resources is now a `removal`. **Update your template** as in
  [argocd.md](docs/setup/argocd.md#updating-an-older-template); your subscriptions can stay
  as they are, and `wtc doctor` reminds you until it is done.
- The portal's timeline tells apart the Argo CD apps and Kustomizations that make up one
  service when one of them is removed.
- **Uninstalled services still counted as running.** `wtc diff`, `pending`, `overdue` and the
  portal kept showing the last version. An uninstalled Flux HelmRelease and a deleted
  Kustomization are now events of their own kind, `removal`, and so is
  `wtc wrap -- helm uninstall`. Uninstalls recorded earlier are converted. DORA no longer
  counts them as deployments, and when Flux cleans up after a failed install, `wtc show`
  no longer says that the service has worked since. Notifications that match
  `kind: deploy` don't include uninstalls any more; add one for `kind: removal`.
- **`wtc log --env prod` missed pull requests that change prod and another environment
  together.** They were listed under the first one that matched only. Now the CLI, the
  portal, the feed, notifications and `wtc blast` find them under every environment,
  service, cluster and owner they change, with or without an image tag. The API and
  the export have them in a new `places` field. Pull requests recorded earlier stay as
  they are.
- With both the webhook and the poller on, a merged pull request that sets no image tag
  still had no environment.
- With both the webhook and the poller on, merged pull requests never got the
  environment, service and image tags that only the poller can read.
- `wtc where` listed an environment that had only got the manifests of another one's
  promotion, if the tag it ran holds no commit, such as `bootstrap` or `1.4.0`.
- **`wtc dora` and the portal count new versions, not every commit Flux or Argo CD
  applies.** In a repo with the overlays of all environments, a change to dev counted as a
  deploy to prod as well, so there were too many deploys and the failure rate was off. Now
  one counts when it brings another image, or another commit where the image isn't known.
  **Your numbers will change**; `wtc dora` says how many reports it left out. Changes to
  configuration alone no longer count. See [dora.md](docs/setup/dora.md).
- **`wtc diff` compares the images, not only the commit Flux applied.** In a repo with the
  overlays of all environments, every environment applies every commit, so staging and
  prod looked in sync while they ran different images. wtc now looks up the tag in the
  pull request or automation push that set it, also for `wtc where`, `pending`,
  `changes`, `overdue`, lead time and the portal. Where it can't tell, it says
  `same commit` or `same chart`. Your rules must give those pull requests an environment
  and a service, see [flux.md](docs/setup/flux.md#which-image-an-environment-runs).
- **Clusters of one environment that run different versions show up** in `wtc diff` and
  the portal. Only the latest deploy of any of them counted before.
- `wtc doctor` and the portal's Configuration page name clusters that a rule expects and
  that never sent anything, and the cluster of events without an environment.
- `wtc where` finds a promotion that Flux applied together with the next commit, and
  lists the merge of a commit that hasn't been deployed yet instead of saying that
  nothing is recorded.
- `wtc pending` names the version of a Helm chart. It was empty.
- The Flux guide covers certificates from your own CA and what gets lost while wtc is
  down.
- **Flux deploys that bring back an earlier state are recorded.** After a failed health
  check, wtc went on saying that nothing had worked since, although the app had recovered
  on the same commit. A rollback to an earlier commit was missing, too, so `wtc diff` and
  the portal showed the version before it. What changed before this release can't be
  recovered, but the next reconcile records the current state.
- **Every Helm upgrade by Flux is recorded.** Upgrades that only changed values, such as
  the image tag, were taken for repeats, and so was going back to an earlier chart version.
- Flux image automation is recorded when it pushes a commit, as a push. It used to appear
  as a deploy, once, when there was nothing to update.
- **wtc no longer reports commits as deployed that Argo CD never synced.** Its
  notifications name the commit Argo CD wants, which for an app that is synced by hand can
  be one nobody has deployed yet. The template now also sends the commit that was synced.
  **Update your template** as in [argocd.md](docs/setup/argocd.md#updating-an-older-template):
  until then wtc leaves out a commit it can't be sure of, and `wtc doctor` says so. Entries
  already recorded stay as they are.
- The first sync of a new Argo CD app no longer leaves a second entry that never finishes,
  and an app with several sources has its commit.
- The Argo CD guide adds to the notifications you already have. Applying the template used
  to be able to delete them. Its triggers have names of their own now.
- `helm upgrade` restarts wtc after a change to a Secret it reads. It used to go on with
  the old value.
- `wtc doctor` called events of the last half hour "0s" old.
- `wtc changes` says where a change stands now, such as `failed in prod` or `build
  failed`. A deploy that worked on a second try is no longer listed as failed.
- `wtc where` and the portal pair a Helm or `wtc wrap` deploy with the pull request that
  promoted it to that environment. They showed the original one, and counted the time
  since then.
- The portal's change panel no longer lists alerts on other services after a deploy.
- `wtc where` and `wtc changes` list environments in promotion order.
- **`wtc doctor` only warns about real problems.** Builds, merges and pushes normally
  have no environment and no longer count as unmapped, in `wtc handoff` and the Slack
  digest neither. The wrong-clock warning also counted late deliveries and every run
  longer than ten minutes; it now counts events dated in the future. A sender whose
  clock runs behind looks like a late delivery and is no longer reported.
- **Speed on large ledgers.** `wtc pending` and the Diff page's list of what a
  promotion ships took a minute with 300 services and 200,000 events, and now take
  half a second. Queries for one service no longer read those of all the others. The
  first start after the update takes a few seconds longer on a large SQLite ledger.
- A client that leaves before its answer is ready is no longer logged as an error.
- **The GitHub and GitLab pollers lost events after a busy period or on a first
  sync.** Only the newest page was read before moving on. Every page is read now.
  Runs that take over an hour also get their outcome, a commit dated in the
  future no longer stops polling, and image bumps with a trailing comment are
  found. Events missed before this fix are not fetched again.
- **More secrets are redacted before storage**: `DB_PASSWORD=`, `client_secret`,
  `--password x`, `user:pass@` in URLs, and GitLab, Slack and GitHub app tokens.
  Redacted JSON payloads stay valid JSON. Rows already stored are not changed.
- **Slack and webhook addresses no longer appear in the log** when a digest or
  notification fails to send.
- **`wtc wrap` could hang or lose the outcome.** Plain lines in terraform's
  `-json` output blocked the command, Ctrl-C ended wtc before it reported, SIGTERM
  never reached the command, and an unreachable server could hold it up for 30s.
- **`wtc backup` failed in the container image**, which has no temp directory. The
  snapshot is now written next to the ledger.
- **Handoff and the Slack digest stopped at 1,000 events** and dropped the oldest.
  They now count the whole window.
- Notifications were lost when a sender hung up early.
- A Flux or Argo CD event that failed to store blocked its own retry.
- An export that broke off looked like a complete file. The download now fails.
- Two rule edits at once could leave a different set running than the one stored.
- Open live streams held up a shutdown for 10 seconds.
- Storage failures answered 404 or 400. They are now 500.
- A webhook mapping that renders an unknown kind or status answers 422 with the
  value and shows up in `wtc doctor`. It was a 500 that said "storage error".
- **The built-in timeline page linked any address an event carried**, including
  `javascript:` ones, which could have read the API token. It only links http and
  https now.
- The portal returns to sign-in when its token stops working, loads what it missed
  while disconnected, and says when resetting the rules fails.
- **`wtc blast` and `wtc around` looked back from when a resolved alert ended.**
  A deploy made while it was firing, even the fix, could be ranked as the cause.
  They now look back from when it began. The other way round, `wtc blast` on a
  deploy lists the alerts that began after it, however long they lasted.
- **Change failure rate counted alerts from when they ended.** A deploy made
  while an alert was already firing could count as failed, and one followed by a
  long alert could count as fine. Alerts now count from when they began, so past
  figures can change in either direction. Time to recover is unaffected.
- **Portal filters were lost when switching pages.** Environment, service and
  time range now stay in place.
- **New events never appeared in the timeline until a reload.** The live refresh
  kept asking for a window that ended when the page was opened. Changes, delivery
  metrics and Where now refresh live too.
- **Rules and tag patterns couldn't be saved or reset from a portal on another
  origin.** The CORS preflight allowed only GET and POST; it now also allows the
  PUT and DELETE those actions use. Only origins in `allowed_origins` are
  affected, and the API token is still required.
- **The scope bar's custom range end was ignored on Dashboard and Changes.** Both
  pages sent only `since`, so a custom window ending in the past silently
  reported everything up to now. `until` is now threaded into
  `/stats/activity`, `/stats/deploys`, `/dora` and `/changesets` (which all
  already accepted it). Preset ranges still omit it — they end "now", which is
  the server default — so their cache keys are unchanged.
- **argocd events carried the raw clone URL in `repo`.** They landed as
  `https://github.com/org/app.git` while github/gitlab report `org/app`, so one
  codebase split into two facet entries and a repo filter never joined an Argo
  deploy to the build that produced it. The argocd normalizer now reduces
  `repoURL` to the same `owner/name` slug (https, `ssh://`, and scp-style
  `git@host:path`, with any embedded credentials dropped). `Facts.Repo` keeps
  the raw URL, so rules matching on it are unaffected. New events only.
- **Glob patterns containing non-ASCII characters never matched.** Both glob
  compilers (`normalize.CompileGlob`, backing rule matching, poller repo scope
  and notification subscriptions, and retention's ephemeral-env pattern on
  postgres) converted each pattern *byte* to a rune and re-encoded it, mangling
  every multi-byte UTF-8 sequence into mojibake.
- **`GET /api/v1/export` ignored the `owner` and `ref` filters** despite
  documenting that its filters mirror `/events`.

### Added — cluster as a first-class facet

- **`cluster` facet** — the deploy cluster is now a filterable dimension
  everywhere env is: the scope bar, timeline, changes, DORA/dashboard scope,
  `GET /api/v1/facets` (new `clusters[]`), `wtc log --cluster <name>`, and
  free-text search. An env is a logical grouping, so **many clusters per env**
  (`dev` + `tools` + `ci` all mapped to `dev`) aggregate as one env while each
  cluster stays sliceable. Changesets carry `clusters[]` (clusters a sha
  reached). No migration — the `cluster` column already existed; this exposes
  it. `diff`/matrix stay env-axis and are unaffected.
- **Argo-per-env instance identity** — teams running one Argo CD per env can set
  a static `cluster` label in the notification template (Argo can't emit its own
  destination identity — its "cluster" is a server URL). It flows to
  `Event.cluster` and the rule facts, enabling a `cluster → env` fallback for
  apps without an `env` label: `match: {source: argocd, cluster: argo-dev} →
  set: {env: dev}`. Single-Argo installs leave it unset and are unchanged.
  Docs: `docs/setup/multi-cluster.md`, `docs/setup/argocd.md`.

### Added — DORA: lead time

- **Lead time per environment** completes the DORA set. For each change (events
  grouped by the app commit sha they carry — the same tag↔sha join `wtc where`
  performs), wtc measures from when it first entered the pipeline (earliest
  `build`/`merge`/`push`) to its first succeeded deploy in each env, and reports
  the **median** and **p90**. Pipeline lead time, not literal
  first-commit→deploy (that needs commit-time enrichment); windowed like the
  rest of DORA.
- **Surfaces** — `lead_time[]` on `GET /api/v1/dora`; a `LEAD TIME` table in
  `wtc dora`; a *Lead time (to prod)* headline tile and a per-env `lead time`
  column in the dashboard's Delivery-quality section. Docs: `docs/setup/dora.md`.

### Added — awareness: notifications + Atom feed (P21)

- **`notifications:` config** — subscriptions over the ledger:
  `match: {env, service, repo, kind, status}` globs (the `rules[].match`
  dialect) → `sink: {type: slack | webhook | grafana-annotation}`. Fires on
  **new events** and on **status transitions** — a deploy's row upserting
  `started → failed` fires a `status: failed` subscription — and never on a
  redelivery that changes nothing: the rank-guarded upsert makes
  (event id, status) naturally idempotent. Matching runs against the
  post-merge row, so a completion that omits env still matches `env: prod`.
- **Sinks** — `slack` (mrkdwn line per event), generic `webhook`
  (JSON `{notification, transition, event}`, optional bearer token), and
  `grafana-annotation` (POST `/api/annotations` so deploys overlay
  dashboards; round-trip captured live against Grafana 11.3.0, fixtures in
  `testdata/grafana/`). Sink URLs/tokens masked in `wtc config`.
- **Delivery** — bounded queue off the ingest path (ingest never blocks),
  at-least-once with 4 attempts (1s/4s/16s backoff) then drop;
  `wtc_notify_{sent,failed,dropped}_total` counters
  (`reason=queue_full|retries_exhausted`). Best-effort in-memory v1; durable
  outbox is the documented stretch.
- **`GET /feed`** — read-only Atom feed for pull-based subscribers
  (env/service/repo/kind/status/source/limit filters). api_token accepted as
  `?token=` (feed readers can't set headers); entry ids carry the status so
  transitions surface as new entries. New `docs/setup/notifications.md`.

### Added — harden the record: `wtc export` / `wtc backup` / `wtc explain` (P22)

- **`wtc export`** — stream the filtered ledger for audit/analysis ("every
  prod change in Q3"): `--env/--service/--repo/--kind/--status/--source/
  --since/--until`, formats **csv** (flat columns, stable append-only order),
  **ndjson** (full events incl. payload + facts) and **json** (array).
  Streaming `GET /api/export` pages internally — large ranges never buffer.
- **`wtc backup <path>`** — consistent point-in-time snapshot of the sqlite
  ledger, taken with `VACUUM INTO` while serving (WAL-safe, compacted),
  streamed over `GET /api/backup` and written atomically client-side; works
  against a remote server (the CLI still never opens the DB). Postgres
  answers 501 — use `pg_dump` (documented). New `docs/setup/backup.md`
  (cron → object store, litestream sidecar, restore semantics) and
  `docs/setup/export.md`.
- **`wtc explain <event-id>`** — which rule set each of
  env/cluster/namespace/service/kind/actor: a first-writer-wins trace (rule
  index + match spec, "normalizer", or "unmatched") from replaying the
  **current** rules over the event's recorded ingest-time facts; divergence
  from the stored row (rules edited since ingest) is flagged, never hidden.
- **New `facts` column** (sqlite `0006` / postgres `0005`, nullable):
  `Engine.Apply` now records the redacted rule facts plus the pre-rules field
  snapshot on every engine-ingested event — facts are not reconstructible
  from stored payloads, so this is what makes explain honest. Rows ingested
  before the migration (or via generic/record/wrap, which never run the
  engine) report **"facts not recorded"** — no guessing. `wtc migrate`
  carries the column to postgres.

### Added — `wtc blast`: incident correlation (P20)

- **`wtc blast <alert-id|ts>`** ranks the changes in the window before an
  alert as suspects — "what changed before this broke?". The score is a
  fixed, documented, deterministic heuristic (never ML): recency 0–30 within
  the window, same env +30 (the hard signal), same service +20 (booster —
  alerts often lack a clean service, so it ranks, never filters), kind
  weight (+15 deploy/rollback/config_change … +2 build), +10 for a
  failed/degraded change right before the anchor. Each suspect carries a
  human-readable `why` breakdown.
- **Direction flips on the anchor**: `wtc blast <deploy-id>` lists the alerts
  that fired in the window *after* a change — "did my deploy cause noise?".
- Anchors: an event id or a bare RFC3339 instant; `--env`/`--service` set the
  scoring context for bare instants (without them the same-env signal is
  disabled — reported, never silently guessed). `--window` (default 2h),
  `--limit`, `--json`.
- New `GET /api/v1/blast` (in the OpenAPI contract); `/around` is unchanged.
- **Portal:** the alert drawer's panel is now **Likely causes** — the blast
  ranking with score chips and reasons on hover; suspects with a ref link
  into Where.
- Pure query layer: no schema change, no new dependencies.

### Added — `repo` dimension & timeline facet (monorepo support)

- **Events now carry a `repo` (owner/name)** — persisted and facetable. Filter
  the timeline (and `wtc log --repo`) by source repo, and see it on the event
  detail. Populated on source/CI rows (github/gitlab PR/push/build); stays empty
  for cluster-side events (flux/argo carry no source repo in their payloads).
- **Why:** in a monorepo, a source PR fans out to 0..N deploy units, so the
  single-valued `service` has no honest value for a cross-app change and reads
  as "serviceless". `repo` is the codebase lens (`service`/`env` stay the deploy
  lens): a cross-app PR is now findable by `repo` instead of silently blank.
  `service` still resolves per app on build/deploy rows and single-app PRs.
- `repo` is a raw source-side fact — the rules engine persists it verbatim
  (never inferred); a normalizer that already set it wins.
- Migration `0005`/`0004` (sqlite/postgres): `events.repo` + `idx_events_repo_ts`.
  New events only — existing rows keep `repo=''` until re-ingested by a poller.
- `wtc demo` seeds a monorepo (`acme/storefront`: apps `catalog`/`checkout`
  + a cross-app PR with no single service) alongside the single-service repos.
- Facet grouping (services nested under their repo) is a deliberate fast-follow.

### Added — multi-select timeline facets (incl. new source facet)

- **Every timeline facet is now multi-select** — source, env, service, kind,
  status, actor (OR within a facet, AND across facets). A new compact
  `MultiSelect` dropdown replaces the single-select dropdowns — searchable for
  high-cardinality facets (service/actor), no popover dependency, closes on
  outside-click/Escape.
- New **`source`** facet — filter by `github`/`gitlab`/`flux`/`argocd`/… or any
  mapping-webhook name; dynamic from the ledger (`/facets.sources`, so custom
  webhook sources appear).
- Backend: each `/events?<facet>=` takes a comma-separated OR-set
  (`<col> IN (…)`); `store.Filter` facet fields are now slices.
- Filter dropdowns size to their content (capped), and Clear/Save moved to the
  Timeline page header so selecting a facet no longer shifts the filter row.

### Added — Flux/ArgoCD ingest scope (allow/deny)

- **`sources.flux.scope` / `sources.argocd.scope`** — an ingest-time allow/deny
  list that keeps third-party reconciles/apps (cert-manager, external-dns,
  operator CRDs, …) out of the ledger, the push sources' analog of the
  GitHub/GitLab poller repo scope. Matches on **raw facts** — `namespace`,
  `object_name` (Flux involvedObject.name / Argo app), `object_kind`, `cluster`
  (Flux), `project` (Argo) — never inferred env/service, so the drop decision
  is deterministic. Globs use the shared `*`/`**` dialect.
- Semantics: **deny wins** over allow; empty `allow` ⇒ allow all; empty `deny`
  ⇒ deny none; fields within an entry are AND, entries are OR. Non-matching
  events are dropped before rules/storage (`202 {"status":"filtered"}`) and
  counted by `wtc_filtered_total{source}`. Bad patterns or all-empty entries
  fail `wtc serve` at config load. Surfaced in `wtc config` and the
  Configuration tab. Labels are intentionally out of scope — Flux events carry
  none and Argo's template exposes only `envLabel`.

### Changed — portal toolchain: React 19, Router 7, Tailwind 4, ESLint 10

- **Tailwind 3 → 4.** `tailwind.config.js` is gone; theme colours, radii and
  the `.dark` variant are declared CSS-first in `src/index.css` (`@theme
  inline`, `@custom-variant`), and the PostCSS plugin moved to the new
  `@tailwindcss/postcss` dep (`autoprefixer` dropped — v4 handles it). v4's
  Preflight no longer sets `button { cursor: pointer }`, `::placeholder`
  colour, or a default `border-color`, so `index.css` restores all three
  explicitly. Generated-utility diff against the v3 build is clean.
- **React 18 → 19, react-router-dom 6 → 7** — no source changes needed; the
  entry point already used `createRoot` and routing is all declarative.
- **eslint-plugin-react-hooks 5 → 7** added `set-state-in-effect`, which
  flagged the Where page resyncing its input from `?ref=` inside an effect.
  Now adjusted during render (previous-value compare), dropping a render pass.
- Go build and the embedded `web/` UI are untouched — `ui/` has its own
  toolchain by design.

### Changed — portal layout: service list, page width, filter comboboxes

- **Services tab** now uses a searchable master-detail layout (filter box +
  scrollable list on the left, detail on the right) instead of a wrapping wall
  of pills — scales to many services. Long names truncate with a tooltip.
- **Wider pages** — data-dense tabs (Dashboard, Timeline, Diff, Services,
  Configuration) widen to `max-w-7xl`; form tabs (Where, Settings) to
  `max-w-5xl`. Removes the large left/right gutters on wide screens.
- **Timeline filter comboboxes** are capped (`max-w-[11rem]`) and ellipsize
  overflowing option text, so a long service name no longer stretches the
  `service` select and reflows `actor` onto the next row.
- **Event drawer `ref`** is now a link to the Where page for that ref
  (`/where?ref=…`), closing the drawer on navigation.

### Fixed — Where dead-end on non-git-traceable diff cells

- Diff-matrix cells sourced from OCI artifacts (Flux `OCIRepository`, e.g.
  Crossplane composition modules) or Helm chart versions carry no git sha:
  their revision is a content digest (`name@sha256:…`) or a chart version, not
  a commit. The matrix previously linked every cell to **Where**, so clicking
  one dead-ended on a 400. Cells now link only when git-traceable (a git-sha
  `ref`, or an image tag embedding one via `tag_patterns`); the rest render as
  plain text with an explanatory tooltip.
- **`/api/where`** no longer 400s on an unresolvable ref. An OCI content
  digest, chart version, or typo now returns an empty journey with a note
  ("nothing to trace") — the CLI and portal explain instead of erroring; a
  remaining error is treated as an internal fault (500).

### Added — first-run backfill window + multi-cluster hub docs

- **`sources.github.backfill` / `sources.gitlab.backfill`** — the first-poll
  history window (default `24h`, unchanged behavior). Set `7d`/`30d`/etc. to
  seed a fresh install with more history; it affects only the first sweep of
  each repo/project (the watermark takes over after), at the cost of
  proportional pagination + PR-diff enrichment up front. Surfaced in the
  Configuration tab source cards and `wtc config`; negative values rejected at
  config load.
- **`docs/setup/multi-cluster.md`** — how to run one central wtc ("the hub")
  that ingests Flux/Argo events from N clusters: per-spoke Provider/Alert
  pointing at the hub, cluster identity via `eventMetadata.cluster`, and
  `cluster → env` rules. SCM pollers run once on the hub. No new code — the
  HTTP ingest + cluster-label design already supported it; this documents the
  flagship topology.

### Added — Phase 18 (Poller scope globs + Where links)

- **Glob patterns in poller scope**: `sources.github.repos` /
  `sources.gitlab.projects` entries may be globs (`my-org/*`,
  `my-org/prefix-*`; `*` = one segment, `**` = any depth — the same dialect
  as `rules:` matches, via the newly exported `normalize.CompileGlob`).
  Resolved against discovery **every sweep**, so new repos matching a pattern
  are polled without a restart; exact entries and the empty-list
  "everything accessible" github mode are unchanged. GitHub accepts any glob
  (discovery is affiliation-bounded, a pattern only filters); GitLab requires
  a static namespace prefix — the prefix names the group/user whose projects
  are listed (new `ListNamespaceProjects`, group→user endpoint fallback,
  fixture-captured from gitlab.com), and unscoped patterns fail at startup.
- **Where page links out** (P18-B): build/intent/applied stage cards — and
  the timeline drawer's applied rows — link to `event.url` (the Actions run,
  commit/PR, or deploy) in a new tab when the event carries one; URL-less
  events render exactly as before, never a dead link.

### Added — Phase 17 (Configuration visibility)

- **`/api/v1/config` now carries the full effective config** (post `${VAR}`
  expansion + `WTC_*` overrides): server/storage/auth/sources (github, gitlab,
  flux, argocd, mapping webhooks)/digest/retention/metrics, alongside the
  live-editable rules/tag_patterns. **Secrets never leave the server**: every
  configured secret renders as the constant `"********"` (length-independent,
  no partials), `api_tokens` as a list of masks, and the postgres DSN as
  host/port/database with credentials stripped by the real pgx parser. The
  view is an allowlist DTO built field-by-field — a forgotten config field
  fails safe (not exposed) — and a sentinel guard test proves no secret value
  survives into the JSON. Mapping-webhook templates are shown in full,
  preset-resolved (config-as-code, same exposure class as rules).
- **Portal: Settings → Configuration tab.** Per-source cards (ingest-mode
  badge, parameters, masked secrets, last-event health chip joined from
  doctor), storage & server (with a capture-mode warning), retention & digest
  jobs, and the existing normalization editors unchanged. `/settings`
  redirects to `/configuration`.
- **`wtc config` CLI** — the same endpoint rendered for the terminal
  (`--json` supported): source table with ingest modes, storage/auth/metrics
  summary, jobs. Retention/digest show the scheduler's *effective* defaults
  (interval 24h, pattern `pr-*`, ephemeral keep = keep) and whole-day
  durations render as `180d`, matching the config syntax.
- **Portal: a real Settings tab** (the old one became Configuration): API
  version via the new bearer-authed `GET /api/v1/version` (versions
  fingerprint deployments — not public), UI version injected at build time
  from `package.json`, connection info (endpoint + reachability), theme
  choice (light/system/dark), and session/local-data controls (log out,
  clear saved timeline filters).

### Added — Phase 16 (Prometheus metrics)

- **`/metrics` endpoint** (`prometheus/client_golang`) on the serve process,
  **bearer-authed with `auth.api_tokens`** — wtc may be public (P13 posture) and
  the endpoint leaks source names and activity levels. Instruments:
  `wtc_ingested_total` / `wtc_deduped_total` / `wtc_suppressed_total` /
  `wtc_mapping_errors_total` (all by `source`), `wtc_poll_last_success_timestamp_seconds`
  (by `source`/`repo`/`resource`), `wtc_db_size_bytes` (per-backend, sampled at
  scrape), `wtc_http_request_duration_seconds` histogram (by route `path`,
  `method`, `status`), and `wtc_sse_connections`. Standard `go_*`/`process_*`
  collectors included.
- **Ingest counters live in the single-writer path**, so `ingested`/`deduped`
  stay complete across every source (webhooks, pollers, generic) with no
  per-handler wiring. The HTTP histogram's `path` label is the matched **route
  pattern** (`/api/v1/where/{ref}`), never the raw URL — raw paths carry
  shas/ULIDs and would explode cardinality.
- **Optional separate unauthenticated listener** (`metrics.listen: ":9091"` /
  `WTC_METRICS_LISTEN`) serving only `/metrics`, for in-cluster scrapes where an
  api_token (which also grants `/api/*`) would be over-privileged. Off by
  default; a configured listener that cannot bind is fatal.
- **Helm: ServiceMonitor + scrape-annotation toggle** (`metrics.*`). Two scrape
  models — main port with bearer auth (ServiceMonitor pulls `WTC_API_TOKEN` from
  `existingSecret`; required in this model) or the unauthenticated
  `metrics.port` listener (chart adds a `metrics` container/Service port). The
  ServiceMonitor selector matches only the API Service, never the portal.
- **Docs:** `docs/setup/metrics.md` — scrape configs for both models and example
  alerts (source silent, mapping errors, no-ingest).

### Added — Phase 15 (Postgres backend — stateless wtc pod)

- **Opt-in Postgres storage backend** (`storage.backend: postgres` +
  `storage.dsn`; `WTC_STORAGE_*` env overrides). SQLite stays the default and
  the single-binary story — the driver is operational posture, not scale: on
  k8s the wtc pod goes **stateless** (no PVC, RollingUpdate, instant
  reschedule), and backup/HA becomes your standard database story.
- **One query surface, two dialects.** All SQL stays in sqlite form; a
  transparent `?`→`$n` rebind wrapper covers postgres, and only the genuinely
  divergent sites branch: DB size (`pg_database_size`), clock-skew/churn
  (`EXTRACT(EPOCH)` instead of `julianday`), search (per-term `ILIKE` — no FTS
  index on postgres, deliberately), retention glob (`~` regex translation,
  autovacuum instead of `incremental_vacuum`). Stats bucketing was unified on
  `substr` over the fixed-width ts text — one portable query, no branch. The
  upsert's stored-row columns are now qualified (`events.<col>`): postgres
  rejects unqualified `DO UPDATE` references as ambiguous; sqlite accepts the
  qualified form, so one statement serves both.
- **Per-dialect embedded migrations** (`migrations/sqlite/` unchanged;
  `migrations/postgres/` fresh — no FTS, `duration_ms BIGINT`), same
  append-only rule.
- **`wtc migrate`** — one-shot offline sqlite→postgres ledger copy (events,
  poller watermarks, config overrides; `ON CONFLICT DO NOTHING`, idempotent
  re-run). The deliberate exception to "the CLI never opens the DB file".
  Verified: `wtc log` output byte-identical across the migration.
- **Helm:** `storage.backend=postgres` drops the wtc PVC and switches to
  RollingUpdate; `postgresql.enabled=true` bundles a single-node postgres
  StatefulSet (with an init wait so first boot doesn't race the DB);
  otherwise `storage.externalDatabase.url` points at your own
  (CloudNativePG/RDS). **Secrets follow one contract:** the chart-wide
  `existingSecret` is a single operator-managed Secret with opinionated keys
  covering API tokens, source credentials, AND db auth (`WTC_PG_PASSWORD`
  bundled / `WTC_STORAGE_DSN` external); the DSN is rendered into the
  ConfigMap referencing `${WTC_PG_PASSWORD}` and expanded by wtc's own config
  loader at startup — credentials never appear in the Deployment spec. A
  quick chart-managed path (`postgresql.auth.password`) remains. Verified
  live on kind in both modes: no PVC, pod deleted → ledger intact, rolling
  upgrade, one out-of-band Secret driving both DB auth and API auth.
- **docker-compose:** `docker-compose.postgres.yaml` overlay (postgres service
  + `WTC_STORAGE_*` env; wtc.yaml needs no storage section).
- **Parity suite:** `TestPG*` (gated on `WTC_TEST_PG_DSN`) re-exercises
  upsert lifecycle, search, doctor, retention, watermarks, overrides, stats,
  matrix, and the ledger migration against a real postgres 16; CI gains a
  postgres service container. Still **one replica** — HA/leader-election out
  of scope. New dependency: `jackc/pgx/v5` (pure Go; operator-approved).
- **Docs:** `docs/setup/databases.md` (config, both Helm modes, compose
  overlay, ledger migration, behavioral differences).

### Added — Phase 14 (Mapping webhook — long-tail ingest)

- **`/ingest/webhook/<name>`: any tool that POSTs JSON becomes config, not
  code.** Operators declare sources under `sources.webhooks[]` — auth, a
  payload→Event field mapping, a stable `dedup_key`, and optional facts. Mapped
  events enter the standard pipeline (rules → redaction → status-rank upsert),
  so lifecycle transitions and env/service inference work as for any source.
  Each webhook `name` is registered as a **first-class source**, so it appears
  under its real name in `wtc log --source <name>`, facets and doctor.
- **Templates reuse the rules engine.** Field/dedup/facts values are Go
  `text/template` over the parsed JSON body, with the *same* funcs `rules[].set`
  uses (`trimPrefix`, `trimSuffix`, `lower`, `regexReplace`) plus `default`.
  Compiled at startup — a bad template or missing `dedup_key`/`kind`/`title`
  fails the daemon, never a delivery.
- **Auth: static token XOR HMAC.** A shared secret in a configurable header
  (constant-time; default `X-WTC-Token`, like argocd/gitlab) or a sender-signed
  hex HMAC (`sha256`/`sha512`/`sha1`, configurable header + stripped prefix,
  like github/flux). Exactly one is required; neither fails closed.
- **Shipped presets** `grafana` and `jenkins` — a preset supplies the template
  surface; the operator supplies name + secret and may override any field.
  Fixtures captured live: Grafana 11.3 via a test contact point; Jenkins
  Notification Plugin serialized by the plugin's own classes (the plugin's
  SSRF guard blocks a private-IP POST, so the body was produced through
  `buildJobState`). Jenkins git-SCM sub-fields (`scm.branch`/`commit`) follow
  the plugin's documented `ScmState` schema — the build-lifecycle fields are
  live-captured. Grafana firing is live; the resolved variant is a minimal edit
  of it.
- **doctor guardrails for the `dedup_key` footgun.** A churn heuristic flags
  rows that share title/kind/status and landed seconds apart under *distinct*
  dedup keys (a key that should have collapsed but didn't); a per-source
  counter surfaces mapping-template eval failures. Template errors reject the
  delivery `422` (retryable) — never a silent drop.
- **`/ingest/generic` stays separate** — the "you own the sender" path needs no
  mapping. Harbor and Terraform Cloud presets are deferred; the doc shows the
  capture-first authoring loop for wiring any novel tool.
- **Docs:** `docs/setup/mapping-webhook.md` (preset wiring + capture-first
  authoring + the dedup_key/doctor guardrails).

### Added — Phase 13 (GitHub webhook completion)

- **`/ingest/github` graduates from capture-only to full ingest.** The
  P1-deferred webhook-envelope parsing lands: `workflow_run`, `push`, and
  `pull_request` deliveries normalize into the same Events and dedup keys the
  poller produces, so webhook and poller are now **peer modes** — the webhook
  for latency, the poller as the idempotent loss-recovery sweeper. Both can run
  together with zero duplicates.
- **Envelope reuse:** the nested `workflow_run`/`pull_request` objects are
  field-identical to the poller's REST structs, so the envelopes reuse them and
  call the *same* normalizers; only `push` needed a shared `pushEvent` builder
  (its commit shape differs), extracted from `NormalizeCommit`. A push fans out
  to one event per commit; only merged PRs land; non-merge PR actions and
  `ping` are acknowledged and dropped (202).
- **Fixtures** captured from real deliveries on `migueljfsc/wtc` via the
  **hook-deliveries API** (bodies recorded even when the target 404s — no
  tunnel): `workflow_run` completed success + failure, `push`, `pull_request`.
  `X-Hub-Signature` is derived from the secret (safe to keep in a fixture),
  unlike a raw token.
- **Docs:** `github-webhook.md` becomes a full wiring guide; onboarding gains an
  **ingest-posture** guide (private → poller-primary; public → webhook + poller
  sweeper). The github poller now captures via `internal/capture` (no `server`
  import), matching gitlab.

### Added — Phase 12 (GitLab ingest)

- **GitLab as the SCM/CI-axis neutrality peer of GitHub** (mirroring Flux↔Argo
  for GitOps). Both ingest modes converge on the same Events and dedup keys, so
  the poller doubles as the webhook-loss sweeper exactly like GitHub.
- **API poller** (`sources.gitlab`, primary for private deploys) — per-project
  watermarks over pipelines, merged MRs, and default-branch commits; bounded
  24h first-run backfill with a 1h re-read overlap. Pipeline list items are
  sparse, so each in-window pipeline gets a detail fetch for
  finished_at/duration/actor. `base_url` targets self-managed instances (empty
  = gitlab.com); `PRIVATE-TOKEN` auth.
- **`POST /ingest/gitlab`** — the peer webhook mode covering Pipeline / Push /
  Merge Request hooks. GitLab does not HMAC-sign bodies (it sends the secret
  verbatim), so auth is a constant-time compare of `X-Gitlab-Token`
  (`sources.gitlab.webhook_secret`) — the same shape as `/ingest/argocd`. A
  push hook fans out to one event per commit; a non-merge MR action is
  acknowledged and dropped.
- **Dedup keys** (SPEC §1): `gl:pipeline:<project>:<id>` (the pipeline id is
  stable across queued→running→completed — one row upserted through the
  lifecycle, trap #5; a *retried* pipeline gets a fresh id and is a truthful
  second row), `gl:mr:<project>:<iid>:merged`, `gl:push:<project>:<sha>`. The
  project `path_with_namespace` plays GitHub's `owner/repo` role.
- **MR-diff enrichment** (SPEC §7 analog) via the MR changes API — real changed
  paths (env inference for promotion MRs) + kustomize/yaml image-tag bumps
  (the tag↔revision link `wtc where` traverses). Reuses the GitHub bump
  patterns; only matched lines stored, never diff bodies.
- **Facts/rules parity** — `source: gitlab` with repo/branch/event/paths/actor,
  so the same path-glob env rules that route GitHub route GitLab. Revert MRs
  land as `kind=rollback`.
- Verified end-to-end against a real gitlab.com project: `wtc where
  sha-<sha>` spans GitLab pipeline (BUILD) → MR merge (INTENT, from the
  enriched bump payload) → Argo CD sync (APPLIED). `docs/setup/gitlab.md` wires
  a real project using only the docs. Capture helper extracted to
  `internal/capture` so ingest packages capture without importing `server`.

### Added — Phase 11 (ArgoCD ingest)

- **`POST /ingest/argocd`** — second GitOps engine alongside Flux (the
  vendor-neutrality proof). Argo CD has no fixed webhook schema, so wtc ships
  the contract: `docs/setup/argocd-notifications.yaml` templates the canonical
  body (verified against Argo CD v3.4.5 with captured fixtures, incl. four
  empirically-found template gotchas documented inline). Auth is a static
  `X-WTC-Token` shared secret compared constant-time (`sources.argocd.
  webhook_secret`) — Argo's templates cannot HMAC-sign bodies.
- **Lifecycle + spam control:** one row per sync *operation*
  (`app`+`revision`+`startedAt`) — Running → Succeeded/Error upserts in
  place, while a retry of the same revision is a new row so the ledger shows
  both attempts (an (app,revision)-only key froze failed rows through later
  successful retries — found live); `Error` (sync never applied) and `Failed`
  both map to failed. Resync re-notifications are shed by
  `sources.argocd.suppression_window`, with the dedup upsert as the
  correctness backstop.
- **New `degraded` status** (outranks succeeded/failed in the upsert):
  `on-health-degraded` upserts the deploying operation's row instead of
  creating an alert row; surfaced across CLI, embedded timeline, and portal.
- **Env inference for Argo** (never cluster=env — destServer is a URL):
  ordered tiers `env` app label > destination namespace > app-name suffix,
  shipped as example rules; the rules engine gains `object_name`/`namespace`
  matchers and `Project`/`DestServer`/`SourcePath`/`EnvLabel` facts.
- **`wtc where` spans engines:** an Argo sync revision feeds APPLIED exactly
  like a Flux reconcile revision — one journey across Flux- and Argo-managed
  envs. Wiring guide: `docs/setup/argocd.md`.

### Operability (post-P10)

- **GitHub poller auto-discovery**: leave `sources.github.repos` empty to watch
  every repo the token can access (owner/collaborator/org member; archived
  skipped; the set is re-checked each poll).
- **Helm — deploy the portal by default** (`ui.enabled: true`) + an opt-in
  single-host **ingress** that serves the SPA and proxies `/api` to wtc on the
  same origin (no CORS).
- **Helm — `env`/`secretKeyRef`**: inject secrets from any existing Secret + key,
  as an alternative to `existingSecret` (which requires `WTC_*`-named keys).
- **Diff matrix coloring**: a cell is amber when it is *behind* the newest deploy
  in its row (the laggard to promote), not when it differs from the rightmost
  column — so up-to-date envs are no longer flagged.
- **Onboarding guide** (`docs/setup/onboarding.md`): Helm install + GitHub poller
  + Flux, end to end.

### Added — Phase 10 (live + config surfaces)

- **Live updates (SSE):** the store's single writer publishes each newly-stored
  event to a broadcaster; `GET /api/v1/stream` pushes them as `text/event-stream`
  (bearer-authed; heartbeats). The portal consumes it with `fetch` (EventSource
  can't set the auth header) and coalesce-invalidates its queries, so the
  timeline and dashboard update **without polling** — with a header "Live"
  indicator. Re-ingested duplicates are suppressed so the stream can't flood.
- **Editable config with hot-reload:** `rules` and `tag_patterns` are editable
  from the portal's Settings page. `PUT /api/v1/config/rules` (and
  `/tag_patterns`) validate by compiling, persist to a new `config_overrides` DB
  table, and **atomically swap** the engine/resolver — so a **subsequently-
  ingested event is re-routed with no restart**, and it works even when
  `wtc.yaml` is mounted read-only. `DELETE` reverts to the YAML baseline
  (precedence: DB override > file). Engine/resolver are held behind hot-swap
  holders shared by the webhook handlers **and** the poller.
- **Read-only config + source health:** `GET /api/v1/config` exposes the
  effective rules + tag_patterns (defaults surfaced) with `*_overridden` flags;
  the Settings page also renders `/doctor` as a source-health view.
- Token management and multi-user auth remain out of scope (RBAC non-goal).
- Migration `0004_config_overrides.sql`; OpenAPI + drift + tests
  (broadcaster, SSE end-to-end, `/config`, edit/validate/persist/reset,
  engine-holder hot-swap).

### Added — Phase 9 (change-intelligence views)

- **Where visualized** (`ui/`): search a ref (or arrive via `?ref=`) → per-env
  BUILD→INTENT→APPLIED pipeline with intent→applied lag and dashed gap/unknown
  markers.
- **Diff visualized** (`ui/`): a services × environments matrix with
  promotion-ordered columns (dev→…→prod heuristic), drift highlighted,
  not-yet-promoted flagged, revision-only caveat marked; cells deep-link to
  Where. Backed by a new **`GET /api/v1/matrix?envs=`** endpoint (latest
  succeeded deploy per cell, reusing `LatestSucceededDeploys`; default columns
  exclude ephemeral `pr-*`).
- **Service detail** (`ui/`): current version across every env, deploy
  frequency / change-failure rate / MTBF (computed client-side), recent
  failures, and deploy history. (Lead-time is deferred — it needs a
  build↔deploy join.)
- **Alert correlation** (`ui/`): opening an alert event shows a timeline of the
  changes in the preceding window (selectable 30m–24h, mirroring
  `wtc around --window`), closest-to-alert highlighted.
- OpenAPI + drift test + store test cover the matrix endpoint; routes stay
  code-split.

### Added — Phase 8 (portal core views)

- **Dashboard** (`ui/`): window control (14/30/90d), headline tiles, an activity
  bar chart (events with failures stacked, palette validated for light+dark),
  per-env health cards (deploy count, failure rate, last-deploy status), and a
  recent-changes feed.
- **Timeline** (`ui/`): faceted filter bar (env/service/kind/status/actor +
  full-text search), infinite scroll over cursor pagination, saved filters
  (client-side), and an event-detail drawer showing the full redacted payload
  and the event's inline `where`-journey. Routes are code-split so Recharts
  loads only with the dashboard.
- **Aggregation endpoints** (Go, no new deps): `GET /api/v1/stats/activity`
  (gap-filled day/hour event-count buckets, capped), `GET /api/v1/stats/deploys`
  (per-env deploy count/failures/services/last-deploy health), and
  `GET /api/v1/facets` (distinct env/service/actor for filter dropdowns).
- **`/api/v1/events`** gains an exact `actor=` filter (FTS `q` already searched
  actor text; this is the facet equality filter). Stats windows are inclusive of
  `until` so "just now" events aren't dropped.
- OpenAPI spec extended for all of the above; the drift test and the generated
  typed client cover them.

### Added — Phase 7 (portal foundation)

- **Portal SPA scaffold** (`ui/`): a separate rich client — Vite + React 18 +
  TypeScript + Tailwind + shadcn-style components + TanStack Query + React
  Router. App shell (nav + light/dark theming), token-login screen, and empty
  view stubs for P8–P10 (Dashboard, Timeline, Where, Diff, Services, Settings).
  Its own toolchain; never touches the Go build. Built and deployed as its own
  image.
- **API hardening on the Go server (additive — `/api/*`, `/`, and the CLI are
  unchanged):**
  - **`/api/v1/*`** — every query route now also answers under a versioned
    prefix (same handler, so the two can't drift). `apiRoutes()` is the single
    registration source.
  - **CORS** — `server.cors.allowed_origins` (off by default; `*` allows any).
    Answers preflight `OPTIONS`, echoes the allowed origin with `Vary: Origin`,
    and carries the header on errors so the browser can read them.
  - **OpenAPI** — hand-authored 3.0 spec served at `/api/openapi.json`; the
    portal generates its typed client from it. `TestOpenAPINoDrift` fails if a
    route is added without a spec entry; CI fails if the committed client is
    stale.
  - **Token-login** — `GET /api/v1/auth/verify` lets the SPA validate a bearer
    token with no side effect (200/401).
- **Packaging:** `ui/Dockerfile` (build → nginx) with runtime API-base-URL
  injection (`WTC_API_BASE_URL`, one image any server); CI `ui` job (lint +
  typecheck + build + client-drift check) and gated `ghcr.io/…/wtc-ui` image;
  docker-compose and the Helm chart gain an opt-in `ui` service;
  `docs/setup/portal.md` wires both containers (direct-CORS and same-origin
  proxy paths).

### Added — Phase 6 (release hygiene)

- **Retention prune job** (SPEC §8): `retention:` config (`keep`,
  `ephemeral_env_pattern`, `ephemeral_keep`, `interval`). Opt-in — off until
  `keep` is set, so a fresh box never silently deletes. Ephemeral `pr-*` envs
  get a shorter window; unmapped `env=""` rows follow the normal `keep`. Runs
  on the single writer connection (serializes with ingest), reclaims pages via
  `PRAGMA incremental_vacuum`, and the FTS index stays consistent via the
  existing delete trigger. Prunes once on start then every `interval`.
- **`wtc demo`**: seeds a self-contained synthetic week (builds → dev/staging/
  prod deploys with realistic lag, build failures, ephemeral `pr-*` envs, a
  manual change, an alert) through `/ingest/generic`, so `log`/`where`/`diff`/
  `around` and the UI work with zero real wiring. `--days N` (default 7); each
  run is now-anchored and accumulates.
- **Duration config** now accepts standalone `d`/`w` suffixes (`180d`, `2w`),
  not just `time.ParseDuration`'s `ns…h`.
- **`wtc doctor`** reports the oldest retained event (`oldest_event`) as a
  quick retention gauge.
- **goreleaser** (`.goreleaser.yaml` + `release.yml`): cross-platform binary
  archives (linux/darwin × amd64/arm64, static, no CGO) attached to the GitHub
  Release on each `v*` tag; container image still built separately by CI.
- **LICENSE**: added the Apache-2.0 text the repo had declared but was missing.
- **Load sanity test**: 10k events, `log`/`diff` query medians asserted under
  the 100ms SPEC budget (observed ~0.2ms/15ms).

### Added — Phase 5 (surfaces)

- **Embedded web timeline** at `/` (toolchain-free: hand-written
  HTML/CSS/vanilla JS, `go:embed`, no node/bundler). Filter bar
  (search/env/service/kind/since), day-grouped status-colored stream, source
  deep links, cursor load-more, localStorage token, auto-refresh, mobile
  layout. Served behind the mux catch-all so API routes are never shadowed;
  no external asset fetches.
- **Alertmanager ingest** (`POST /ingest/alertmanager`): normalizer built
  against a real Alertmanager 0.33 v4 webhook. One event per alert episode —
  firing→started, resolved→succeeded on `am:<fingerprint>:<startsAt>` with
  duration = endsAt−startsAt. kind=alert (correlation only).
- **`wtc around <ts|alert-id>`** + `GET /api/around`: what changed in the
  window before an instant or an alert event.
- **Slack digest**: `wtc handoff --slack-webhook <url>` posts the digest as
  Slack mrkdwn; optional serve-side scheduler via a `digest:` config section
  (interval + window + webhook), first post one interval after startup.

### Added — Phase 4 (gap closers + packaging)

- **`wtc wrap -- <command>`**: records started → succeeded/failed on one row
  with duration and exit code; inherited stdio; exit code passthrough; a dead
  server warns and never blocks. Sniffers: helm upgrade/install (release →
  service, namespace, chart, `--set image.tag`), terraform/tofu apply/destroy
  (`-json` change_summary counted into the title — plan bodies never stored).
- Merged revert PRs (`Revert "..."`) land as kind=rollback.
- Flux `Progressing` pre-events dropped (phantom started-forever rows).
- Generic ingest accepts structured `details` (exit codes, change counts)
  into the payload.
- **Packaging**: scratch Dockerfile (CI publishes `ghcr.io/migueljfsc/wtc`),
  Helm chart under `deploy/helm/wtc` (single replica + Recreate + PVC — the
  SQLite contract), `deploy/docker-compose.yaml` for VMs/local.
  Chart verified by installing into a kind cluster; compose boot verified.
- Docs: `docs/setup/{wrap,deploy,gha-report-step}.md`.

### Added — Phase 3 (the three killer queries)

- **`wtc where <sha|tag>`** — BUILD → INTENT → APPLIED per environment with
  intent→applied lag. Accepts short/full shas or image tags via the
  configurable `tag_patterns` (defaults: `sha-<sha>`, `<semver>-<sha>`).
  Explicit unknown markers; wtc never guesses.
- **`wtc diff <a> <b>`** — latest successful deploy per service across two
  envs; artifact comparison with flagged revision-only fallback, drift age,
  only-in-one-env detection.
- **`wtc handoff --since 7d`** — markdown digest: deploys/failures per env,
  infra changes, rollbacks, unmapped counts, top actors, first-seen services.
- **Full-text search**: `wtc log -q <text>` / `?q=` over
  title/service/actor/artifact (FTS5, prefix matching, injection-safe).
- **PR-diff enrichment**: merged PRs gain changed-file facts (path rules can
  now infer env for promotion PRs) and `image_bumps` payload extracted from
  kustomize/helm patches — the tag↔manifest-revision link `where` traverses.
- `demo/`: three dummy services with commitizen lifecycles, GHCR pipelines,
  kustomize overlays, and Flux wiring posing as three clusters — the living
  test bed generating real events.

### Added — Phase 2 (Flux ingest)

- `POST /ingest/flux`: generic-hmac verification (`X-Signature: sha256=<hex>`,
  constant-time, fail-closed; format pinned by real captured deliveries).
- Flux normalizer built against fixtures captured from a live kind cluster
  running Flux v2.9 (`testdata/flux/`): Kustomization reconcile success +
  failure, HelmRelease install. severity → status; `master@sha1:<sha>`
  revisions extracted into `ref` (the `wtc where` join); chart versions land
  in `artifact`; Alert `eventMetadata.cluster` → cluster field → env via rules.
- Suppression window (trap #1): re-emits of the same (object, revision,
  reason) are shed in-memory before the write path; the strict-rank dedup
  upsert remains the correctness backstop. Live-verified: 6 notification
  deliveries → 1 row.
- `sources.flux` config (hmac_key, suppression_window), rules applied on the
  webhook path, docs: `docs/setup/flux.md` + `flux-provider.yaml`.
- Deferred pending capture on a real cluster: ImageUpdateAutomation events
  (git side of image automation already covered by GitHub push ingest).

### Added — Phase 1 (GitHub ingest, poller-primary)

- **GitHub API poller** — primary ingest for private deployments (no public
  endpoint needed): workflow runs, merged PRs, default-branch commits per
  configured repo; per-(repo,resource) monotonic watermarks (migration 0002);
  bounded 24h first-run backfill; 1h overlap re-reads so in-progress runs get
  their terminal status; idempotent by dedup key, doubling as the
  webhook-loss sweeper.
- **Normalizers** built against real captured fixtures (`testdata/github/rest/`,
  8 payloads incl. a full queued→in_progress→completed lifecycle):
  `workflow_run` → build (status/conclusion mapping, duration, run_attempt in
  dedup key), merged PR → merge, commit → push. Parsers never guess env.
- **Rules engine** (SPEC §3): ordered rules, `*`/`**` globs, first-writer-wins
  per field, template funcs (`trimPrefix`/`trimSuffix`/`lower`/`regexReplace`),
  truncated path lists skip path rules instead of mis-routing.
- `POST /ingest/github`: `X-Hub-Signature-256` verification (constant-time,
  fail-closed) + delivery capture; envelope normalization deferred until
  webhook fixtures exist.
- **Capture mode** (`--capture-dir` / `server.capture_dir`): dumps raw ingest
  bodies + headers per source for fixture freezing.
- `wtc doctor` + `GET /api/doctor`: per-source last-event age and 24h counts,
  unmapped-env count with samples, clock-skew flags, db size, poller
  watermarks; `--max-silence` exits non-zero for silent sources.
- `wtc init`: scaffolds a commented wtc.yaml and prints the wiring checklist.
- `sources.github` config (token, poll interval, repos, infra_path, webhook
  secret), `rules:` section, YAML duration type.
- Docs: `docs/setup/github-poller.md`, `docs/setup/github-webhook.md`.

Live-verified against migueljfsc/{wtc,portfolio,aws-app-platform,
motorcycle-journey}: events visible within one poll interval; a second sweep
adds zero duplicate rows.

### Added — Phase 0 (skeleton)

- Go module, Makefile, GitHub Actions CI (build + vet + test + lint).
- `wtc` CLI (cobra): `serve`, `record`, `log` working end-to-end; `init`, `doctor` stubs.
- Config loader: single YAML file, `${VAR}` expansion, `WTC_*` env overrides.
- SQLite store (modernc.org/sqlite, no CGO): WAL mode, embedded sequential migrations, single-writer goroutine over an ingest channel, read-only query pool.
- Idempotent ingestion: `dedup_key` UNIQUE upsert with status ranking (`started` never regresses a completed row).
- HTTP server: `GET /healthz`, `POST /ingest/generic` (bearer auth), `GET /api/events` (bearer auth, filters + cursor pagination).

### Fixed — post-phase-0 review (multi-agent code review, 22 confirmed findings)

- **Config**: referencing an unset `${VAR}` is now a load error (previously expanded to `""`; `db: ${UNSET}` silently opened an ephemeral temp database — total data loss on restart). `store.Open("")` also rejected. Empty `server.listen`/`server.db` rejected.
- **Upsert**: strict-outrank guard (equal-rank stale replays can no longer flip `succeeded↔failed`); non-empty-wins merge for payload/duration/url/identity fields (a completion event without artifacts no longer destroys the started event's artifact payload; identity resolved at completion now enriches the row).
- **Shutdown**: `Store.Close` is safe against concurrent `Ingest` (no more send-on-closed-channel panic when HTTP shutdown times out); late ingests get 503.
- **Generic ingest hardening**: `source` restricted to `generic|manual|helm|terraform`; dedup_key prefixes `gh:`/`flux:`/`am:` rejected — a bearer-token client can no longer overwrite rows owned by dedicated ingest paths.
- **Redaction implemented now** (was deferred to Phase 1): `internal/normalize` regex deny-list (AWS keys, GitHub PATs, bearer tokens, password/secret/token k=v) scrubs title+payload before storage on every ingest path.
- **API**: malformed cursor → 400 (was 500); `q=` param → 400 until FTS lands in Phase 3 (was silently ignored, returning unfiltered data).
- **CLI**: `wtc log --json` now emits `{events, next_cursor}` (was a bare array that silently dropped the pagination signal); inverted `--since`/`--until` windows rejected; huge durations rejected instead of overflowing; `wtc record` gained `--duration-ms`/`--artifacts` and honest `--dedup-key` retry docs.
- **Perf/cleanup**: single-statement upsert via `RETURNING` + prepared statements on the write path; pooled ULID entropy (`ulid.Make`); shared `ErrorResponse` type between server and client; `cmp.Or` for fallback chains; dead config fields removed.

### Known gaps (by design, later phases)

- No rules engine, capture mode, retention job, or FTS yet.
