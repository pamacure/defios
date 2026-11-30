// Package nodedir resolves where a Node keeps its config, data, and runtime
// socket (docs/spec/mvp.md §3.1).
package nodedir

import (
	"encoding/hex"
	"path/filepath"
	"strings"
)

// Lookup is the environment the resolution reads. Every input is explicit so
// the order of precedence is testable without touching the process env.
type Lookup struct {
	// Dir is the global --dir flag; when set, config and data share one tree.
	Dir string
	// Getenv reads an environment variable; "" means unset.
	Getenv func(string) string
	// Home is the user's home directory, used for XDG defaults.
	Home string
}

// Paths is a resolved Node layout.
type Paths struct {
	Config string // holds group/<alias>/, each Group's Workspace
	Data   string // holds identity, vault/, group/<alias>/
	Socket string // serve.sock
}

// Resolve applies the lookup order: --dir, then DEFIOS_CONFIG_DIR /
// DEFIOS_DATA_DIR, then XDG (with ~/.config and ~/.local/share defaults).
func Resolve(l Lookup) Paths {
	if l.Dir != "" {
		return Paths{Config: l.Dir, Data: l.Dir, Socket: filepath.Join(l.Dir, "serve.sock")}
	}

	xdgConfig := l.Getenv("XDG_CONFIG_HOME")
	if xdgConfig == "" {
		xdgConfig = filepath.Join(l.Home, ".config")
	}
	xdgData := l.Getenv("XDG_DATA_HOME")
	if xdgData == "" {
		xdgData = filepath.Join(l.Home, ".local", "share")
	}

	p := Paths{
		Config: l.Getenv("DEFIOS_CONFIG_DIR"),
		Data:   l.Getenv("DEFIOS_DATA_DIR"),
	}
	if p.Config == "" {
		p.Config = filepath.Join(xdgConfig, "defios")
	}
	if p.Data == "" {
		p.Data = filepath.Join(xdgData, "defios")
	}

	// $XDG_RUNTIME_DIR/defios/serve.sock. macOS has no XDG_RUNTIME_DIR and
	// falls back to $XDG_DATA_HOME/defios; Linux without one does the same.
	// DEFIOS_SOCKET, which serve sets for the Jobs it runs, wins.
	if sock := l.Getenv("DEFIOS_SOCKET"); sock != "" {
		p.Socket = sock
	} else if runtime := l.Getenv("XDG_RUNTIME_DIR"); runtime != "" {
		p.Socket = filepath.Join(runtime, "defios", "serve.sock")
	} else {
		p.Socket = filepath.Join(xdgData, "defios", "serve.sock")
	}
	return p
}

// IdentityFile is the plaintext identity JSON, at the Node root.
func (p Paths) IdentityFile() string { return filepath.Join(p.Data, "identity") }

// VaultDir is the Vault, now a directory (ADR 0007): the Node's shared
// secrets at its root plus one age file per Group for that Group's shares.
func (p Paths) VaultDir() string { return filepath.Join(p.Data, "vault") }

// VaultSharedFile holds the Node's shared secrets (auth seed, encryption
// private key, ECDSA preparams), the same on every Group.
func (p Paths) VaultSharedFile() string { return filepath.Join(p.VaultDir(), "shared") }

// VaultSharesFile holds one Group's Key shares, keyed by its local alias, so
// a serve opens only the shared file plus its own Group's shares (ADR 0007).
func (p Paths) VaultSharesFile(alias string) string {
	return filepath.Join(p.VaultDir(), "shares-"+alias)
}

// VaultSecretsFile holds one Group's Secrets, by name. A config refers to a
// Secret and never holds it, so a key-bearing value is encrypted with the
// keyshares and never replicates (ADR 0013).
func (p Paths) VaultSecretsFile(alias string) string {
	return filepath.Join(p.VaultDir(), "secrets-"+alias)
}

// CurrentGroupFile is the plaintext Current Group pointer at the config root:
// one line holding the local alias of the Group a serve serves and read verbs
// default to (ADR 0006). `group use` writes it; `group new` auto-focuses by
// writing it.
func (p Paths) CurrentGroupFile() string { return filepath.Join(p.Config, "current-group") }

// DisplayNameFile is the plaintext device-level default display name at the
// config root, written once by `init --name`. `group new` uses it as the
// per-Group display_name default (ADR 0007).
func (p Paths) DisplayNameFile() string { return filepath.Join(p.Config, "display-name") }

// AgentProfilesDir holds one directory per Agent Profile on this Node.
func (p Paths) AgentProfilesDir() string { return filepath.Join(p.Config, "agents") }

// AgentProfileDir is an Agent Profile's directory, agents/<handle>/ under
// the config root, holding its BRIEF.md and config.toml: the whole agent,
// one per Handle on this Node (ADR 0026, ADR 0029).
func (p Paths) AgentProfileDir(handle string) string {
	return filepath.Join(p.AgentProfilesDir(), handle)
}

// BriefFile is the name of an Agent Profile's Agent Brief: what it is and
// how it works, read afresh at each summon (ADR 0036).
const BriefFile = "BRIEF.md"

// AgentBriefFile is an Agent Profile's Agent Brief, BRIEF.md in its
// directory.
func (p Paths) AgentBriefFile(handle string) string {
	return filepath.Join(p.AgentProfileDir(handle), BriefFile)
}

// AgentProfileFile is an Agent Profile's config.toml: its Provider alias,
// max_turns and body (ADR 0029).
func (p Paths) AgentProfileFile(handle string) string {
	return filepath.Join(p.AgentProfileDir(handle), "config.toml")
}

// LiveriesFile is every Livery this Node has given, by party, beside
// agents/ under the config root (ADR 0037).
func (p Paths) LiveriesFile() string { return filepath.Join(p.Config, "liveries.toml") }

// PluginsDir holds one directory per installed Plugin, <data root>/plugins/
// <plugin>/; built-in Plugins are never written here (ADR 0030).
func (p Paths) PluginsDir() string { return filepath.Join(p.Data, "plugins") }

// PluginsLockFile is plugins.lock at the config root: each installed
// Plugin's source and pin, so a restore reinstalls the same code (ADR 0030).
func (p Paths) PluginsLockFile() string { return filepath.Join(p.Config, "plugins.lock") }

// GroupsConfigDir holds one per-Group config subdirectory under the config
// tree.
func (p Paths) GroupsConfigDir() string { return filepath.Join(p.Config, "group") }

// GroupConfigDir is the Group's Workspace, config/group/<alias>/: its
// config.toml, and one Conversation Workspace per minted Key (ADR 0013).
func (p Paths) GroupConfigDir(alias string) string {
	return filepath.Join(p.GroupsConfigDir(), alias)
}

// GroupConfigFile is a Group's config.toml, now per-Group (ADR 0007): no
// longer at the config root.
func (p Paths) GroupConfigFile(alias string) string {
	return filepath.Join(p.GroupConfigDir(alias), "config.toml")
}

// AttachGrantsFile is the Group's attach-grants.json, beside its
// config.toml: the Node IDs this Node lets Attach to it in that Group (ADR
// 0050). Plaintext, never replicated, carried by a Backup.
func (p Paths) AttachGrantsFile(alias string) string {
	return filepath.Join(p.GroupConfigDir(alias), "attach-grants.json")
}

// GroupsDir holds one subdirectory per Group under the data tree, named by
// the Group's local alias (ADR 0007), not its Group ID.
func (p Paths) GroupsDir() string { return filepath.Join(p.Data, "group") }

// GroupDir is group/<alias>/: roster.json, cosl.sqlite, raft.db, raft-snap/,
// tsnet/, job-runs/.
func (p Paths) GroupDir(alias string) string { return filepath.Join(p.GroupsDir(), alias) }

// CoslFile is the COSL replica for the Group with this alias.
func (p Paths) CoslFile(alias string) string {
	return filepath.Join(p.GroupDir(alias), "cosl.sqlite")
}

// OutboxFile is this Node's Outbox for the Group with this alias: what it
// wrote while no leader was known, waiting to commit (ADR 0025).
func (p Paths) OutboxFile(alias string) string {
	return filepath.Join(p.GroupDir(alias), "outbox.json")
}

// JobRunsDir is a Group's job-runs/: this Node's Job Runs for it (ADR
// 0040), never replicated nor in a Backup.
func (p Paths) JobRunsDir(alias string) string {
	return filepath.Join(p.GroupDir(alias), "job-runs")
}

// AttachLogFile is a Group's attach-log.jsonl: each Attach to this Node in
// that Group, and each one its handshake refused (ADR 0050). This Node's
// own record, never replicated nor in a Backup.
func (p Paths) AttachLogFile(alias string) string {
	return filepath.Join(p.GroupDir(alias), "attach-log.jsonl")
}

// TsnetDir is a Group's tsnet state, per-Group so one device presents its
// own tsnet identity on each tailnet.
func (p Paths) TsnetDir(alias string) string {
	return filepath.Join(p.GroupDir(alias), "tsnet")
}

// ConversationDir is group/<alias>/conversations/<conversation>/: this
// Node's data for one Conversation, conversation being its hex Conversation
// ID, or "group" for Group-level talk (ADR 0024).
func (p Paths) ConversationDir(alias, conversation string) string {
	return filepath.Join(p.ConversationsDir(alias), conversation)
}

// ConversationsDir holds a Group's ConversationDirs.
func (p Paths) ConversationsDir(alias string) string {
	return filepath.Join(p.GroupDir(alias), "conversations")
}

// ConversationName is the name of a Conversation's directory: its hex
// Conversation ID, or "group" for Group-level talk (nil id).
func ConversationName(id []byte) string {
	if id == nil {
		return "group"
	}
	return hex.EncodeToString(id)
}

// RecapFile is a Conversation's RECAP.md: this Node's Recap of its talk,
// local to this Node and never on the COSL (ADR 0024).
func (p Paths) RecapFile(alias, conversation string) string {
	return filepath.Join(p.ConversationDir(alias, conversation), "RECAP.md")
}

// ReadMarkFile is a Conversation's read-mark: the seq up to which this
// Node's person has read its talk, local to this Node and never on the
// COSL.
func (p Paths) ReadMarkFile(alias, conversation string) string {
	return filepath.Join(p.ConversationDir(alias, conversation), "read-mark")
}

// TranscriptsDir is a Conversation's transcripts/: what this Node's agents
// generated, one directory per Handle, never replicated and outside the
// Vault (ADR 0036). A replica wipe, a restore and Pruning leave it alone.
func (p Paths) TranscriptsDir(alias, conversation string) string {
	return filepath.Join(p.ConversationDir(alias, conversation), "transcripts")
}

// LiveTranscriptFile is the live Transcript of the Agent handle in a
// Conversation: the one its runs there append to. Its closed Transcripts
// are kept beside it, under other names (IsTranscriptFile).
func (p Paths) LiveTranscriptFile(alias, conversation, handle string) string {
	return filepath.Join(p.TranscriptsDir(alias, conversation), handle, LiveTranscript)
}

// LiveTranscript is the file name of an Agent's live Transcript.
const LiveTranscript = "live" + transcriptExt

const transcriptExt = ".jsonl"

// IsTranscriptFile reports whether name, a file in an Agent's directory of
// a TranscriptsDir, is a Transcript: its live one or a closed one.
func IsTranscriptFile(name string) bool {
	return strings.HasSuffix(name, transcriptExt) && name != transcriptExt
}

// ConversationWorkspace is config/group/<alias>/<name>/, name being the
// Key's Workspace name (key.WorkspaceNames), <curve>-<public key hex prefix>.
// The curve prefix keeps it clear of any file in the Group Workspace
// (ADR 0013).
func (p Paths) ConversationWorkspace(alias, name string) string {
	return filepath.Join(p.GroupConfigDir(alias), name)
}

// ConversationConfigFile is a Conversation Workspace's config.toml, which
// overrides part of the Group's.
func (p Paths) ConversationConfigFile(alias, name string) string {
	return filepath.Join(p.ConversationWorkspace(alias, name), "config.toml")
}
