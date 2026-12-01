## Agent skills

### Issue tracker

Issues are tracked as GitHub issues in this repo via the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five canonical triage roles are used as-is: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.

### Spec history

The MVP is delivered. `docs/spec/mvp.md` is kept as the historical baseline, not an active work item; new work is tracked as GitHub issues and recorded in `docs/adr/`.

### Exact values

When designing a Tool, a Skill or a transaction input form, follow `docs/adr/0055-an-exact-value-reaches-a-transaction-from-the-node-never-from-the-model.md`: the model names a value (a Key, an amount in coins, a Draft id) and the Node supplies its exact bytes.
