package node

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"

	"defios.com/internal/config"
	"defios.com/internal/group"
	"defios.com/internal/key"
	"defios.com/internal/network"
)

// Agent Profile failures a front end tells apart, besides InvalidError (a
// Handle, Provider alias or max turns refused), config.ErrNotWritten (a
// profile that would not read back) and config.ErrGrantRefused (a grant or
// revoke refused for what it names or gives).
var (
	// ErrUnknownProfile: the Node has no Agent Profile by that Handle.
	ErrUnknownProfile = errors.New("node: no such Agent Profile on this Node")
	// ErrProfileExists: the Node already has an Agent Profile by that
	// Handle.
	ErrProfileExists = errors.New("node: an Agent Profile by that Handle already exists")
	// ErrProfileUnchanged: an edit that would change nothing.
	ErrProfileUnchanged = errors.New("node: the Agent Profile is unchanged")
)

// The fields of an Agent Profile, as an InvalidError from AddAgentProfile
// or EditAgentProfile names them.
const (
	FieldHandle   = "handle"
	FieldProvider = "provider"
	FieldMaxTurns = "max_turns"
	FieldLivery   = "livery"
)

// ProfileIncludedError: a delete refused because the Agent Profile is
// included where In says.
type ProfileIncludedError struct {
	Handle string
	In     []Place
}

func (e *ProfileIncludedError) Error() string {
	return fmt.Sprintf("Agent Profile %q is included in %d places", e.Handle, len(e.In))
}

// MCPGrant is an Agent Profile's grant of one MCP Server.
type MCPGrant = config.MCPGrant

// GrantKind is what a grant names: a built-in Tool, a Skill or an MCP
// Server.
type GrantKind = config.GrantKind

// The kinds of grant.
const (
	GrantTool  = config.GrantTool
	GrantSkill = config.GrantSkill
	GrantMCP   = config.GrantMCP
)

// AgentProfile is one Agent Profile on this Node (ADR 0029).
type AgentProfile struct {
	Handle   string
	Provider string // the alias of the Provider it runs on
	Model    string // body.model, "" if unset
	MaxTurns int    // 0 is unset: agent.DefaultMaxTurns
	Tools    []string
	Skills   []string            // <plugin>/<skill>
	MCP      map[string]MCPGrant // by <plugin>/<server>
	Body     map[string]any      // nil if unset
	Dir      string              // its directory, config.toml and BRIEF.md
	// Livery is what this Node marks it with, <colour>-<brick>; "" for
	// none (ADR 0037).
	Livery string
	// IncludedIn is every place on this Node that includes its Handle,
	// sorted by Group then Workspace.
	IncludedIn []Place
	// By is the Handle of the agent that last wrote it with a profile_
	// Tool, "" for a person's (ADR 0048).
	By string
}

// Place is Group-level talk or one Conversation of a Group.
type Place struct {
	Group string
	// Conversation is the hex Conversation ID, GroupTalk for Group-level
	// talk; "" too when the Group has no replica to name it from.
	Conversation string
	// Workspace is the Conversation's Workspace directory name, "" for
	// Group-level talk.
	Workspace string
}

// ProfileEdit is what AddAgentProfile sets, or EditAgentProfile changes:
// a nil field is left as it is. Body replaces the body whole; Model sets
// body.model over it.
type ProfileEdit struct {
	Provider *string
	Model    *string
	Body     map[string]any
	MaxTurns *int // at least 1
	// Livery is <colour>-<brick>, NoLivery to clear it, or RandomLivery
	// for a free one other than its own. AddAgentProfile gives a random
	// free one when it is nil, staying without if none is free, where
	// RandomLivery is refused.
	Livery *string
}

// apply sets e on p.
func (e ProfileEdit) apply(p *config.Profile) error {
	if e.Provider != nil {
		if *e.Provider == "" {
			return onField(FieldProvider, invalidf("a Provider is required: the alias of the Provider it runs on"))
		}
		if err := group.ValidateAlias(*e.Provider); err != nil {
			return onField(FieldProvider, invalidf("provider: %w", err))
		}
		p.Provider = *e.Provider
	}
	if e.MaxTurns != nil {
		if *e.MaxTurns < 1 {
			return onField(FieldMaxTurns, invalidf("max turns %d must be a positive integer", *e.MaxTurns))
		}
		p.MaxTurns = *e.MaxTurns
	}
	if e.Body != nil {
		p.Body = e.Body
	}
	if e.Model != nil {
		body := map[string]any{"model": *e.Model}
		for k, v := range p.Body {
			if k != "model" {
				body[k] = v
			}
		}
		p.Body = body
	}
	return nil
}

// checkLivery refuses the Livery e sets for handle before anything is
// written: one that is neither <colour>-<brick>, NoLivery nor
// RandomLivery, one another party holds, or RandomLivery with none free. It reports whether e changes handle's Livery.
func (h *Host) checkLivery(handle string, e ProfileEdit) (changes bool, err error) {
	if e.Livery == nil {
		return false, nil
	}
	if err := validWrite(*e.Livery); err != nil {
		return false, onField(FieldLivery, err)
	}
	held, err := h.readLiveries()
	if err != nil {
		return false, err
	}
	before := held[AgentParty(handle)]
	if err := setLivery(held, AgentParty(handle), *e.Livery); err != nil {
		return false, err
	}
	return held[AgentParty(handle)] != before, nil
}

// validHandle refuses an invalid Handle.
func validHandle(handle string) error {
	if err := config.ValidateHandle(handle); err != nil {
		return &InvalidError{Err: err, Field: FieldHandle}
	}
	return nil
}

// AgentProfiles lists the Agent Profiles on this Node, by Handle.
func (h *Host) AgentProfiles(ctx context.Context) ([]AgentProfile, error) {
	handles, err := h.profileHandles()
	if err != nil {
		return nil, err
	}
	in, err := h.includers()
	if err != nil {
		return nil, err
	}
	held, err := h.readLiveries()
	if err != nil {
		return nil, err
	}
	out := make([]AgentProfile, 0, len(handles))
	for _, handle := range handles {
		p, err := h.readProfile(handle)
		if err != nil {
			return nil, err
		}
		out = append(out, h.profileOf(handle, p, in[handle], held[AgentParty(handle)]))
	}
	return out, nil
}

// AgentProfile is the Agent Profile handle names.
func (h *Host) AgentProfile(ctx context.Context, handle string) (AgentProfile, error) {
	p, err := h.readProfile(handle)
	if err != nil {
		return AgentProfile{}, err
	}
	in, err := h.includers()
	if err != nil {
		return AgentProfile{}, err
	}
	held, err := h.readLiveries()
	if err != nil {
		return AgentProfile{}, err
	}
	return h.profileOf(handle, p, in[handle], held[AgentParty(handle)]), nil
}

// AddAgentProfile adds an Agent Profile running on e.Provider, which is
// required, and scaffolds its Agent Brief, BRIEF.md, with a placeholder unless
// one is there. It is given e.Livery, or a random free Livery, none if
// every one is taken. It is granted talk_write and talk_read, and no other
// Tool (ADR 0041). It is included nowhere until IncludeAgent.
func (h *Host) AddAgentProfile(ctx context.Context, handle string, e ProfileEdit) (AgentProfile, error) {
	if err := validHandle(handle); err != nil {
		return AgentProfile{}, err
	}
	if e.Provider == nil {
		return AgentProfile{}, onField(FieldProvider, invalidf("a Provider is required: the alias of the Provider it runs on"))
	}
	p := config.Profile{Tools: []string{config.ToolTalkWrite, config.ToolTalkRead}}
	if err := e.apply(&p); err != nil {
		return AgentProfile{}, err
	}
	if err := h.addProfile(handle, p, e.Livery); err != nil {
		return AgentProfile{}, err
	}
	return h.AgentProfile(ctx, handle)
}

// addProfile writes p as handle's new Agent Profile, scaffolds its
// BRIEF.md unless one is there, and gives it livery, as ProfileEdit.Livery
// is, nil for a random free one.
func (h *Host) addProfile(handle string, p config.Profile, livery *string) error {
	e := ProfileEdit{Livery: livery}
	if _, err := h.checkLivery(handle, e); err != nil {
		return err
	}
	path := h.p.AgentProfileFile(handle)
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%w: %q", ErrProfileExists, handle)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeProfile(path, p); err != nil {
		return err
	}
	if err := h.scaffoldBrief(handle); err != nil {
		return err
	}
	err := h.editLiveries(func(held map[string]string) error {
		if e.Livery == nil {
			delete(held, AgentParty(handle)) // a deleted profile's, left by a hand delete
			assign(held, AgentParty(handle))
			return nil
		}
		return setLivery(held, AgentParty(handle), *e.Livery)
	})
	if err != nil {
		// Taken since checkLivery: undo the add, keeping a BRIEF.md that was there.
		os.Remove(path)
		return err
	}
	return nil
}

// EditAgentProfile changes the fields of handle's Agent Profile e sets. A
// Handle is never renamed. A change to the profile, not to its Livery
// alone, clears its by: it is a person's (ADR 0048).
func (h *Host) EditAgentProfile(ctx context.Context, handle string, e ProfileEdit) (AgentProfile, error) {
	cur, err := h.readProfile(handle)
	if err != nil {
		return AgentProfile{}, err
	}
	p := cur
	if err := e.apply(&p); err != nil {
		return AgentProfile{}, err
	}
	livery, err := h.checkLivery(handle, e)
	if err != nil {
		return AgentProfile{}, err
	}
	profile := !reflect.DeepEqual(p, cur)
	if profile {
		p.By = ""
	}
	if !livery && !profile {
		return AgentProfile{}, fmt.Errorf("%w: %q", ErrProfileUnchanged, handle)
	}
	if profile {
		if err := writeProfile(h.p.AgentProfileFile(handle), p); err != nil {
			return AgentProfile{}, err
		}
	}
	if livery {
		err := h.editLiveries(func(held map[string]string) error {
			return setLivery(held, AgentParty(handle), *e.Livery)
		})
		if err != nil {
			return AgentProfile{}, err
		}
	}
	return h.AgentProfile(ctx, handle)
}

// DeleteAgentProfile frees handle's Livery and deletes its Agent Profile
// directory. It refuses, with a *ProfileIncludedError and changing
// nothing, while any Group or Conversation on this Node includes it.
func (h *Host) DeleteAgentProfile(ctx context.Context, handle string) error {
	if err := validHandle(handle); err != nil {
		return err
	}
	dir := h.p.AgentProfileDir(handle)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %q", ErrUnknownProfile, handle)
	} else if err != nil {
		return err
	}
	in, err := h.includers()
	if err != nil {
		return err
	}
	if len(in[handle]) > 0 {
		return &ProfileIncludedError{Handle: handle, In: in[handle]}
	}
	err = h.editLiveries(func(held map[string]string) error {
		delete(held, AgentParty(handle))
		return nil
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// AgentBrief is handle's Agent Brief, its BRIEF.md; "" if it has none.
func (h *Host) AgentBrief(ctx context.Context, handle string) (string, error) {
	if _, err := h.readProfile(handle); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(h.p.AgentBriefFile(handle))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

// SetAgentBrief writes brief as handle's BRIEF.md, and clears its
// profile's by: a person wrote it (ADR 0048). A summon reads it each time,
// so it takes effect at the next.
func (h *Host) SetAgentBrief(ctx context.Context, handle, brief string) error {
	p, err := h.readProfile(handle)
	if err != nil {
		return err
	}
	if err := writePrivate(h.p.AgentBriefFile(handle), []byte(brief)); err != nil {
		return err
	}
	if p.By == "" {
		return nil
	}
	p.By = ""
	return writeProfile(h.p.AgentProfileFile(handle), p)
}

// Grant grants handle a built-in Tool, or a Skill or MCP Server of a
// Plugin installed or built in as <plugin>/<name>, with secrets for an MCP
// Server (config.Profile.Grant), and returns what item is and the profile
// after. Granting what it has changes nothing; a change clears its by, as
// a person's write (ADR 0048). A Tool that would leave it
// included where its tier may not be is a *MisplacedError naming each
// such place, and writes nothing (ADR 0046).
func (h *Host) Grant(ctx context.Context, handle, item string, secrets []string) (GrantKind, AgentProfile, error) {
	return h.grant(ctx, handle, func(p config.Profile) (config.Profile, GrantKind, bool, error) {
		return p.Grant(h.p.PluginsDir(), item, secrets)
	})
}

// Revoke takes a Tool, Skill or MCP Server out of handle's grants
// (config.Profile.Revoke), and returns what item is and the profile after.
func (h *Host) Revoke(ctx context.Context, handle, item string) (GrantKind, AgentProfile, error) {
	return h.grant(ctx, handle, func(p config.Profile) (config.Profile, GrantKind, bool, error) {
		return p.Revoke(h.p.PluginsDir(), item)
	})
}

func (h *Host) grant(ctx context.Context, handle string, change func(config.Profile) (config.Profile, GrantKind, bool, error)) (GrantKind, AgentProfile, error) {
	p, err := h.readProfile(handle)
	if err != nil {
		return 0, AgentProfile{}, err
	}
	p, kind, changed, err := change(p)
	if err != nil {
		return kind, AgentProfile{}, err
	}
	if changed {
		p.By = ""
		if err := h.checkStaysPlaced(handle, p); err != nil {
			return kind, AgentProfile{}, err
		}
		if err := writeProfile(h.p.AgentProfileFile(handle), p); err != nil {
			return kind, AgentProfile{}, err
		}
	}
	a, err := h.AgentProfile(ctx, handle)
	return kind, a, err
}

// Inclusion is the list of Handles in force in one place after an include
// or exclude.
type Inclusion struct {
	Handles []string // never nil
}

// IncludeAgent adds handle, an Agent Profile on this Node, to the [agent]
// profiles of group's Group-level talk, or of Conversation conv. A
// Conversation's list is its own: one with none has no agents, and never
// follows the Group's (ADR 0046). The Group need not be served. A profile
// whose tier may not be included there is a *MisplacedError, and one that
// would leave a Job's agent no longer included where it answers is an
// AnswersError; either writes nothing.
func (h *Host) IncludeAgent(ctx context.Context, group, conv, handle string) (Inclusion, error) {
	if _, err := h.readProfile(handle); err != nil {
		return Inclusion{}, err
	}
	return h.editInclusion(group, conv, func(list []string) ([]string, error) {
		if slices.Contains(list, handle) {
			return list, nil
		}
		return append(list, handle), nil
	})
}

// ExcludeAgent takes handle out of the [agent] profiles of group's
// Group-level talk, or of Conversation conv. Excluding the last leaves an
// empty list, so no agent answers there. One that would take a Job's
// agent out of where it answers is an AnswersError, and writes nothing.
func (h *Host) ExcludeAgent(ctx context.Context, group, conv, handle string) (Inclusion, error) {
	if err := validHandle(handle); err != nil {
		return Inclusion{}, err
	}
	return h.editInclusion(group, conv, func(list []string) ([]string, error) {
		out := []string{}
		for _, x := range list {
			if x != handle {
				out = append(out, x)
			}
		}
		return out, nil
	})
}

// SetIncludedAgents replaces the [agent] profiles of group's Group-level
// talk, or of Conversation conv, with handles, each an Agent Profile on
// this Node, in their order; none leaves an empty list, so no agent
// answers there. It is refused as IncludeAgent's is when it adds a profile
// whose tier may not be included there, naming each, and as ExcludeAgent's
// when it would take a Job's agent out of where it answers.
func (h *Host) SetIncludedAgents(ctx context.Context, group, conv string, handles []string) (Inclusion, error) {
	list := []string{}
	for _, x := range handles {
		if _, err := h.readProfile(x); err != nil {
			return Inclusion{}, err
		}
		if !slices.Contains(list, x) {
			list = append(list, x)
		}
	}
	return h.editInclusion(group, conv, func([]string) ([]string, error) { return list, nil })
}

// IncludedAgents is the list of Handles in force in group's Group-level
// talk or Conversation conv: a Conversation's own, none if it has none.
func (h *Host) IncludedAgents(ctx context.Context, group, conv string) ([]string, error) {
	e, err := h.loadConfig(group, conv)
	if err != nil {
		return nil, err
	}
	if e.Workspace.Agent.Profiles == nil {
		return []string{}, nil
	}
	return e.Workspace.Agent.Profiles, nil
}

// editInclusion applies edit to the [agent] profiles of group's
// Group-level talk or Conversation conv and writes it back, keeping the
// file's other sections and never merging the Conversation's over the
// Group's. A list that adds a profile whose tier may not be included
// there is a *MisplacedError, and one that would take a Job's agent out of
// where it answers an AnswersError.
func (h *Host) editInclusion(group, conv string, edit func(list []string) ([]string, error)) (Inclusion, error) {
	if conv == GroupTalk {
		var list []string
		err := h.writeGroupConfig(group, func(c *config.Config) error {
			l, err := edit(c.Agent.Profiles)
			if err != nil {
				return err
			}
			if err := h.checkPlaced(Place{Group: group, Conversation: GroupTalk}, c.Agent.Profiles, l); err != nil {
				return err
			}
			if err := h.triggers(group).CheckAnswers(*c, config.ConversationGroup, l); err != nil {
				return err
			}
			c.Agent.Profiles, list = l, l
			return nil
		})
		if err != nil {
			return Inclusion{}, err
		}
		if list == nil {
			list = []string{}
		}
		return Inclusion{Handles: list}, nil
	}
	name, _, err := h.workspace(group, conv)
	if err != nil {
		return Inclusion{}, err
	}
	path := h.p.ConversationConfigFile(group, name)
	w, err := config.ReadWorkspace(path)
	if err != nil {
		return Inclusion{}, err
	}
	l, err := edit(w.Agent.Profiles)
	if err != nil {
		return Inclusion{}, err
	}
	if err := h.checkPlaced(Place{Group: group, Conversation: conv, Workspace: name}, w.Agent.Profiles, l); err != nil {
		return Inclusion{}, err
	}
	c, err := h.groupConfig(group)
	if err != nil {
		return Inclusion{}, err
	}
	if err := h.triggers(group).CheckAnswers(c, name, l); err != nil {
		return Inclusion{}, err
	}
	w.Agent.Profiles = l
	if err := mkdirPrivate(filepath.Dir(path)); err != nil {
		return Inclusion{}, err
	}
	if err := config.WriteWorkspace(path, w); err != nil {
		return Inclusion{}, err
	}
	if l == nil {
		l = []string{}
	}
	return Inclusion{Handles: l}, nil
}

// profileHandles is the Handle of every Agent Profile on this Node,
// sorted: each directory under agents/ named by a valid Handle and holding
// a config.toml.
func (h *Host) profileHandles() ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(h.p.AgentProfilesDir(), "*", "config.toml"))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if handle := filepath.Base(filepath.Dir(m)); config.ValidateHandle(handle) == nil {
			out = append(out, handle)
		}
	}
	sort.Strings(out)
	return out, nil
}

// readProfile is handle's Agent Profile config.toml.
func (h *Host) readProfile(handle string) (config.Profile, error) {
	if err := validHandle(handle); err != nil {
		return config.Profile{}, err
	}
	p, err := config.ReadProfile(h.p.AgentProfileFile(handle))
	if errors.Is(err, os.ErrNotExist) {
		return config.Profile{}, fmt.Errorf("%w: %q", ErrUnknownProfile, handle)
	}
	return p, err
}

func (h *Host) profileOf(handle string, p config.Profile, in []Place, livery string) AgentProfile {
	model, _ := p.Body["model"].(string)
	skills := p.Skills
	if skills == nil {
		skills = []string{}
	}
	mcp := map[string]MCPGrant{}
	for ref, g := range p.MCP {
		if g.Secrets == nil {
			g.Secrets = []string{}
		}
		mcp[ref] = g
	}
	if in == nil {
		in = []Place{}
	}
	return AgentProfile{Handle: handle, Provider: p.Provider, Model: model, MaxTurns: p.MaxTurns, Tools: append([]string{}, p.Tools...),
		Skills: skills, MCP: mcp, Body: p.Body, Dir: h.p.AgentProfileDir(handle), Livery: livery, IncludedIn: in, By: p.By}
}

// writeProfile writes p as the Agent Profile config.toml at path, making
// its directory and removing it again, if it made it, when the write is
// refused.
func writeProfile(path string, p config.Profile) error {
	dir := filepath.Dir(path)
	_, statErr := os.Stat(dir)
	if err := mkdirPrivate(dir); err != nil {
		return err
	}
	err := config.WriteProfile(path, p)
	if err != nil && errors.Is(statErr, os.ErrNotExist) {
		os.Remove(dir)
	}
	return err
}

// scaffoldBrief writes handle's BRIEF.md with a placeholder unless one is
// there.
func (h *Host) scaffoldBrief(handle string) error {
	f, err := os.OpenFile(h.p.AgentBriefFile(handle), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "# @%s\n\nYou are @%s, an agent in a DeFiOS Group's talk.\nDescribe your purpose here.\n", handle, handle); err != nil {
		return err
	}
	return f.Close()
}

// writePrivate writes data to path, mode 0600, through a temporary file
// renamed over it.
func writePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// includers is, by Handle, every place on this Node that includes it:
// each Group whose [agent] profiles lists it, and each Conversation whose
// own list does.
func (h *Host) includers() (map[string][]Place, error) {
	aliases, err := h.aliases()
	if err != nil {
		return nil, err
	}
	out := map[string][]Place{}
	for _, a := range aliases {
		c, err := config.ReadFile(h.p.GroupConfigFile(a))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, handle := range c.Agent.Profiles {
			out[handle] = append(out[handle], Place{Group: a, Conversation: GroupTalk})
		}
		files, err := config.ConversationFiles(h.p, a)
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			continue
		}
		ids := h.workspaceIDs(a)
		for _, path := range files {
			w, err := config.ReadWorkspace(path)
			if err != nil {
				return nil, err
			}
			name := filepath.Base(filepath.Dir(path))
			for _, handle := range w.Agent.Profiles {
				out[handle] = append(out[handle], Place{Group: a, Conversation: ids[name], Workspace: name})
			}
		}
	}
	for _, in := range out {
		sort.Slice(in, func(i, j int) bool {
			if in[i].Group != in[j].Group {
				return in[i].Group < in[j].Group
			}
			return in[i].Workspace < in[j].Workspace
		})
	}
	return out, nil
}

// workspaceIDs is each of group's Conversations' hex ID by its Workspace
// name; empty when the Group has no replica to read its Keys from.
func (h *Host) workspaceIDs(group string) map[string]string {
	keys, err := h.readKeys(group)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for id, name := range key.WorkspaceNames(keys) {
		out[name] = hex.EncodeToString(id[:])
	}
	return out
}

// workspace is the Keys of group and the Workspace name of its
// Conversation conv. A Conversation is its Key's, so one no Key has is
// key.ErrUnknown.
func (h *Host) workspace(group, conv string) (name string, keys []key.Key, err error) {
	id, err := conversationID(conv)
	if err != nil {
		return "", nil, err
	}
	if keys, err = h.readKeys(group); err != nil {
		return "", nil, err
	}
	name, ok := key.WorkspaceNames(keys)[[32]byte(id)]
	if !ok {
		return "", nil, fmt.Errorf("%w: no Key's Conversation is %s", key.ErrUnknown, conv)
	}
	return name, keys, nil
}

// loadConfig is the config in force in group's Group-level talk or
// Conversation conv. A Group with no config.toml is empty.
func (h *Host) loadConfig(group, conv string) (config.Effective, error) {
	if err := h.knownGroup(group); err != nil {
		return config.Effective{}, err
	}
	if conv == GroupTalk {
		return config.Load(h.p, group, nil, nil)
	}
	_, keys, err := h.workspace(group, conv)
	if err != nil {
		return config.Effective{}, err
	}
	id, _ := conversationID(conv)
	return config.Load(h.p, group, id, keys)
}

// writeGroupConfig applies change to group's config.toml, an absent one
// being empty, and writes it back. change sees non-nil Network and
// Provider maps; a change refused writes nothing.
func (h *Host) writeGroupConfig(group string, change func(*config.Config) error) error {
	if err := h.knownGroup(group); err != nil {
		return err
	}
	path := h.p.GroupConfigFile(group)
	cfg, err := config.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if cfg.Networks == nil {
		cfg.Networks = map[string]network.Network{}
	}
	if cfg.Providers == nil {
		cfg.Providers = map[string]config.Provider{}
	}
	if err := change(&cfg); err != nil {
		return err
	}
	if len(cfg.Networks) == 0 {
		cfg.Networks = nil
	}
	if len(cfg.Providers) == 0 {
		cfg.Providers = nil
	}
	if err := mkdirPrivate(filepath.Dir(path)); err != nil {
		return err
	}
	return config.WriteFile(path, cfg)
}

// writeConversationConfig applies change to the config.toml of the
// Conversation whose config e is, an absent one being empty, and writes it
// back; a change refused writes nothing.
func writeConversationConfig(e config.Effective, change func(*config.Workspace) error) error {
	path := e.ConversationFile()
	w, err := config.ReadWorkspace(path)
	if errors.Is(err, os.ErrNotExist) {
		w = config.Workspace{}
	} else if err != nil {
		return err
	}
	if err := change(&w); err != nil {
		return err
	}
	if err := mkdirPrivate(filepath.Dir(path)); err != nil {
		return err
	}
	return config.WriteWorkspace(path, w)
}
