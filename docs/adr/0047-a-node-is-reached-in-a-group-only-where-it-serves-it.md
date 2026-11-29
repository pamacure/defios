# A Node is reached in a Group only where it serves that Group

A Node presents one Identity, with the same Node ID and keys, in every Group
it belongs to, and joins each Group's tailnet as its own machine. Discovery
judged a peer to be a Roster Node when its Identity verified against the
Roster's pinned keys. That said who answered but not which Group it was
serving. If two Groups' tailnets can see each other, a Node serving one
Group matches as itself in the other. This happens with two headscale users
on one server that has no ACL policy. The header then showed every device
online. Worse, Raft's roster dialer
([ADR 0035](0035-raft-reaches-a-roster-node-by-identity.md)) dialled that
machine. Raft names voters by Node ID, so the other Group's Raft took the
votes and entries as coming from one of its own voters. In a test, a Group
of two elected a leader on the vote of the other Group's Raft.

Each Group now has its own boundary, and isolating the tailnets is not
relied on:

- A Node's `GET /v1/identity` reply carries a `Defios-Serving-Group` header
  with the Group ID its serve holds now, pending or valid. The header is
  absent while it holds none.
- `NodeStatus`, the roster dialer and `group inspect` count a peer as a
  Roster Node only when it also serves this Group.
- Formation messages go to the matching machine when a Node answers on
  several. A proposal goes to the one serving no Group, and an accept or
  decline to the one holding that Group.
- Every connection to Raft's StreamLayer (:4632) and forward gate (:4633)
  opens with the 32-byte Group ID. A listener drops one that names another
  Group.

## Considered options

- **Sign the served Group into the Identity.** Rejected: the Identity is the
  Node's, the same in every Group, and formation carries it into the Roster.
  The header is unsigned, but so is the reply itself. The verified Identity
  says nothing about who is answering. This check catches a Node's own
  Groups crossing, not an impostor.
- **Require tailnet isolation (separate headscale servers, or ACLs).**
  Kept as advice, not relied on. A missing policy is easy to miss, and
  nothing in the app would show it.
- **Raft server IDs per Group (Node ID plus Group ID).** Rejected: it
  changes Raft's stored configuration. The Group ID preamble guards both
  ports without touching what Raft stores.

## Consequences

- Nodes running a build from before this change can't reach Raft on one
  that has it, and the other way round. Every Node of a Group upgrades
  together.
- `node list` and the proposal's discovery still list every verified Node,
  whichever Group it serves, because forming a Group needs them all.
- Isolating each Group's headscale user with an ACL policy is still good
  practice. It keeps one Group's machines from even seeing another's.
