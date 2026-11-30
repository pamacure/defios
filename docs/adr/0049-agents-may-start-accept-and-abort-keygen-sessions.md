# Agents may start, accept and abort keygen Sessions

An operator wants an agent in Group-level talk that can propose a new Key and
weigh in on one another Node proposed. ADR 0003 made a keygen's local accept
the gate that keeps an unattended `serve` from rubberstamping a peer's start,
but a Hook running an `exec` Job of `defios session accept` already gets
around it. A granted Tool at least puts an agent's judgement in front of the
accept. So **an operator who grants `session_accept` hands that Node's local
accept to the agent**, as granting `sign_accept` already hands it a Sign
Accept. This amends [ADR 0003](0003-keygen-session-orchestration.md) and
extends [ADR 0046](0046-tools-come-in-key-and-group-tiers-and-agents-may-write-triggers.md).

## Decisions

- **Names follow the CLI, limited to keygen.** The new Group Tools are
  `session_start`, `session_accept`, `session_abort` and `session_list`,
  named after `defios session`. Each one refuses a signing Session, so a
  Group-tier agent can never touch signing. There is no "Key proposal" term:
  an agent starts a keygen Session, which proposes an alias and a Network
  type.
- **`session_start {network_type, t, alias}`.** All three are required. The
  alias is required even though `--alias` is optional in the CLI. The curve
  comes from the Network type (`bitcoin` and `ethereum` are ECDSA, `solana` is
  EdDSA). A `t` that breaks `2t > n` or `t ≤ n`, or an alias that is invalid
  or taken here, comes back as a Tool error the model can correct. As with
  the CLI, starting is this Node's accept.
- **`session_accept {session_id}` takes no alias.** The accepting Node takes
  the proposed alias. ADR 0033 already leaves a Key with no alias on a Node
  where the proposal is invalid or taken, so a missing alias never blocks a
  keygen.
- **Declining is `session_abort {session_id, reason}`.** Keygen has no
  decline. Every Roster Node is a participant, so refusing a keygen means
  aborting it for the Group. The reason is required. An agent that simply
  does nothing lets the Session lapse after `WaitingFor`.
- **`session_list` shows every keygen Session** in start order. Besides
  today's Summary, each row has `started_by` (Node ID and display name), the
  abort reason, `accepted_here`, and `running_on`: the Roster Nodes that have
  written a round message for it. Local accept never reaches the log, so a
  round message is the only sign another Node has accepted. `session list`,
  `session inspect` and the desktop show the same fields.
- **`group_inspect` is a new untiered Tool.** It returns the Group's status
  and each Roster Node's ID, display name and reachability, without public
  keys. It grants no privilege, so a Key-tier signer may also use it.
- **`StartKeygen` refuses while a Roster Node is unreachable** and names
  those Nodes, in every front end. A keygen needs all n Nodes live, so such a
  start could only lapse. A reachability check that is briefly wrong costs a
  retry.
- **No new wire field and no default Job.** `session.start` still does not
  record which Handle started it. The Tool description tells the agent to
  announce the Session in talk. No built-in `session_accept` exec Job is
  shipped, because that would be the blind rubberstamp ADR 0003 rejected. An
  exec Job's Job Run records the keygen Sessions it started, accepted or
  aborted with its `DEFIOS_JOB_RUN` token, as it records Sign Requests. An
  agent Job's are in its run's Transcript.
- **Tool descriptions carry the rules**: the threshold policy, every Node
  live and accepting within `WaitingFor`, one open Session at a time, and
  announcing in talk. There is no Skill.
