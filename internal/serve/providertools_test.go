package serve_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"defios.com/internal/config"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	defiosnode "defios.com/internal/node"
	"defios.com/internal/serve"
)

// The Secret values providerPair's Providers are called with, which no
// Tool may give back, and the references to them, which it may: secret_list
// gives every Secret's name.
const (
	listerKey    = "sk-lister-secret"
	brokenKey    = "sk-broken-secret"
	listerKeyRef = "$LISTER_KEY"
	brokenKeyRef = "$BROKEN_KEY"
	missingRef   = "$MISSING_KEY"
)

// providerPair is agentPair with alice's @builder, in Group-level talk,
// granted provider_list and provider_models, her serve reaching her
// Providers as node.Host does, its environment holding the Providers'
// keys. Besides "claude", the Group has "lister", whose models API lists
// two models given its key; "broken", whose models API refuses, echoing
// the key it was sent; and "nokey", whose key is set nowhere.
func providerPair(t *testing.T) (a *node, provider *fakeProvider) {
	t.Helper()
	models := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-api-key")
		switch {
		case strings.HasPrefix(r.URL.Path, "/lister/") && key == listerKey:
			fmt.Fprint(w, `{"data":[{"id":"model-b","display_name":"B"},{"id":"model-a"}],"has_more":false}`)
		default:
			http.Error(w, `{"error":"invalid x-api-key `+key+`"}`, http.StatusUnauthorized)
		}
	}))
	t.Cleanup(models.Close)
	env := map[string]string{"LISTER_KEY": listerKey, "BROKEN_KEY": brokenKey}
	a, _, _, provider = agentPairTuned(t, func(o *serve.Options) {
		if err := os.MkdirAll(filepath.Dir(o.Paths.IdentityFile()), 0o700); err != nil {
			t.Error(err)
		}
		if err := identity.WriteFile(o.Paths.IdentityFile(), o.Node.Public); err != nil {
			t.Error(err)
		}
		h, err := defiosnode.Open(o.Paths, defiosnode.Options{Getenv: func(k string) string { return env[k] }})
		if err != nil {
			t.Error(err)
			return
		}
		o.Providers = h.BuilderProviders(group.ImplicitAlias, func() (string, bool, error) { return "", false, nil })
	}, "builder")
	writeConfig(t, a.paths.AgentProfileFile("builder"), "provider = \"claude\"\nmax_turns = 40\ntools = [\"talk_write\", \"provider_list\", \"provider_models\"]\n\n[body]\nmodel = \"claude-test\"\nstream = true\nmax_tokens = 1024\n")
	cfg := readFile(t, a.paths.GroupConfigFile(group.ImplicitAlias))
	for _, p := range []struct{ alias, ref string }{{"lister", listerKeyRef}, {"broken", brokenKeyRef}, {"nokey", missingRef}} {
		cfg += fmt.Sprintf("\n[providers.%s]\nbase_url = %q\napi_path = \"/v1/messages\"\napi_key = %q\n", p.alias, models.URL+"/"+p.alias, p.ref)
	}
	writeConfig(t, a.paths.GroupConfigFile(group.ImplicitAlias), cfg)
	return a, provider
}

// noKeyMaterial fails t if r holds a Secret value.
func noKeyMaterial(t *testing.T, what, r string) {
	t.Helper()
	for _, k := range []string{listerKey, brokenKey, "sk-alice"} {
		if strings.Contains(r, k) {
			t.Errorf("%s gives %q: %s", what, k, r)
		}
	}
}

// An agent lists the Providers in force in this Group's Group-level talk,
// each by alias, API Shape, URL and the Secret its key is, and a
// Provider's Model IDs, sorted (ADR 0048); neither gives a key.
func TestAnAgentListsProvidersAndTheirModels(t *testing.T) {
	a, provider := providerPair(t)
	got := runCalls(t, a, provider, [][2]string{
		{"provider_list", `{}`},
		{"provider_models", `{"provider":"lister"}`},
	})
	for i, r := range got {
		if strings.Contains(r, `"is_error":true`) {
			t.Errorf("call %d refused: %s", i, r)
		}
		noKeyMaterial(t, fmt.Sprint("call ", i), r)
	}
	list := unescaped(got[0])
	for _, want := range []string{
		`[{"alias":"broken","shape":"messages","url":"http://`,
		`/broken/v1/messages","secret":"BROKEN_KEY"}`,
		`{"alias":"claude","shape":"messages","url":"` + provider.URL + `/v1/messages","secret":"ANTHROPIC_KEY"}`,
		`{"alias":"lister","shape":"messages","url":"`,
		`/nokey/v1/messages","secret":"MISSING_KEY"}`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("provider_list lacks %s: %s", want, list)
		}
	}
	if models := unescaped(got[1]); !strings.Contains(models, `["model-a","model-b"]`) || strings.Contains(models, `"B"`) {
		t.Errorf("provider_models gives %s; want the Model IDs only, sorted", models)
	}
}

// provider_models refuses an alias not in force, naming those that are,
// and gives a Provider's failure, or a key found nowhere, naming its
// Secret, as a Tool error with no key in it.
func TestProviderToolsRefuse(t *testing.T) {
	a, provider := providerPair(t)
	cases := []struct{ tool, input, want string }{
		{"provider_list", `{"all":true}`, "its input must be {}"},
		{"provider_models", `{}`, `its input must be {\"provider\": `},
		{"provider_models", `{"provider":"gpt"}`, `\"gpt\" is not in force in this Group's Group-level talk: give one of broken, claude, lister, nokey`},
		{"provider_models", `{"provider":"broken"}`, "401 Unauthorized"},
		{"provider_models", `{"provider":"nokey"}`, "its API key, Secret MISSING_KEY, cannot be found: ask a person to set it"},
	}
	calls := make([][2]string, len(cases))
	for i, c := range cases {
		calls[i] = [2]string{c.tool, c.input}
	}
	for i, r := range runCalls(t, a, provider, calls) {
		if !strings.Contains(r, `"is_error":true`) || !strings.Contains(r, cases[i].want) {
			t.Errorf("%s %s answered %s; want a refusal saying %s", cases[i].tool, cases[i].input, r, cases[i].want)
		}
		noKeyMaterial(t, cases[i].tool+" "+cases[i].input, r)
	}
}

// Both provider_ Tools are Group Tools, so a profile granting either is
// included only in Group-level talk (ADR 0046).
func TestProviderToolsAreGroupTools(t *testing.T) {
	for _, name := range []string{config.ToolProviderList, config.ToolProviderModels} {
		if tier := config.ToolTier(name); tier != config.TierGroup {
			t.Errorf("%s is a %s Tool; want Group", name, tier)
		}
	}
}
