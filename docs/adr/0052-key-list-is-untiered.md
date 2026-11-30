# `key_list` is untiered

An operator wants an agent in one Key's Conversation to move an amount to
another of the Group's Keys: "send 0.1 ETH to treasury". The agent can fill
and propose the transaction, but `key_list`, the one Tool that gives the
Group's other Keys and their addresses, was a Group Tool, so no profile in a
Key's Conversation could grant it. So **`key_list` is untiered**, like
`group_inspect` and `network_list`, and a profile of either tier may grant
it. This amends
[ADR 0046](0046-tools-come-in-key-and-group-tiers-and-agents-may-write-triggers.md).

## Decisions

- **`key_list` reads, and grants no privilege.** It gives each of the
  Group's Keys with its alias, Workspace name, curve, public key, Network
  type, addresses and the Handles its Conversation includes, and the Handles
  of Group-level talk. Public keys and addresses are already in the COSL
  every Roster Node holds, and who is included where changes nothing an
  agent can do. ADR 0046's guarantee is unchanged: no agent in a Key's
  Conversation can change Triggers, and none in Group-level talk can sign.
- **It gives the same wherever it runs.** In a Key's Conversation it still
  gives every Key of the Group, not just that Key, each with its addresses
  from that Key's own Conversation settings, as `key_address` gives them
  there. Its input and output are unchanged.
- **`key_address` stays a Key Tool**, scoped to its Conversation's Key. A
  signer that needs only its own address does not need `key_list`.

## Considered options

- **A Key Tool that lists only the other Keys' addresses.** Rejected: a
  second Tool giving a subset of what `key_list` gives, when `key_list`
  itself grants nothing.
- **Let `sign_propose` or `network_fill` take a Key alias as a recipient.**
  Rejected here, but adopted by
  [ADR 0053](0053-a-transfer-names-its-recipient-by-key-and-its-amount-in-coins.md):
  copying an address by hand is the riskier step, and the filled
  transaction still shows the address, now marked with its Key.

## Consequences

- ADR 0046's tier list now reads: Group Tools are the Trigger-config Tools
  and `job_runs`; `key_list` has no tier.
- The desktop lists `key_list` among the untiered Tools, beside both tiers,
  with no code of its own: it reads the tiers from `config.KeyTools` and
  `config.GroupTools`.
