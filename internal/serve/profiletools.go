package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"defios.com/internal/agent"
	"defios.com/internal/config"
)

// Profiles is this Node's Agent Profiles as the profile_ Tools read and
// write them (ADR 0048): node.Host's, which this package cannot import.
// The Tools decide what a builder may see and write; Profiles checks what
// it writes as it checks a person's.
type Profiles interface {
	// ProfileList is every Agent Profile on this Node, by Handle.
	ProfileList(ctx context.Context) ([]ProfileRecord, error)
	// ProfileBrief is handle's Agent Brief, "" for none.
	ProfileBrief(ctx context.Context, handle string) (string, error)
	// ProfileAdd adds p as handle's Agent Profile with a random free
	// Livery, and brief as its Agent Brief, nil for the placeholder.
	ProfileAdd(ctx context.Context, handle string, p config.Profile, brief *string) error
	// ProfileEdit replaces handle's Agent Profile with p, and its Agent
	// Brief with brief, nil to keep it. Like ProfileDelete, it refuses
	// with ErrProfileIncluded, writing nothing, while anywhere includes it.
	ProfileEdit(ctx context.Context, handle string, p config.Profile, brief *string) error
	// ProfileDelete deletes handle's Agent Profile.
	ProfileDelete(ctx context.Context, handle string) error
}

// ErrProfileIncluded: a Profiles write refused, at the write, because a
// place includes the profile.
var ErrProfileIncluded = errors.New("serve: the Agent Profile is included")

// ProfileRecord is one Agent Profile on this Node and every place that
// includes it, of any Group.
type ProfileRecord struct {
	Handle     string
	Profile    config.Profile
	IncludedIn []ProfilePlace
}

// ProfilePlace is a place that includes an Agent Profile: a Group's
// Group-level talk, Workspace "", or one of its Conversations by
// Workspace name.
type ProfilePlace struct {
	Group, Workspace string
}

// profileFields says what an Agent Profile holds, for the Tools'
// descriptions.
const profileFields = `provider (the alias of a Provider in force in this Group's Group-level talk), max_turns (optional, at least 1), ` +
	`tools (the built-in Tools it may call: talk_write to answer at all, and Key Tools or Group Tools but not both, for a profile granting Key Tools is included only in a Key's Conversation, and one granting Group Tools only in Group-level talk), ` +
	`skills (each <plugin>/<skill> of an installed Plugin), mcp (by <plugin>/<server>, each {"secrets": [<the Secret names its process gets>]}) and body (the request's other fields, model among them)`

// profileFrozen says why a builder writes only profiles included nowhere.
const profileFrozen = "Only a person includes an Agent Profile, and once anywhere includes it, it is frozen: you may write only one included nowhere. "

// Each profile_ Tool's description.
var profileToolDescriptions = map[string]string{
	config.ToolProfileList: "List the Agent Profiles you may see: those included nowhere, and those this Group includes. " +
		`With no input, one compact entry each, as JSON: [{"handle":"<Handle>","provider":"<alias>","model":"<Model ID>","tools":[…],"skills":[…],"mcp":{…},"by":"<Handle>","included_in":["group","<Key alias or Workspace name>"]}]. ` +
		`A provider not in force in this Group's Group-level talk reads "<alias> (not in force)". by is the agent that last wrote it, absent for a person's. ` +
		`Give {"handle": "<Handle>"} for that one whole: {"handle","profile":{<its config.toml keys, body included>},"brief":"<its Agent Brief>","by","included_in"}. Read-only.`,
	config.ToolProfileAdd: "Add an Agent Profile to this Node, by a Handle no profile has: lowercase letters and digits, joined by - or _. " +
		"Give profile, a JSON object of its config.toml keys: " + profileFields + ". " +
		"Give brief, its Agent Brief in Markdown: who it is and how it works; left out, a placeholder is written. " +
		"by is set to your Handle; do not give it. It is given a random free Livery. " + profileFrozen +
		"What you add answers nowhere until a person includes it. A refusal says what to correct.",
	config.ToolProfileEdit: "Replace an Agent Profile with profile, whole, as profile_add takes it: keys you leave out are unset. " +
		"Give brief to replace its Agent Brief; left out, it is kept. A Handle is never renamed. by is set to your Handle. " + profileFrozen +
		"A refusal says what to correct.",
	config.ToolProfileDelete: "Delete an Agent Profile, its config.toml and Agent Brief, by Handle. " + profileFrozen,
}

// Each profile_ Tool's input.
var (
	profileListSchema = json.RawMessage(`{"type":"object","properties":{"handle":{"type":"string","description":"Give one profile whole, with its Agent Brief."}},"additionalProperties":false}`)
	profileSetSchema  = json.RawMessage(`{"type":"object","properties":{"handle":{"type":"string","description":"The profile's Handle."},` +
		`"profile":{"type":"object","description":"The profile, with its config.toml keys."},` +
		`"brief":{"type":"string","description":"Its Agent Brief, in Markdown."}},"required":["handle","profile"],"additionalProperties":false}`)
	profileDeleteSchema = json.RawMessage(`{"type":"object","properties":{"handle":{"type":"string","description":"The profile's Handle."}},"required":["handle"],"additionalProperties":false}`)
)

// profileTool is profile_ Tool name for handle's run, ok false if name is
// none. It acts for the served Group, for it runs only in Group-level
// talk, as placed has checked.
func (s *server) profileTool(name, handle string) (agent.Tool, bool) {
	t := agent.Tool{Name: name, Description: profileToolDescriptions[name]}
	switch name {
	case config.ToolProfileList:
		t.Schema, t.Call = profileListSchema, s.profileListTool
	case config.ToolProfileAdd, config.ToolProfileEdit:
		t.Schema, t.Call = profileSetSchema, s.profileSetTool(name == config.ToolProfileEdit, handle)
	case config.ToolProfileDelete:
		t.Schema, t.Call = profileDeleteSchema, s.profileDeleteTool
	default:
		return agent.Tool{}, false
	}
	return t, true
}

// profileView is what the profile_ Tools read of this Node's Agent
// Profiles as they are when called: each, and where this Group includes
// it.
type profileView struct {
	all    []ProfileRecord
	places keyPlaces
}

// profileView reads the Agent Profiles and this Group's Keys.
func (s *server) profileView(ctx context.Context) (profileView, error) {
	if s.opts.Profiles == nil {
		return profileView{}, errors.New("this Node's Agent Profiles cannot be reached from its serve")
	}
	all, err := s.opts.Profiles.ProfileList(ctx)
	if err != nil {
		return profileView{}, err
	}
	places, err := s.keyPlaces()
	if err != nil {
		return profileView{}, err
	}
	return profileView{all: all, places: places}, nil
}

// visible is the profile handle names that a builder in group may see:
// one included nowhere, or somewhere in group. One included only in other
// Groups is as none, so its existence does not leak into group's talk.
func (v profileView) visible(group, handle string) (ProfileRecord, bool) {
	for _, r := range v.all {
		if r.Handle != handle {
			continue
		}
		if len(r.IncludedIn) == 0 {
			return r, true
		}
		for _, p := range r.IncludedIn {
			if p.Group == group {
				return r, true
			}
		}
		return ProfileRecord{}, false
	}
	return ProfileRecord{}, false
}

// exists reports whether any profile, visible or not, has handle.
func (v profileView) exists(handle string) bool {
	return slices.ContainsFunc(v.all, func(r ProfileRecord) bool { return r.Handle == handle })
}

// includedHere names the places of group that include r, as the Trigger
// Tools name them: "group", or a Key's alias, else its Workspace name.
func (v profileView) includedHere(group string, r ProfileRecord) []string {
	out := []string{}
	for _, p := range r.IncludedIn {
		switch {
		case p.Group != group:
		case p.Workspace == "":
			out = append(out, config.ConversationGroup)
		default:
			name := p.Workspace
			if alias := v.places.aliasesOf([]string{name})[name]; alias != "" {
				name = alias
			}
			out = append(out, name)
		}
	}
	return out
}

// noProfile is the refusal of a Handle no visible profile has.
func noProfile(handle string) error {
	return fmt.Errorf("no such Agent Profile @%s", handle)
}

// writable refuses a write to handle's profile unless a builder in group
// sees it and nothing includes it (ADR 0048).
func (v profileView) writable(group, handle string) error {
	r, ok := v.visible(group, handle)
	if !ok {
		return noProfile(handle)
	}
	if len(r.IncludedIn) > 0 {
		return fmt.Errorf("@%s is included in %s, so it is frozen and you may not change it: ask a person to exclude it there first",
			handle, strings.Join(v.includedHere(group, r), ", "))
	}
	return nil
}

// ProfileListEntry is one profile profile_list gives with no input.
type ProfileListEntry struct {
	Handle     string                     `json:"handle"`
	Provider   string                     `json:"provider"`
	Model      string                     `json:"model,omitempty"`
	Tools      []string                   `json:"tools"`
	Skills     []string                   `json:"skills"`
	MCP        map[string]config.MCPGrant `json:"mcp"`
	By         string                     `json:"by,omitempty"`
	IncludedIn []string                   `json:"included_in"`
}

// ProfileFull is one profile whole, as profile_list gives it by Handle.
type ProfileFull struct {
	Handle     string         `json:"handle"`
	Profile    map[string]any `json:"profile"`
	Brief      string         `json:"brief"`
	By         string         `json:"by,omitempty"`
	IncludedIn []string       `json:"included_in"`
}

// profileListTool is profile_list: the profiles a builder here sees,
// compact, or one whole by Handle.
func (s *server) profileListTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Handle *string `json:"handle"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if len(bytes.TrimSpace(input)) > 0 && dec.Decode(&in) != nil {
		return "", errors.New(`its input must be {}, or {"handle": "<Handle>"}`)
	}
	v, err := s.profileView(ctx)
	if err != nil {
		return "", err
	}
	group := s.opts.Alias
	if in.Handle != nil {
		r, ok := v.visible(group, *in.Handle)
		if !ok {
			return "", noProfile(*in.Handle)
		}
		fields, err := tomlFields(r.Profile)
		if err != nil {
			return "", err
		}
		brief, err := s.opts.Profiles.ProfileBrief(ctx, r.Handle)
		if err != nil {
			return "", toolError(err)
		}
		return toolJSON(ProfileFull{Handle: r.Handle, Profile: fields, Brief: brief, By: r.Profile.By, IncludedIn: v.includedHere(group, r)})
	}
	providers, err := s.providersInForce()
	if err != nil {
		return "", toolError(err)
	}
	out := []ProfileListEntry{}
	for _, r := range v.all {
		if _, ok := v.visible(group, r.Handle); !ok {
			continue
		}
		p := r.Profile
		model, _ := p.Body["model"].(string)
		provider := p.Provider
		if !slices.Contains(providers, provider) {
			provider += " (not in force)"
		}
		e := ProfileListEntry{Handle: r.Handle, Provider: provider, Model: model, Tools: nonNil(p.Tools), Skills: nonNil(p.Skills),
			MCP: map[string]config.MCPGrant{}, By: p.By, IncludedIn: v.includedHere(group, r)}
		for ref, g := range p.MCP {
			g.Secrets = nonNil(g.Secrets)
			e.MCP[ref] = g
		}
		out = append(out, e)
	}
	return toolJSON(out)
}

// nonNil is l, or none for nil, so JSON gives [] and not null.
func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// providersInForce are the Provider aliases in force in the served
// Group's Group-level talk, sorted.
func (s *server) providersInForce() ([]string, error) {
	e, err := s.load(nil, nil)
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(e.Workspace.Providers)), nil
}

// profileSetTool is profile_add, or with edit profile_edit, for handle's
// run: the profile given, its by handle.
func (s *server) profileSetTool(edit bool, handle string) func(context.Context, json.RawMessage) (string, error) {
	return func(ctx context.Context, input json.RawMessage) (string, error) {
		const shape = `its input must be {"handle": "<Handle>", "profile": {<its config.toml keys>}, "brief": "<optional Agent Brief>"}`
		var in map[string]json.RawMessage
		if err := json.Unmarshal(input, &in); err != nil || in == nil {
			return "", errors.New(shape)
		}
		if _, ok := in["by"]; ok {
			return "", errors.New("by is set to your Handle: leave it out")
		}
		var target string
		if err := json.Unmarshal(in["handle"], &target); err != nil || target == "" || in["profile"] == nil {
			return "", errors.New(shape)
		}
		known := 2
		var brief *string
		if raw, ok := in["brief"]; ok {
			if err := json.Unmarshal(raw, &brief); err != nil || brief == nil {
				return "", errors.New("brief must be a string: the Agent Brief, in Markdown")
			}
			known++
		}
		if len(in) != known {
			return "", errors.New(shape)
		}
		var p config.Profile
		if err := fromFields(in["profile"], &p); err != nil {
			return "", fmt.Errorf("profile: %w", err)
		}
		v, err := s.profileView(ctx)
		if err != nil {
			return "", err
		}
		if edit {
			if err := v.writable(s.opts.Alias, target); err != nil {
				return "", err
			}
		} else if v.exists(target) {
			return "", fmt.Errorf("an Agent Profile @%s already exists: choose another Handle", target)
		}
		providers, err := s.providersInForce()
		if err != nil {
			return "", toolError(err)
		}
		if !slices.Contains(providers, p.Provider) {
			if len(providers) == 0 {
				return "", errors.New("profile: provider: no Provider is in force in this Group's Group-level talk: ask a person to add one")
			}
			return "", fmt.Errorf("profile: provider: %q is not in force in this Group's Group-level talk: give one of %s", p.Provider, strings.Join(providers, ", "))
		}
		p.By = handle
		if !edit {
			if err := s.opts.Profiles.ProfileAdd(ctx, target, p, brief); err != nil {
				return "", toolError(err)
			}
			return fmt.Sprintf("Agent Profile @%s added: it answers nowhere until a person includes it.", target), nil
		}
		if err := s.opts.Profiles.ProfileEdit(ctx, target, p, brief); err != nil {
			return "", s.writeRefused(ctx, target, err)
		}
		return fmt.Sprintf("Agent Profile @%s edited.", target), nil
	}
}

// profileDeleteTool is profile_delete.
func (s *server) profileDeleteTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Handle string `json:"handle"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Handle == "" {
		return "", errors.New(`its input must be {"handle": "<Handle>"}`)
	}
	v, err := s.profileView(ctx)
	if err != nil {
		return "", err
	}
	if err := v.writable(s.opts.Alias, in.Handle); err != nil {
		return "", err
	}
	if err := s.opts.Profiles.ProfileDelete(ctx, in.Handle); err != nil {
		return "", s.writeRefused(ctx, in.Handle, err)
	}
	return fmt.Sprintf("Agent Profile @%s deleted.", in.Handle), nil
}

// writeRefused is err from a write to handle's profile as a Tool error:
// one refused as included since the Tool checked, by where this Group
// includes it now.
func (s *server) writeRefused(ctx context.Context, handle string, err error) error {
	if !errors.Is(err, ErrProfileIncluded) {
		return toolError(err)
	}
	v, verr := s.profileView(ctx)
	if verr != nil {
		return verr
	}
	if werr := v.writable(s.opts.Alias, handle); werr != nil {
		return werr
	}
	return err
}
