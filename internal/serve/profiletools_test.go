package serve_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"defios.com/internal/config"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	defiosnode "defios.com/internal/node"
	"defios.com/internal/serve"
)

// profileTools grants the profile_ Tools.
const profileTools = `["talk_write", "profile_list", "profile_add", "profile_edit", "profile_delete"]`

// profilePair is agentPair with alice's @builder, in Group-level talk,
// granted the profile_ Tools, her serve reaching her Agent Profiles as
// node.Host does. @auditor is included in the Conversation of a Key whose
// alias is treasury; @draft, which @builder wrote, is included nowhere and
// runs on a Provider no Group has; and @hidden is included only in another
// Group, other.
func profilePair(t *testing.T) (a *node, provider *fakeProvider) {
	t.Helper()
	a, b, gid, provider := agentPairTuned(t, func(o *serve.Options) {
		if err := os.MkdirAll(filepath.Dir(o.Paths.IdentityFile()), 0o700); err != nil {
			t.Error(err)
		}
		if err := identity.WriteFile(o.Paths.IdentityFile(), o.Node.Public); err != nil {
			t.Error(err)
		}
		h, err := defiosnode.Open(o.Paths, defiosnode.Options{})
		if err != nil {
			t.Error(err)
			return
		}
		o.Profiles = h.BuilderProfiles()
	}, "builder")
	writeConfig(t, a.paths.AgentProfileFile("builder"), "provider = \"claude\"\nmax_turns = 40\ntools = "+profileTools+"\n\n[body]\nmodel = \"claude-test\"\nstream = true\nmax_tokens = 1024\n")
	for _, h := range []string{"auditor", "hidden"} {
		writeBrief(t, a, h)
		writeConfig(t, a.paths.AgentProfileFile(h), "provider = \"claude\"\ntools = [\"talk_write\"]\n")
	}
	writeBrief(t, a, "draft")
	writeConfig(t, a.paths.AgentProfileFile("draft"), "provider = \"gone\"\ntools = [\"talk_write\"]\nby = \"builder\"\n")
	writeConfig(t, a.paths.GroupConfigFile("other"), "[agent]\nprofiles = [\"hidden\"]\n")
	ws := mintKeyOf(t, a, b, gid, 0x33)
	waitWorkspace(t, a, ws)
	includeIn(t, a, ws, "auditor")
	if err := config.WriteKeyAlias(a.paths.ConversationConfigFile(group.ImplicitAlias, ws), "treasury"); err != nil {
		t.Fatal(err)
	}
	return a, provider
}

// unescaped is a Tool result as lastTurn gives it, its JSON string's
// quotes unescaped, to search.
func unescaped(r string) string { return strings.ReplaceAll(r, `\"`, `"`) }

// An agent lists, adds, edits and deletes Agent Profiles (ADR 0048): it
// sees those included nowhere and those this Group includes, each where
// this Group includes it, and one whole with its Agent Brief by Handle;
// what it writes has by its Handle; an add without a Brief scaffolds the
// placeholder, an edit without one keeps it.
func TestAnAgentBuildsAgentProfiles(t *testing.T) {
	a, provider := profilePair(t)
	got := runCalls(t, a, provider, [][2]string{
		{"profile_add", `{"handle":"scout","profile":{"provider":"claude","max_turns":5,"tools":["talk_write","sign_list"],"skills":["defios/write-triggers"],"body":{"model":"claude-x","max_tokens":2048}},"brief":"You scout."}`},
		{"profile_list", `{}`},
		{"profile_list", `{"handle":"scout"}`},
		{"profile_edit", `{"handle":"scout","profile":{"provider":"claude","tools":["talk_write","talk_read"]}}`},
		{"profile_list", `{"handle":"scout"}`},
		{"profile_add", `{"handle":"keeper","profile":{"provider":"claude","tools":["talk_write","job_list"]}}`},
		{"profile_delete", `{"handle":"draft"}`},
	})
	for i, r := range got {
		if strings.Contains(r, `"is_error":true`) {
			t.Errorf("call %d refused: %s", i, r)
		}
	}
	list := unescaped(got[1])
	for _, want := range []string{
		`{"handle":"auditor","provider":"claude","tools":["talk_write"],"skills":[],"mcp":{},"included_in":["treasury"]}`,
		`"handle":"builder","provider":"claude","model":"claude-test"`,
		`"included_in":["group"]`,
		`{"handle":"draft","provider":"gone (not in force)","tools":["talk_write"],"skills":[],"mcp":{},"by":"builder","included_in":[]}`,
		`{"handle":"scout","provider":"claude","model":"claude-x","tools":["talk_write","sign_list"],"skills":["defios/write-triggers"],"mcp":{},"by":"builder","included_in":[]}`,
	} {
		if !strings.Contains(list, want) {
			t.Errorf("profile_list lacks %s: %s", want, list)
		}
	}
	if strings.Contains(list, "hidden") || strings.Contains(list, "You ") {
		t.Errorf("profile_list gives another Group's profile, or a Brief: %s", list)
	}
	for _, want := range []string{`"handle":"scout"`, `"max_turns":5`, `"model":"claude-x"`, `"max_tokens":2048`, `"brief":"You scout."`, `"by":"builder"`} {
		if !strings.Contains(unescaped(got[2]), want) {
			t.Errorf("profile_list scout lacks %s: %s", want, got[2])
		}
	}
	if edited := unescaped(got[4]); !strings.Contains(edited, `"tools":["talk_write","talk_read"]`) || strings.Contains(edited, "max_turns") ||
		strings.Contains(edited, "body") || !strings.Contains(edited, `"brief":"You scout."`) {
		t.Errorf("an edit replaces the profile whole and keeps the Brief; read %s", edited)
	}
	p, err := config.ReadProfile(a.paths.AgentProfileFile("keeper"))
	if err != nil || p.By != "builder" || !slices.Equal(p.Tools, []string{"talk_write", "job_list"}) {
		t.Errorf("keeper reads %+v, %v", p, err)
	}
	if brief := readFile(t, filepath.Join(a.paths.AgentProfileDir("keeper"), "BRIEF.md")); !strings.Contains(brief, "You are @keeper") {
		t.Errorf("keeper's BRIEF.md is %q; want the placeholder", brief)
	}
	if _, err := os.Stat(a.paths.AgentProfileDir("draft")); !os.IsNotExist(err) {
		t.Errorf("draft not deleted: %v", err)
	}
}

// Each profile_ Tool refuses, saying why: a profile only another Group
// includes as no such profile, or as existing on add without saying
// where; one included anywhere as frozen, naming where this Group
// includes it; a Provider not in force here, naming those that are; a by
// given; and what a grant or the loader refuses. Nothing refused is
// written.
func TestAgentProfileToolsRefuse(t *testing.T) {
	a, provider := profilePair(t)
	dir := filepath.Dir(a.paths.AgentProfileDir("builder"))
	before := tree(t, dir)
	cases := []struct{ tool, input, want string }{
		{"profile_list", `{"all":true}`, `its input must be {}, or {\"handle\"`},
		{"profile_list", `{"handle":"hidden"}`, "no such Agent Profile @hidden"},
		{"profile_list", `{"handle":"missing"}`, "no such Agent Profile @missing"},
		{"profile_edit", `{"handle":"hidden","profile":{"provider":"claude"}}`, "no such Agent Profile @hidden"},
		{"profile_delete", `{"handle":"hidden"}`, "no such Agent Profile @hidden"},
		{"profile_add", `{"handle":"hidden","profile":{"provider":"claude"}}`, "an Agent Profile @hidden already exists: choose another Handle"},
		{"profile_add", `{"handle":"auditor","profile":{"provider":"claude"}}`, "an Agent Profile @auditor already exists: choose another Handle"},
		{"profile_edit", `{"handle":"missing","profile":{"provider":"claude"}}`, "no such Agent Profile @missing"},
		{"profile_edit", `{"handle":"auditor","profile":{"provider":"claude"}}`, "@auditor is included in treasury, so it is frozen"},
		{"profile_delete", `{"handle":"builder"}`, "@builder is included in group, so it is frozen and you may not change it: ask a person to exclude it there first"},
		{"profile_add", `{"handle":"x","profile":{"provider":"gpt"}}`, `\"gpt\" is not in force in this Group's Group-level talk: give one of claude`},
		{"profile_edit", `{"handle":"draft","profile":{"provider":"gone"}}`, `\"gone\" is not in force`},
		{"profile_add", `{"handle":"x","profile":{"provider":"claude","by":"auditor"}}`, "by is set to your Handle"},
		{"profile_add", `{"handle":"x","by":"auditor","profile":{"provider":"claude"}}`, "by is set to your Handle"},
		{"profile_add", `{"handle":"x","profile":{"provider":"claude","colour":"red"}}`, "unknown key colour"},
		{"profile_add", `{"handle":"x","profile":{"provider":"claude","tools":["sign_list","job_list"]}}`, "grants Key Tools (sign_list) and Group Tools (job_list)"},
		{"profile_add", `{"handle":"x","profile":{"provider":"claude","tools":["nope"]}}`, `tools: no Tool \"nope\"`},
		{"profile_add", `{"handle":"x","profile":{"provider":"claude","skills":["nope/skill"]}}`, `skills: no Plugin \"nope\" is installed`},
		{"profile_add", `{"handle":"x","profile":{"provider":"claude","max_turns":-1}}`, "max turns -1 must be a positive integer"},
		{"profile_add", `{"handle":"Bad Handle","profile":{"provider":"claude"}}`, "is not a valid Handle"},
		{"profile_add", `{"handle":"x","profile":{"provider":"claude"},"brief":7}`, "brief must be a string"},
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
	if after := tree(t, dir); after != before {
		t.Errorf("a refused write changed the Agent Profiles:\n%s\nwas\n%s", after, before)
	}
}

// tree is every file under dir with its contents, to compare.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		b.WriteString(path + "\n" + string(raw) + "\n")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
