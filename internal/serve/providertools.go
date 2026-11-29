package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"defios.com/internal/agent"
	"defios.com/internal/config"
)

// Providers is the served Group's Providers as provider_list and
// provider_models read them (ADR 0048): node.Host's, which this package
// cannot import. No Tool writes a Provider, so no credential passes
// through a model's turn.
type Providers interface {
	// ProviderList is each Provider in force in the Group's Group-level
	// talk, by alias.
	ProviderList(ctx context.Context) ([]ProviderInfo, error)
	// ProviderModels is the Model IDs Provider alias serves, sorted,
	// called with its key, found as serving finds it. Its error holds no
	// key.
	ProviderModels(ctx context.Context, alias string) ([]string, error)
}

// ProviderInfo is what provider_list gives of a Provider: never its key
// or body.
type ProviderInfo struct {
	Alias string `json:"alias"`
	Shape string `json:"shape"` // the API Shape its api_path picks
	URL   string `json:"url"`   // where it is called
	// Secret is the name of the Secret its api_key references, as
	// secret_list gives it; "" for none.
	Secret string `json:"secret,omitempty"`
}

// Each provider_ Tool's description.
var providerToolDescriptions = map[string]string{
	config.ToolProviderList: `List the Providers in force in this Group's Group-level talk, as JSON: [{"alias":"<alias>","shape":"<API Shape>","url":"<where it is called>","secret":"<the Secret its API key is, if any>"}]. ` +
		"An Agent Profile's provider is one of these aliases. Read-only.",
	config.ToolProviderModels: `List the Model IDs a Provider serves, sorted, as JSON: ["<Model ID>", …]. Give {"provider": "<alias>"}, one provider_list gives. ` +
		"An Agent Profile's body sets one as its model. Read-only.",
}

// Each provider_ Tool's input.
var (
	providerListSchema   = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	providerModelsSchema = json.RawMessage(`{"type":"object","properties":{"provider":{"type":"string","description":"The Provider's alias."}},"required":["provider"],"additionalProperties":false}`)
)

// providerTool is provider_ Tool name, ok false if name is none. It reads
// the served Group's Providers, for it runs only in Group-level talk.
func (s *server) providerTool(name string) (agent.Tool, bool) {
	t := agent.Tool{Name: name, Description: providerToolDescriptions[name]}
	switch name {
	case config.ToolProviderList:
		t.Schema, t.Call = providerListSchema, s.providerListTool
	case config.ToolProviderModels:
		t.Schema, t.Call = providerModelsSchema, s.providerModelsTool
	default:
		return agent.Tool{}, false
	}
	return t, true
}

// providers is s's Providers, refusing when its serve has none.
func (s *server) providers() (Providers, error) {
	if s.opts.Providers == nil {
		return nil, errors.New("this Group's Providers cannot be reached from its serve")
	}
	return s.opts.Providers, nil
}

// providerListTool is provider_list.
func (s *server) providerListTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct{}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if len(bytes.TrimSpace(input)) > 0 && dec.Decode(&in) != nil {
		return "", errors.New("its input must be {}")
	}
	p, err := s.providers()
	if err != nil {
		return "", err
	}
	list, err := p.ProviderList(ctx)
	if err != nil {
		return "", toolError(err)
	}
	if list == nil {
		list = []ProviderInfo{}
	}
	return toolJSON(list)
}

// providerModelsTool is provider_models: refused for an alias not in
// force, which it names those that are.
func (s *server) providerModelsTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Provider string `json:"provider"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Provider == "" {
		return "", errors.New(`its input must be {"provider": "<alias>"}`)
	}
	p, err := s.providers()
	if err != nil {
		return "", err
	}
	aliases, err := s.providersInForce()
	if err != nil {
		return "", toolError(err)
	}
	if !slices.Contains(aliases, in.Provider) {
		return "", notInForce(in.Provider, aliases)
	}
	ids, err := p.ProviderModels(ctx, in.Provider)
	if err != nil {
		return "", err // as given: keyless already, and to be kept so
	}
	if ids == nil {
		ids = []string{}
	}
	return toolJSON(ids)
}

// notInForce refuses alias, a Provider not in force in the served Group's
// Group-level talk, naming those that are, aliases.
func notInForce(alias string, aliases []string) error {
	if len(aliases) == 0 {
		return errors.New("no Provider is in force in this Group's Group-level talk: ask a person to add one")
	}
	return fmt.Errorf("%q is not in force in this Group's Group-level talk: give one of %s", alias, strings.Join(aliases, ", "))
}
