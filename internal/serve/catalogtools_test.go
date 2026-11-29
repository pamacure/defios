package serve_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"defios.com/internal/config"
	"defios.com/internal/serve"
)

// catalogPair is agentPair with alice's @builder, in Group-level talk,
// granted plugin_list and secret_list, her serve giving secrets as this
// Group's Secret names, failing with fail when it is set. She has the
// audits Plugin installed, and the wallets Plugin, whose MCP Server ledger
// asks for $LEDGER_KEY.
func catalogPair(t *testing.T, secrets []string, fail error) (a *node, provider *fakeProvider) {
	t.Helper()
	a, _, _, provider = agentPairTuned(t, func(o *serve.Options) {
		o.SecretNames = func(context.Context) ([]string, error) { return secrets, fail }
	}, "builder")
	installAudits(t, a)
	dir := filepath.Join(a.paths.PluginsDir(), "wallets")
	writeConfig(t, filepath.Join(dir, "plugin.toml"), "name = \"wallets\"\nversion = \"1.0.0\"\ndescription = \"Hardware wallets\"\n\n"+
		"[mcp.ledger]\ncommand = \"ledger-mcp\"\ndescription = \"Talk to a Ledger.\"\nenv = [\"LEDGER_KEY\"]\n")
	writeConfig(t, a.paths.AgentProfileFile("builder"), "provider = \"claude\"\nmax_turns = 40\ntools = [\"talk_write\", \"plugin_list\", \"secret_list\"]\n\n[body]\nmodel = \"claude-test\"\nstream = true\nmax_tokens = 1024\n")
	return a, provider
}

// An agent lists each Plugin with the <plugin>/<name> of its Skills and
// MCP Servers, compactly; given a Plugin, it has each one's description
// and the Secrets a Server asks for (ADR 0048).
func TestAnAgentListsPlugins(t *testing.T) {
	a, provider := catalogPair(t, nil, nil)
	got := runCalls(t, a, provider, [][2]string{
		{"plugin_list", ``},
		{"plugin_list", `{"plugin":"audits"}`},
		{"plugin_list", `{"plugin":"wallets"}`},
	})
	for i, r := range got {
		if strings.Contains(r, `"is_error":true`) {
			t.Errorf("call %d refused: %s", i, r)
		}
	}
	all := unescaped(got[0])
	for _, want := range []string{
		`{"plugin":"audits","skills":["audits/erc20","audits/solana"],"mcp":[]}`,
		`{"plugin":"bitcoin","skills":["bitcoin/`,
		`"mcp":["bitcoin/tx"]}`,
		`{"plugin":"wallets","skills":[],"mcp":["wallets/ledger"]}`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("plugin_list lacks %s: %s", want, all)
		}
	}
	for _, not := range []string{"description", "Audit an ERC-20", "ledger-mcp", "LEDGER_KEY"} {
		if strings.Contains(all, not) {
			t.Errorf("plugin_list without input gives %q: %s", not, all)
		}
	}
	if audits, want := unescaped(got[1]), `{"plugin":"audits","description":"Contract audits",`+
		`"skills":[{"name":"audits/erc20","description":"Audit an ERC-20 transfer."},{"name":"audits/solana","description":"Audit a Solana transfer."}],"mcp":[]}`; !strings.Contains(audits, want) {
		t.Errorf("plugin_list audits gives %s; want %s", audits, want)
	}
	if wallets, want := unescaped(got[2]), `{"plugin":"wallets","description":"Hardware wallets","skills":[],`+
		`"mcp":[{"name":"wallets/ledger","description":"Talk to a Ledger.","secrets":["LEDGER_KEY"]}]}`; !strings.Contains(wallets, want) {
		t.Errorf("plugin_list wallets gives %s; want %s", wallets, want)
	}
}

// An agent lists this Group's Secret names, and nothing more of them.
func TestAnAgentListsSecretNames(t *testing.T) {
	a, provider := catalogPair(t, []string{"ANTHROPIC_KEY", "ETH_RPC"}, nil)
	got := runCalls(t, a, provider, [][2]string{{"secret_list", `{}`}})
	if r := unescaped(got[0]); strings.Contains(r, `"is_error":true`) || !strings.Contains(r, `["ANTHROPIC_KEY","ETH_RPC"]`) {
		t.Errorf("secret_list gives %s", r)
	}
}

// plugin_list refuses a Plugin this Node lacks, naming those it has, and
// either Tool refuses input it does not take, or Secrets it cannot read.
func TestCatalogToolsRefuse(t *testing.T) {
	a, provider := catalogPair(t, nil, errors.New("the Vault is locked"))
	cases := []struct{ tool, input, want string }{
		{"plugin_list", `{"plugin":"nope"}`, `\"nope\" is not installed: give one of audits, bitcoin, defios, ethereum, solana, wallets`},
		{"plugin_list", `{"all":true}`, `its input must be {} or {\"plugin\": `},
		{"secret_list", `{"all":true}`, "its input must be {}"},
		{"secret_list", `{}`, "the Vault is locked"},
	}
	calls := make([][2]string, len(cases))
	for i, c := range cases {
		calls[i] = [2]string{c.tool, c.input}
	}
	for i, r := range runCalls(t, a, provider, calls) {
		if !strings.Contains(r, `"is_error":true`) || !strings.Contains(r, cases[i].want) {
			t.Errorf("%s %s answered %s; want a refusal saying %s", cases[i].tool, cases[i].input, r, cases[i].want)
		}
	}
}

// Both are Group Tools, so a profile granting either is included only in
// Group-level talk (ADR 0046).
func TestCatalogToolsAreGroupTools(t *testing.T) {
	for _, name := range []string{config.ToolPluginList, config.ToolSecretList} {
		if tier := config.ToolTier(name); tier != config.TierGroup {
			t.Errorf("%s is a %s Tool; want Group", name, tier)
		}
	}
}
