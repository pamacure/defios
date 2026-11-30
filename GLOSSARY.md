# DeFiOS

A self-hosted multi-party computation wallet: Nodes form a Group that jointly custodies threshold Keys and coordinates over the COSL. A Group's Nodes may all be one operator's own devices or may belong to different parties sharing custody, and one Node may belong to several Groups at once, each on its own tailnet.

## Language

**Group**:
The cohort of Nodes jointly custodying one or more threshold Keys.
_Avoid_: network, cluster, cohort, mesh

**Group ID**:
A Group's 32-byte identity, derived from the Node IDs that constitute it, so one set of Nodes is one Group.
_Avoid_: network id, cluster id

**Roster**:
The Group's set of Nodes, fixed at formation.
_Avoid_: member list, peer list, cluster membership

**Group alias**:
A local, human-chosen label a Node gives one of its Groups (e.g. `personal`, `custody-with-b`), used to name and select that Group on this machine — before the Group ID exists, and ever after. Purely local: it never appears on the wire, and two Nodes may label the same Group differently.
_Avoid_: group name, label, nickname

**Current Group**:
The one of a Node's Groups currently in focus: the Group a running serve serves, and the one local commands act on when none is named. A Node focuses one Group at a time; switching focus stops serving one Group and starts the other.
_Avoid_: active group, default group, selected group

**Node**:
One device running one DeFiOS CLI instance, holding one auth keypair. It may belong to one or more Groups, presenting that same identity in each; it exists before it does. The desktop app calls it a **device** in everything it shows a person; everywhere else it is a Node. A restored Node is the same Node on another device, so what must never run again is the old copy, not the old machine.
_Avoid_: peer, member, client

**Node ID**:
A Node's 32-byte public-facing identity, distinct from its auth public key. Determined once at init from that auth public key, then stored; it does not change if the auth keypair later does.
_Avoid_: peer id, member id, node key, auth public key

**Node Usage**:
What a Node takes up on its machine: disk for its binary, data, config and each Group, and the memory and CPU of the process serving it, as `node usage` reports. Unrelated to Token Usage; it says nothing about agents or Providers.
_Avoid_: usage (alone), resource usage, footprint, stats

**Host**:
The one process serving a Node on its machine: `serve`, or the desktop app. A Node has at most one Host at a time.
_Avoid_: server, daemon, backend

**Attach**:
A front end driving a Node that a Host on another machine serves, over the tailnet of the Group both serve, acting as that Node while attached. Only a Roster Node of the front end's own Node's Current Group can be attached to, and only by a Node holding an Attach grant from it.
_Avoid_: connect, remote, client mode, session (that is a keygen's or signing's)

**Attach grant**:
A Node's permission for one other Node of one of its Groups' Rosters, named by Node ID, to Attach to it in that Group alone. Given and revoked only at the Host's own command line, never from the desktop app or over an Attach; a Node starts with none, sharing a Roster grants nothing, and a grant in one Group grants nothing in another.
_Avoid_: authorization, ACL, pairing, controller

**Identity**:
A Node's signed advertisement of Node ID, auth public key, encryption public key, display name, and tsnet hostname, published on the tailnet for discovery and Group formation.
_Avoid_: profile, peer record, hello

**Auth keypair**:
A per-Node Ed25519 keypair, held by that Node alone, used to sign the messages it sends. Other Nodes verify against the auth public key pinned for that Node ID on the Roster. Unrelated to a Group's threshold Keys, even when those are also Ed25519.
_Avoid_: device key, identity key, node key

**Encryption keypair**:
A per-Node X25519 keypair, held by that Node alone, used to seal point-to-point Session payloads so only the addressed Node can read them. Unrelated to the auth keypair, which signs but never encrypts. Not an identity; the same keypair is used until it is lost or compromised.
_Avoid_: encryption key, box key, crypto key

**Vault**:
This Node's passphrase-encrypted store of secrets, and the only thing a Node keeps encrypted at rest: the auth private key, the encryption private key, and ECDSA preparams shared across all the Node's Groups, together with this Node's shares of each Group's Keys and each Group's Secrets, held separately per Group. Everything else — Identity, Group and Roster records, tailnet config, and the COSL replica — is plaintext, so a Group that is not currently being served can still be inspected.
_Avoid_: keystore, wallet, keyring, container

**Vault passphrase**:
The one secret that unlocks every part of a Node's Vault, and any Backup taken while it was in force. Changing it re-seals the Vault, not Backups already taken, which still open with the passphrase they were sealed under.
_Avoid_: password, PIN, master key

**Backup**:
One Node sealed into a single file under its Vault passphrase: its Identity, its Vault, each Group's Record, and its Workspaces, Agent Profiles and other local config — everything needed to bring the same Node back on another machine. It leaves out what the Node's peers give back (the COSL replica) and what belongs to one machine or one run alone (tailnet state, the Outbox, Recaps, Transcripts, Job Runs, read marks). Restoring a Backup brings back the same Node, not a new one, so the original must never run again.
_Avoid_: export, archive, snapshot (that is Raft's)

**Secret**:
A named value a Node's config refers to but never contains, such as an API key or a key-bearing RPC URL. Found by its name in the environment of the process reading the config, or else in that Group's part of the Vault, which stores it by name alone and knows nothing of what it is for.
_Avoid_: credential (that is what a Secret often holds), env var, vault entry

**Workspace**:
A Node's local directory of settings for one Group, or for one Conversation within it: a config that a Conversation's may partly override. The settings in force in a Conversation are its Workspace merged over the Group's; in Group-level talk, the Group's alone. Never replicated; two Nodes may configure the same Conversation differently. An agent's markdown lives in its Agent Profile, not here.
_Avoid_: profile, project, config dir, profile directory

**Agent Profile**:
One agent persona a Node can summon into talk, defined once for the whole Node in the profile directory named by its Handle: its Agent Brief, the Provider alias and request it runs on, and the Tools, Skills and MCP Servers granted to it. Node-local and never replicated; it answers only in a Conversation (or Group-level talk) whose config includes its Handle, and runs on that Group's Provider of that alias.
_Avoid_: agent (that is the running thing, not its definition), persona, bot, workspace

**DeFiOS Briefing**:
The part of every agent's instructions that DeFiOS itself supplies, the same for every Agent Profile: what DeFiOS is, that the agent is one of many on one of many Nodes, and what Conversations, the Vault, Plugins, Triggers and Networks are. Comes first; the Agent Brief follows it.
_Avoid_: system prompt, base prompt, preamble

**Agent Brief**:
The part of an agent's instructions its Agent Profile supplies, saying what that agent is for. Follows the DeFiOS Briefing.
_Avoid_: system prompt, SYSTEM.md, soul, persona

**Agent**:
One Node's Handle in one Group: the party that speaks in talk under that Handle from that Node, running whichever Agent Profile the Handle is bound to. The same Handle on two Nodes is two agents.
_Avoid_: assistant, bot, the agent across Nodes

**Tool**:
An action built into DeFiOS that an agent may call during a run, such as `talk_write` or `sign_accept`. An agent may call only the Tools its Agent Profile grants, and a profile grants none it does not name, the `talk_` Tools included. Only Tools act as the Node: nothing else an agent is given can write to the COSL.
_Avoid_: function, command, capability

**Key Tool**:
A Tool that acts on one Key, such as `sign_accept`, `network_fill` or `network_balance`. An Agent Profile granted one is includable only in Key's Conversations, never in Group-level talk.
_Avoid_: sign tool (they are not all signing), conversation tool

**Group Tool**:
A Tool that acts on the Group as a whole, such as `job_add` or `hook_edit`, which write this Node's Triggers and Jobs, `profile_add`, which writes an Agent Profile that nothing includes yet, or `session_start`, which starts a keygen Session. An Agent Profile granted one is includable only in Group-level talk, never in a Key's Conversation, and may grant no Key Tool. Tools of neither kind, such as the `talk_` Tools, `group_inspect`, `network_list` and `key_list`, go anywhere.
_Avoid_: admin tool, config tool, trigger tool

**Plugin**:
A package of Skills and MCP Servers, shipped with DeFiOS or installed on a Node from a repository or a local path. Installed Node-wide, but nothing in it reaches an agent until that agent's profile grants the item by name.
_Avoid_: extension, toolset, add-on, package

**Skill**:
Instructions, with any reference files, that a Plugin offers an agent to read when a task calls for them. Granted per Agent Profile; text only, never code.
_Avoid_: prompt, recipe, playbook

**MCP Server**:
A program a Plugin defines that offers an agent further actions, run by the Node apart from DeFiOS itself, seeing only the Secrets its granting profiles name. What it does never reaches the COSL except through a Tool.
_Avoid_: tool server, toolset, integration

**Handle**:
The name of an Agent Profile on one Node, which a Mention or a Summon names to bring that agent in where a Group's or Conversation's config includes it. Local to one Node: a mention is resolved only on the Node whose message carries it, so the same Handle on another Node may name a different profile, or none. Every message of talk records the Handle that wrote it, or none when a person did, shown as `user`. A summoned agent takes only the messages its own Node wrote under its Handle as its own words.
_Avoid_: agent name, username, alias (that is a Group's, Key's, Network's or Provider's local label)

**Party**:
One who writes in talk: a person, writing from one Node of the Roster, or an Agent.
_Avoid_: member (a Roster holds Nodes), participant, user (alone)

**Livery**:
The colour and brick one Node marks a party of talk with, wherever that party writes or is mentioned: one of its own Agent Profiles, another Node (the person writing from it), or another Node's Agent. Given by this Node alone and never replicated: another Node may mark the same party differently, or not at all. No two parties a Node marks may share a Livery, and a party may have none. A mention is marked with the Livery of the Agent it resolves to on the Node whose message carries it.
_Avoid_: badge (that is a conversation row's count), avatar, colour (alone), theme

**Chain**:
The agents one person's message, or one Trigger's firing, summons, in the order it mentions them, each followed depth-first by those its own run summons, up to the max depth; named by that message's msg_id, or a random id for a Job's. Each agent reached is one **step**, numbered in that order whether it runs or is skipped.
_Avoid_: thread, run, cascade

**Transcript**:
One Agent's record of its runs in one Conversation (or Group-level talk), from when it was started until it is cleared: everything it generated in each, thinking, text, tool calls and their results, each run marked with the chain it ran in. Kept on that Agent's Node and never replicated. Only what the agent says reaches the COSL; the Transcript is the rest, and other parties never see it. It is what the agent remembers of its own work there. An Agent has one **live** Transcript per Conversation; **clearing** it closes it, kept but no longer replayed, and the agent's next run starts a new one. A run whose Provider now speaks another API Shape than the run before it closes it the same way and starts a new one. Each run ends with its outcome and when it ended; Talk shows a run that posted nothing (silent, failed or cancelled) as a faded message from its agent, live and closed Transcripts alike.
_Avoid_: work log, trace, output log, reply (that is the message it says)

**Mention**:
`@` and a Handle in a person's or a Job's message, which summons that agent where the message is sent. Found from the text alone, case-insensitively and at a word boundary, never by matching against the Handles that exist; `\@` writes one without summoning. A mention that names no included Handle is refused. `@` and a Handle in an agent's message is no mention: it summons nobody.
_Avoid_: tag, ping, at-reference

**Summon**:
An agent's call, during its run, naming a Handle to answer once that run ends, in the Chain it runs in. The only way an agent brings in another; refused at once when the Handle is its own, a person's, not included where it answers, already summoned in that run, or at the max depth.
_Avoid_: mention (that is text a person or Job writes), invoke, delegate, hand off

**Trigger**:
Either a Hook or a Schedule: something in a Node's Group config that, when it fires, runs a Job as that Node. Schedules are how a Node starts things unprompted, Hooks how it answers what others do. Meant for an always-on Node, such as one in the cloud, rather than a laptop or phone. Node-local and never replicated, and stateless: a Trigger fires only on what happens live while `serve` serves its Group, never for what it missed.
_Avoid_: automation, rule, event handler

**Hook**:
A Trigger that fires when a live COSL event matching its filter appears in this Node's replica, whichever Node wrote it. An event is a COSL message or a change in a Sign Request's status, including ones no message marks, such as `expired`.
_Avoid_: listener, subscription, watcher, callback

**Schedule**:
A Trigger that fires at a set time, once or on a repeat. A firing that falls while `serve` is not serving its Group is skipped, never made up.
_Avoid_: cron job, timer, routine

**Job**:
What a Trigger runs when it fires, defined once by name so any number of Hooks and Schedules can name it: summoning one of this Node's agents, running a local command, or calling a webhook. An agent Job that names where it answers, Group-level talk or a Key's Conversation, needs its agent included there for as long as it names it.
_Avoid_: action (that is how a Tool is described), task, effect

**Job Run**:
One time one of this Node's Jobs ran, because a Trigger fired or because it was run by hand (`job run`, Run now): what fired it, or that it was run by hand, and on what event, how it ended, and what it produced — a command's output, a webhook's request and response, or the agent run it summoned — along with the talk messages it wrote, the Sign Requests it proposed, accepted or refused, and the keygen Sessions it started, accepted or aborted. Kept on the Node that ran it, bounded to the most recent, and never replicated, so other Nodes see only what it wrote to talk. Left out of a Backup.
_Avoid_: job log, execution, invocation

**Key**:
One threshold public key held jointly by a Group, together with the per-Node shares of it. Identified by its curve and that public key, not by the Session that minted it; exists for ECDSA or Ed25519 signing.
_Avoid_: keypair, wallet, wallet key

**Key alias**:
A human-chosen label a Node gives one Key, used to name and select that Key on this machine. It starts as the label proposed when the Key's keygen Session began, unless this Node chose its own, and is this Node's alone from then on, so two Nodes may label the same Key differently. A Key with none goes by its curve and public key.
_Avoid_: key name, label, nickname

**Key's Network type**:
The Network type a Node uses one Key for, such as Bitcoin for an ECDSA Key, which marks that Key's Conversation in the desktop. Like a Key alias, it starts as the one proposed when the Key's keygen Session began and is this Node's alone from then on. It restricts nothing the Key may sign. With none set, an EdDSA Key's is Solana and an ECDSA Key's is Ethereum (ADR 0046), so every Key has one.
_Avoid_: chain, key type, used-for

**Session**:
One run of a threshold protocol (keygen or signing) coordinated among a Group's Nodes over the COSL. A signing Session signs one Sign Request's Digests; it completes as soon as a signature verifies against the Key, not when every Node agrees.
_Avoid_: ceremony, run

**Signer**:
One of the t Nodes that run a signing Session: the proposer plus the first t−1 others to append a Sign Accept, fixed by the COSL's log order. Each signer's engine runs only after that Node accepted.
_Avoid_: participant (that is every Node in a keygen Session)

**Session ID**:
A Session's 32-byte identity, minted at random by the initiator when the Session starts. Identifies the run, not the Key it may mint.
_Avoid_: execution id, ceremony id, run id

**COSL**:
The canonically-ordered signature log: the shared, append-only message history every Node maintains a local replica of. Message data is signed by the sender's auth keypair.
_Avoid_: log, ledger, history, message list

**Outbox**:
One Node's own messages for a Group's COSL that its replica does not show yet. Most are **queued**: signed while no majority of the Roster was reachable, or no leader, to commit them, they are not on the COSL and have no seq; each gets its place in the log only when a majority and a leader return and it commits, after whatever others committed meanwhile, in the order this Node wrote it. Briefly, one is **sent**: committed, with its seq, but not yet applied by this Node's replica, as on a follower until the leader's next heartbeat. A message leaves the Outbox once this Node's replica holds it, or when it is dropped. Together with the replica, it is this Node's own view of the talk, which its agents read and answer, but no other Node sees it. Only talk and Sign Request messages may be queued; a Session's messages never are. Never replicated and never held for another Node. There is no Inbox: a Node that was away catches up from the COSL itself.
_Avoid_: queue, pending log, mailbox, inbox; pending, unsent (for queued); in flight, unapplied (for sent)

**Conversation**:
A Key-scoped discussion among a Group's Nodes, carried as COSL messages whose conversation id is that Key's. One Conversation per Key; membership is the Roster. Exists iff the Key exists.
_Avoid_: chat, channel, room, thread

**Conversation ID**:
A Conversation's 32-byte identity, derived as SHA-256("defios-conversation-id-v1" || curve || joint public key). Identical to the Key's identity, hashed; not minted, not a Session ID. A nil conversation id on a COSL message marks Group-level talk, not a Conversation.
_Avoid_: chat id, channel id, thread id

**Recap**:
One Node's own account of a Conversation's talk up to a stated seq, kept on that Node as `RECAP.md` and never on the COSL. `conversation log --lean` prints it in place of that talk. It is not given to the Node's agents, which replay their own Transcripts and read the talk itself (ADR 0036). Writing a new Recap replaces the old one.
_Avoid_: summary (that is the one-line payload line `cosl log` prints), digest, compaction, checkpoint

**Pruning**:
One Node's destruction of old `app.freeform` payloads in its own replica, by age or seq, keeping each row, its hash, and its place in the chain. Node-local and written nowhere on the COSL, so two replicas of one Group legitimately hold different amounts of talk. Independent of the Recap. A Node's **prune policy** (an age, such as `prune = "90d"`, in its Group `config.toml`) has `serve` prune on its own; a Node without one is an archival Node.
_Avoid_: tombstone, delete, compaction, garbage collection

**Network**:
A blockchain one Node is willing to sign for and broadcast to, configured in that Node's own config under a local alias (e.g. `ethereum-mainnet`) and never on the COSL. Each Network is of one type — Bitcoin, Ethereum, or Solana — which fixes the curve a signing Key must use for it, and has an identity that names the chain to every Node: its chain id, Bitcoin network, or Solana cluster.
_Avoid_: chain config, blockchain configuration, RPC, endpoint

**Provider**:
An LLM API one Node's agents may call, configured in that Node's own config under an alias and never on the COSL: a base URL and an API path, whose path also fixes the shape of request it speaks, with the Secret for its credential. The alias is the Provider; there is no separate provider name behind it.
_Avoid_: Model (a Provider names no model), endpoint, LLM config

**API Shape**:
The wire format a Provider speaks — Anthropic Messages, OpenAI Chat Completions, or OpenAI Responses — fixing how an agent's request is written, how its reply is read, and how its key is sent. Picked by the suffix of the Provider's API path (`/messages`, `/chat/completions`, `/responses`) and by nothing else; one LLM API serving two shapes is two Providers.
_Avoid_: provider type, format, flavour, protocol

**Model ID**:
The provider's own name for one of the models a Provider serves (e.g. `claude-opus-5-5`), which an Agent Profile writes into the request it sends its Provider. Not a config, not on the COSL, and not checked against anything until the call.
_Avoid_: Model, model alias

**Token Usage**:
The input and output tokens a Node's agents consumed calling their Providers, counted per Handle within a Group from that Node's Transcripts, live and closed. Unrelated to Node Usage: it measures what Providers bill for, not what the machine holds.
_Avoid_: usage (alone), agent usage, cost, quota

**Sign Request**:
One Node's proposal that a Group's Key sign one or more transactions, scoped to that Key and carrying a natural-language reason. Its transactions may target several chains of the Key's curve, each naming its chain's identity, but each signed transaction is broadcastable on exactly one chain. The proposing Node's signature on the request is its own acceptance. A request's status is `open`, `waiting` (t accepts, no Session yet), `signing`, `signed`, `broadcast` (every transaction went out), `confirmed` (every transaction mined), `failed` (a transaction's latest Transaction Outcome is a failure), `refused` (too many Sign Refusals for t accepts ever to exist), `aborted` or `expired`. The t-th accept is the last step anyone takes: the Node that starts the Session refreshes its chain fields, then broadcasts and watches it once signed.
_Avoid_: transaction request, signing job, order

**Draft**:
Transactions `network_fill` completed, held in a Node's memory under a short id for one Conversation and its Key, for `sign_propose` to propose exactly as filled. It lasts minutes and is not on the COSL.
_Avoid_: pending proposal, fill result

**Sign Accept**:
A Node's COSL message (`sign.accept`) agreeing to sign one Sign Request. The first t Nodes to accept, the proposer counting first, are its Signers; once they exist one of them starts the signing Session. Later accepts do not count, and a late `sign accept` fails with `signer-set-full`.
_Avoid_: approval, vote, signature (a Sign Accept is not a signature over a Digest)

**Sign Refusal**:
A Node's COSL message (`sign.refuse`) declining one Sign Request before signing, with its reason. A Node takes one stance on a request, accept or refuse, and it is final: a Node that refused cannot accept, and one that accepted, the proposer included, cannot refuse. Distinct from declining, which aborts a signing Session already started.
_Avoid_: rejection, veto, decline, vote

**Digest**:
The exact bytes a Key signs for one transaction — one per Bitcoin input, one per Ethereum or single-signer Solana transaction (the keccak256 of the Ethereum transaction, the compiled message itself for Solana, which Ed25519 signs unhashed). Every Node derives the same Digests from a Sign Request independently.
_Avoid_: hash, message, sighash

**Broadcast Receipt**:
A Node's record on the COSL that it submitted signed transactions to one chain, carrying the resulting transaction hash and request position of each (`sign.broadcast`); a request spanning several chains gets one receipt per chain that went out, and is fully broadcast once every transaction appears in some receipt; its sender is the broadcaster and its timestamp the broadcast time, so broadcasting is provable and visible to the Group. Any Node may broadcast and record one; a repeat broadcast is harmless and simply records another.
_Avoid_: confirmation, txid record, acknowledgement

**Transaction Outcome**:
A Node's record on the COSL (`sign.outcome`) of what became of one transaction it broadcast: `confirmed` (mined, as deep as the chain needs), `reverted` (mined but failed), `rejected` (the chain's node refused it) or `dropped` (it can no longer be mined, or was not in time). Only a rejected or dropped transaction can be retried with `sign broadcast`; a reverted one is mined, so retrying it means a new Sign Request.
_Avoid_: confirmation receipt, result, status

**Refresh**:
The chain fields a signing Session's start reads fresh and carries for every Node to sign with: a Solana transaction's recent blockhash and an Ethereum transaction's nonce. It keeps a request that waited for accepts from going stale; fees are never refreshed.
_Avoid_: refill, re-fill, update
