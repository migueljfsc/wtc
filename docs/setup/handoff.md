# Handing over

`wtc handoff` says what whoever takes over should know: what needs a look now, what was
deployed, and what else happened.

```console
$ wtc handoff --since 8h
Handoff: Dec 29 09:00 to Dec 29 17:00

Needs a look
- [prod] DiskFull: 91% of the volume of db-0 is used, firing for 26 h
- [prod] deploy worker 88-2f17447 failed Dec 29 14:17, rolled back to 87-f919d27 Dec 29 14:22: Back off when the queue is full (#218 by alice)
  Why: health check failed after 5m0s: Deployment/prod/worker status: 'InProgress'
- [prod] deploy web 41-ce32846 by dave, from 40-e043ea6, Dec 29 16:40
  By hand: Flux puts its own version back unless git has this one
- [prod] Merged, never deployed: cart, 1.8.2 to prod, PR #431 by carol, merged 2 h ago; usually there within 4 min

prod: 5 deploys, 1 failed, 2 rollbacks
- api 101-08f50e5 → 103-d129238: Fix the price cache (#6 by bob), Cache prices (#4 by bob)
- web 40-e043ea6 → 41-ce32846: Load product images lazily (#220 by carol)

Without a new version:
- worker: Raise the memory limit (#221 by alice)

Also deployed: staging 6, dev 9, previews 2 (1 failed)

Resolved
- [prod] HighErrorRate: api answers 7% of its requests with an error, lasted 12 min, Dec 29 15:33
  Likely cause: deploy api 102-3daa59b, Cache prices (#4 by bob), 6 min before · same environment, same service
- [prod] rollback api 101-08f50e5 by dave, from 102-3daa59b, Dec 29 15:40, replaced by 103-d129238 Dec 29 16:12

Other changes
- [prod] goose up: 00042_add_api_key_limits.sql, Dec 29 11:02
- [prod] rotated production database credentials (carol), Dec 29 10:24
```

`--since` takes `8h`, `yesterday`, `2026-07-01` and the like, and is 7 days unless you say
otherwise. `--env`, `--cluster`, `--service` and `--owner` narrow it down, for example to
your own team's services. `--markdown` is for a wiki or a ticket, `--json` for scripts.

What is in it:

- **Needs a look** goes by how things are, not by when they began. It has alerts that still
  fire, deploys and database migrations that failed and that nothing repaired, services
  that somebody rolled back and that didn't get a newer version since, and deploys by hand
  that Flux will undo. After a failed upgrade that Helm rolled back, that is one entry.
  It also has what is [overdue](overdue.md), such as a merged promotion that was never
  deployed or a chart that Flux can't fetch. Versions that only wait longer than usual aren't in it.
- **Flux may be suspended** where a deploy by hand stays: if the Kustomization hasn't
  reported a run for over an hour, the entry says so. Don't forget to resume it.
- **The deploys** are listed where changes head to: the last environment of `env_order`, or
  `prod` and the like. A service is there if it runs another version now than at the
  beginning, with the pull requests in between and the
  [database migrations](pending.md#database-migrations) that they bring. Changes that left
  the version as it was, such as another memory limit, come after that. If nothing is on
  record from before, as in the first days of wtc, it says so. For the
  environments before that, there is only a number, unless you ask for them with `--env`,
  and the same goes for previews.
- **Resolved** is what fired, was broken or was rolled back meanwhile, and what ended it.
- **Other changes** are those by hand, to configs, infrastructure and databases, and what
  was removed.

In the portal, the page **Handoff** has the same, with links to every deploy and pull
request.

An alert whose end nobody reported stays among those that fire, until
[you say that it is over](alertmanager.md#an-alert-that-never-ends) or
[its environment or service is gone](retention.md#when-something-is-gone).

## Post it to Slack

Once, or from a scheduler of your own:

```bash
wtc handoff --since 24h --slack-webhook https://hooks.slack.com/services/XXX/YYY/ZZZ
```

Or let the server do it at the same time every day:

```yaml
digest:
  slack_webhook: ${WTC_SLACK_WEBHOOK} # keep the URL in a secret, not the file
  at: ["09:00", "21:00"]              # when shifts change; 09:00 by default
  timezone: Europe/Lisbon             # UTC by default
  omit_reason: true                   # optional: leave out why something failed
```

Each digest covers what happened since the one before. If wtc is down at that time, or Slack
can't be reached, it is posted as soon as possible. Lists end after 10 entries.

Get the URL from Slack: **Apps → Incoming Webhooks → Add to a channel**. Whoever has it can
post there, so pass it as `WTC_SLACK_WEBHOOK` or, with the Helm chart, in `existingSecret`.
An error message can name internal hosts and settings, which `omit_reason` keeps out of the
channel, as it does for [notifications](notifications.md).
