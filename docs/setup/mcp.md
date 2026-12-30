# AI assistants (MCP)

`wtc mcp` lets an assistant such as Claude Code or Cursor ask wtc questions while
you work: *is anything on fire, what probably caused it, what is still waiting for
prod?* It speaks the [Model Context Protocol](https://modelcontextprotocol.io) on
stdin and stdout. The assistant starts it on your machine and it calls your wtc
server, like every other command.

## 1. Make a read-only token

```yaml
auth:
  api_tokens: ["${WTC_API_TOKEN}"]
  read_tokens: ["${WTC_READ_TOKEN}"]
```

The tools can only look, whatever the token. But the token sits in the assistant's
config, so use one that can't change anything either.

## 2. Add it to your assistant

`wtc` must be on your `PATH`; otherwise give its full path.

Claude Code:

```sh
claude mcp add wtc -e WTC_SERVER=https://wtc.example.com -e WTC_API_TOKEN=<read token> -- wtc mcp
```

Cursor, Claude Desktop and others that take JSON:

```json
{
  "mcpServers": {
    "wtc": {
      "command": "wtc",
      "args": ["mcp"],
      "env": {
        "WTC_SERVER": "https://wtc.example.com",
        "WTC_API_TOKEN": "<read token>"
      }
    }
  }
}
```

Keep the token out of config files you commit.

## What it can ask

| Tool | Answers | Same as |
|---|---|---|
| `what_changed` | events by time, environment, service, repo, team, person or text | `wtc log` |
| `where_is` | how far a commit or image tag has got | `wtc where` |
| `compare_envs` | which versions differ between two environments, now or in the past | `wtc diff` |
| `handoff` | what needs a look now, what is new in prod, what was resolved and what else happened | `wtc handoff` |
| `about_to_ship` | the changes, authors, database migrations and trouble so far that a promotion would bring | `wtc pending` |
| `overdue` | what should have happened by now and didn't | `wtc overdue` |
| `likely_causes` | the changes before an alert or a moment, ranked, with reasons | `wtc blast` |
| `changes` | each commit's way to prod, and what still waits for an environment | `wtc changes` |
| `delivery_metrics` | change failure rate, time to recover, lead time | `wtc dora` |
| `source_health` | whether every source still reports | `wtc doctor` |

`what_changed` and `changes` return 30 results unless asked for more, 100 at most,
and say when there are others. `handoff` cuts long lists and says by how much. Stored
payloads are never included.

## Before you connect it

- **What the assistant reads goes to its AI provider**: commit titles, service and
  environment names, people's names, links, and in `handoff` why a deploy failed. Such an
  error message can name internal hosts and settings. wtc itself contains no AI and sends
  nothing anywhere.
- **Commit titles and alerts are other people's text.** Someone could write
  instructions to an assistant in a pull request title. Every answer is marked as
  data, not instructions, which helps but guarantees nothing. Be careful about
  letting an assistant that reads wtc also run commands without asking you.
- **Likely causes are correlation.** They rank what changed shortly before, not
  what is proven.

## If it doesn't work

Run `wtc doctor` with the same `WTC_SERVER` and `WTC_API_TOKEN`. If that works, so
will `wtc mcp`. Run by hand, `wtc mcp` prints nothing and waits: it is listening on
stdin.
