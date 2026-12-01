# CLI output style

Human (non-`--json`) output of the read verbs (`list`, `inspect`, `show`, `usage`, `log`) colors only what should draw the eye. Most text stays plain. The helper is `palette` in `internal/cli/style.go`; call it by role, never by color.

| Role | Code | Marks |
|---|---|---|
| `primary` | blue (34) | the identity of each record: aliases, IDs, key names, group / serve headings, log seq and author |
| `caution` | yellow (33) | in progress, may need someone: `open`, `waiting`, `signing`, an `unaddressed` stance, `pending`, `unformed`, `stale`, serve `down` / not running, `no`, a run `cut off` by a stop, a Job Run `running` or `not_run`, an Agent Profile `written by @<handle>` an agent, an Attach `revoked` |
| `concern` | red (31) | failed or terminal-bad: `aborted`, `declined`, `expired`, `refused`, `error`, a run that `failed` or was `cancelled`, `session.abort`, `unknown(...)`, an Attach `dropped`, `not granted`, `unauthenticated` or `version refused`, the stderr `defios:` prefix |
| `dim` | faint (2) | annotation: paths, timestamps, parentheticals, the `usage` detail column |

Status words go through `palette.status`, which holds the mapping above.

Rules:

- Basic ANSI codes only, so the terminal theme picks the shades. No bold, no green: healthy states and values are plain, and sizes have no thresholds.
- Color is on only when the stream is a TTY, `NO_COLOR` is unset, `TERM` is not `dumb`, and `--json` is not set.
- Plain stays plain: mutating verbs' confirmations, cobra help, passphrase prompts, `secret show` values.
- `tabwriter` counts escape codes toward cell widths. Align colored columns by hand, padding by the plain text's width (see `printUsage`).

## The serve log

`serve`'s log on stderr uses the same roles and the same rules for turning color on, through `serveLogf` in `internal/cli/servelog.go`. Each line is colored by what it says, since a log has no columns:

- The component tag (`serve:`, `raft:`, `node:`, `outbox:`, `session`, `tailnet:`) is `primary`, so every line from serve carries color.
- The rest of the line is `caution` when something waits or is degraded: a warning, a retry, waiting, a Node not reachable, no leader, a skipped firing, a pending proposal.
- It is `concern` when the line carries an error or reports a failure, a refusal, a drop or a cancellation. A line that says the error will be retried or worked around stays `caution`.
- Healthy lines (who leads, a commit, a Node reachable again, `ok again`) stay plain after the tag.
