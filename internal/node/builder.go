package node

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"defios.com/internal/config"
	"defios.com/internal/secret"
	"defios.com/internal/serve"
)

// BuilderProfiles is this Node's Agent Profiles as a serve's profile_
// Tools read and write them (ADR 0048). It writes the by the Tool sets,
// where a person's write through a front end clears it.
func (h *Host) BuilderProfiles() serve.Profiles { return builderProfiles{h} }

type builderProfiles struct{ h *Host }

func (b builderProfiles) ProfileList(ctx context.Context) ([]serve.ProfileRecord, error) {
	list, err := b.h.AgentProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]serve.ProfileRecord, len(list))
	for i, a := range list {
		p := config.Profile{Provider: a.Provider, MaxTurns: a.MaxTurns, Tools: a.Tools, Skills: a.Skills, MCP: a.MCP, Body: a.Body, By: a.By}
		r := serve.ProfileRecord{Handle: a.Handle, Profile: p, IncludedIn: make([]serve.ProfilePlace, len(a.IncludedIn))}
		for j, pl := range a.IncludedIn {
			r.IncludedIn[j] = serve.ProfilePlace{Group: pl.Group, Workspace: pl.Workspace}
		}
		out[i] = r
	}
	return out, nil
}

func (b builderProfiles) ProfileBrief(ctx context.Context, handle string) (string, error) {
	return b.h.AgentBrief(ctx, handle)
}

func (b builderProfiles) ProfileAdd(ctx context.Context, handle string, p config.Profile, brief *string) error {
	if err := validHandle(handle); err != nil {
		return err
	}
	p, err := b.checked(p)
	if err != nil {
		return err
	}
	if err := b.h.addProfile(handle, p, nil); err != nil {
		return err
	}
	return b.writeBrief(handle, brief)
}

func (b builderProfiles) ProfileEdit(ctx context.Context, handle string, p config.Profile, brief *string) error {
	if _, err := b.h.readProfile(handle); err != nil {
		return err
	}
	p, err := b.checked(p)
	if err != nil {
		return err
	}
	if err := b.included(handle); err != nil {
		return err
	}
	if err := writeProfile(b.h.p.AgentProfileFile(handle), p); err != nil {
		return err
	}
	return b.writeBrief(handle, brief)
}

func (b builderProfiles) ProfileDelete(ctx context.Context, handle string) error {
	err := b.h.DeleteAgentProfile(ctx, handle)
	var in *ProfileIncludedError
	if errors.As(err, &in) {
		return fmt.Errorf("%w: %w", serve.ErrProfileIncluded, err)
	}
	return err
}

// included refuses, with serve.ErrProfileIncluded, a write to handle's
// profile while anywhere includes it: checked as it writes, for a person
// may have included it since the Tool looked (ADR 0048).
func (b builderProfiles) included(handle string) error {
	in, err := b.h.includers()
	if err != nil {
		return err
	}
	if len(in[handle]) > 0 {
		return fmt.Errorf("%w: %w", serve.ErrProfileIncluded, &ProfileIncludedError{Handle: handle, In: in[handle]})
	}
	return nil
}

// writeBrief writes brief as handle's BRIEF.md, keeping its profile's by
// where SetAgentBrief clears it; nil writes nothing.
func (b builderProfiles) writeBrief(handle string, brief *string) error {
	if brief == nil {
		return nil
	}
	return writePrivate(b.h.p.AgentBriefFile(handle), []byte(*brief))
}

// grantKinds name each GrantKind in a refusal.
var grantKinds = map[GrantKind]string{GrantTool: "Tool", GrantSkill: "Skill", GrantMCP: "MCP Server"}

// checked is p as a person's add and grants would write it: its Provider
// and max_turns checked as ProfileEdit's, and each Tool, Skill and MCP
// Server granted in turn as Grant grants it, so a name no built-in Tool or
// installed Plugin has, a Secret its server does not ask for, or Tools of
// both tiers is refused.
func (b builderProfiles) checked(p config.Profile) (config.Profile, error) {
	e := ProfileEdit{Provider: &p.Provider}
	if p.MaxTurns != 0 {
		e.MaxTurns = &p.MaxTurns
	}
	out := config.Profile{Body: p.Body, By: p.By}
	if err := e.apply(&out); err != nil {
		return config.Profile{}, err
	}
	dir := b.h.p.PluginsDir()
	grant := func(field, item string, secrets []string, want GrantKind) error {
		next, kind, _, err := out.Grant(dir, item, secrets)
		if err == nil && kind != want {
			err = fmt.Errorf("%q is a %s, not a %s", item, grantKinds[kind], grantKinds[want])
		}
		if err != nil {
			return &InvalidError{Err: fmt.Errorf("%s: %w", field, err), Field: field}
		}
		out = next
		return nil
	}
	for _, t := range p.Tools {
		if err := grant("tools", t, nil, GrantTool); err != nil {
			return config.Profile{}, err
		}
	}
	for _, ref := range p.Skills {
		if err := grant("skills", ref, nil, GrantSkill); err != nil {
			return config.Profile{}, err
		}
	}
	for _, ref := range slices.Sorted(maps.Keys(p.MCP)) {
		if err := grant("mcp", ref, p.MCP[ref].Secrets, GrantMCP); err != nil {
			return config.Profile{}, err
		}
	}
	return out, nil
}

// BuilderProviders is group's Providers as a serve's provider_ Tools read
// them (ADR 0048), in Group-level talk, a key found with passphrase as
// serving finds it. What it gives back, errors included, holds no api_key
// reference or Secret value.
func (h *Host) BuilderProviders(group string, passphrase Passphrase) serve.Providers {
	return builderProviders{h: h, group: group, passphrase: passphrase}
}

type builderProviders struct {
	h          *Host
	group      string
	passphrase Passphrase
}

func (b builderProviders) ProviderList(ctx context.Context) ([]serve.ProviderInfo, error) {
	list, err := b.h.Providers(ctx, b.group, GroupTalk)
	if err != nil {
		return nil, err
	}
	out := make([]serve.ProviderInfo, len(list))
	for i, p := range list {
		out[i] = serve.ProviderInfo{Alias: p.Alias, Shape: p.Shape, URL: p.URL}
	}
	return out, nil
}

func (b builderProviders) ProviderModels(ctx context.Context, alias string) ([]string, error) {
	p, err := b.h.Provider(ctx, b.group, GroupTalk, alias)
	if err != nil {
		return nil, err
	}
	list, err := b.h.ProviderModels(ctx, b.group, GroupTalk, alias, b.passphrase)
	if err != nil {
		return nil, keyless(p.APIKey, err)
	}
	out := make([]string, len(list))
	for i, m := range list {
		out[i] = m.ID
	}
	return out, nil
}

// keyless is err from listing the models of a Provider whose api_key
// reference is ref, as a model may read it: a key found nowhere said so
// without naming it, else err's message, ref and the api_key field's name
// taken out, with no chain to
// reach what ProviderModels has redacted from it.
func keyless(ref string, err error) error {
	if errors.Is(err, secret.ErrUnresolved) || errors.Is(err, ErrNoPassphrase) || errors.Is(err, ErrLocked) {
		return errors.New("its API key cannot be found: ask a person to set its Secret")
	}
	msg := strings.ReplaceAll(err.Error(), "api_key", "API key")
	if ref != "" {
		msg = strings.ReplaceAll(msg, ref, "its API key")
	}
	return errors.New(msg)
}

// BuilderSecrets is group's Secret names as a serve's secret_list reads
// them (ADR 0048), as Secrets lists them with passphrase: names only,
// never a value or where it comes from.
func (h *Host) BuilderSecrets(group string, passphrase Passphrase) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		list, err := h.Secrets(ctx, group, passphrase)
		if err != nil {
			return nil, err
		}
		out := make([]string, len(list))
		for i, s := range list {
			out[i] = s.Name
		}
		return out, nil
	}
}
