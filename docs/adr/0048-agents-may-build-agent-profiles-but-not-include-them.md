# Agents may build Agent Profiles but not include them

An operator wants an agent that builds other agents: it writes an Agent
Profile's Provider, request, grants and Agent Brief from a person's spec.
Agent Profiles are Node-wide, while a Group Tool acts on one Group, and
other parties can write in that Group's talk and steer the builder. The
design keeps one gate in human hands: **an agent may write an Agent
Profile only while nothing includes it, and only a person includes one.**
Including a profile is how a person reviews what a builder wrote. Once it
is included, builders cannot change it. This extends
[ADR 0046](0046-tools-come-in-key-and-group-tiers-and-agents-may-write-triggers.md).

## Decisions

- **New Group Tools.** All of these are Group Tools, so a profile granted
  any of them is included only in Group-level talk (ADR 0046):
  - `profile_list`, `profile_add`, `profile_edit` and `profile_delete`, which
    call `internal/node`'s `AgentProfiles`, `AddAgentProfile`,
    `EditAgentProfile`, `DeleteAgentProfile`, `AgentBrief` and
    `SetAgentBrief`.
  - `provider_list` and `provider_models`.
  - `plugin_list` and `secret_list`.
- **What a builder sees.** It sees the profiles included nowhere, and those
  included somewhere in the Group it answers in. A profile used only by
  other Groups is invisible: editing or deleting one gets the same "no such
  Agent Profile" as an unknown Handle, so its existence never leaks into
  this Group's talk.
- **What a builder writes.** It edits and deletes only profiles included
  nowhere, its own included. This is checked when it writes. A refusal names
  the places that include the profile and tells the agent to ask a person to
  exclude it. The Tools never include or exclude a profile.
- **What a builder may grant.** It may grant any built-in Tool, Key Tools
  and the `profile_` Tools among them, any Skill or MCP Server of an
  installed Plugin, and an MCP Server's Secrets by name. ADR 0046's tier
  rule still applies. This is acceptable only because nothing a builder
  writes runs until a person includes it.
- **Providers are read, never written.** No Tool adds or edits a Provider,
  so no credential passes through a model's turn.
  - `profile_add` and `profile_edit` refuse a Provider alias that is not in
    force in this Group's Group-level talk. A Conversation's override of a
    Provider is out of scope.
  - `provider_list` gives each Provider's alias, API Shape and URL, and
    the name of the Secret its `api_key` references, but never its body.
    A Secret's name is no credential, and `secret_list` gives every one.
  - `provider_models {provider}` lists that Provider's Model IDs, calling it
    with its key, which the Node finds as serving does. Only the IDs come
    back.
- **Discovery, by name only.**
  - `plugin_list` gives each Plugin's Skills and MCP Servers as
    `<plugin>/<name>`.
  - `secret_list` gives this Group's Secret names, but never a value or
    whether it comes from the environment or the Vault.
- **Shapes.**
  - Add and edit take
    `{handle, profile: {provider, max_turns, tools, skills, mcp, body}, brief}`,
    with the profile's TOML keys. Edit replaces the profile whole.
  - On add, a `brief` left out scaffolds the placeholder. On edit, a `brief`
    left out keeps the Agent Brief.
  - Add refuses a Handle that exists, or is hidden in another Group, and
    edit refuses one that does not exist. A Handle is never renamed.
  - The Tools never set a Livery: add takes a random free one.
- **Concise reads, full detail one at a time.**
  - `profile_list` with no input gives one compact entry per visible
    profile: its Handle, Provider, Model ID, grants, `by` and where this
    Group includes it, but not its Brief or body. Given `{handle}`, it gives
    that profile whole, with its Brief.
  - `plugin_list` is the same: with no input, Plugin names and the names of
    their Skills and Servers. Given `{plugin}`, it adds each one's
    description.
- **`by = "<handle>"` on a profile** names the agent that last wrote it.
  - The Tools set it, and refuse a `by` passed to them.
  - A person's write through a front end clears it: an add or edit, a grant
    or revoke, or a saved Brief. A Livery change does not clear it, and
    neither does a hand edit.
  - The CLI's `agent list` and `agent show`, and the desktop's profile list
    and editor, show "written by @<by>". That label is the warning: including
    such a profile asks for no extra confirmation.
  - Unlike a Job's `by`, it does not change how the Brief is framed, since
    including the profile is the person's endorsement of it.
- **A `build-agents` Skill** in the built-in `defios` Plugin, beside
  `write-triggers`, covers:
  - tiers and where each is included;
  - that a person must include what the builder makes, and that an included
    profile is frozen;
  - choosing a Provider and a Model ID with `provider_list` and
    `provider_models`;
  - finding grants with `plugin_list` and `secret_list`;
  - writing an Agent Brief.

## What the gate leaves open

- A person may include a builder's profile without reading it. The `by`
  label is all that stops them.
- A builder can see this Group's included profiles, Briefs included, and
  repeat them in talk that every Node of the Roster reads.
- A builder can delete a profile that is included nowhere, though a person
  wrote it.

## Considered options

- **Builders may edit profiles included in this Group's Group-level talk,
  or any profile within the tier rules.** Rejected: a Group-level builder
  could then rewrite the Brief or grants of a signer already included in a
  Key's Conversation, getting around ADR 0046's guarantee without any new
  inclusion.
- **Every profile on the Node is visible.** Rejected: another Group's
  Handles, Briefs and grants would leak into this Group's talk.
- **Provider Tools that add or edit.** Rejected: the credential, or its
  Secret, would pass through a model's turn.
- **A `by` that frames the Brief as another agent's words.** Rejected:
  including the profile is the operator's endorsement.

## Consequences

- An agent can now write the profiles of other agents, Key-tier signers
  among them, but no agent can bring one into talk.
- `config.Profile` gains `by`, which a person's save through a front end
  clears.
- A Plugin's `[mcp.<server>]` table gains an optional one-line
  `description`, which `plugin_list {plugin}` gives beside the Secrets the
  Server asks for, as Skills have theirs.
