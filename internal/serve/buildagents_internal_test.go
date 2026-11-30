package serve

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"defios.com/internal/agent"
	"defios.com/internal/config"
	"defios.com/internal/plugin"
	"defios.com/plugins"
)

// buildAgentsSkill is the built-in defios/build-agents Skill's SKILL.md.
func buildAgentsSkill(t *testing.T) string {
	t.Helper()
	b, err := fs.ReadFile(plugins.FS, "defios/skills/build-agents/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// backticked is every `code` span of md.
func backticked(md string) []string {
	var out []string
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(md, -1) {
		out = append(out, m[1])
	}
	return out
}

// The build-agents Skill names only Tools that exist, and names each Tool
// a builder uses, each Key Tool and each talk_ Tool (ADR 0046, ADR 0048).
func TestBuildAgentsNamesRealTools(t *testing.T) {
	spans := backticked(buildAgentsSkill(t))
	tools := append(slices.Clone(config.Tools), config.ToolSkillLoad)
	tool := regexp.MustCompile(`^(talk|sign|network|key|job|hook|schedule|skill|profile|provider|plugin|secret|session)_[a-z_]+$`)
	for _, s := range spans {
		if tool.MatchString(s) && !slices.Contains(tools, s) {
			t.Errorf("`%s` is no Tool", s)
		}
	}
	want := []string{config.ToolProfileList, config.ToolProfileAdd, config.ToolProfileEdit, config.ToolProfileDelete,
		config.ToolProviderList, config.ToolProviderModels, config.ToolPluginList, config.ToolSecretList, config.ToolSkillLoad,
		config.ToolTalkRead, config.ToolTalkWrite, config.ToolTalkSummon, config.ToolTalkParties, config.ToolJobRuns, config.ToolKeyList}
	for _, name := range append(want, config.KeyTools...) {
		if !slices.Contains(spans, name) {
			t.Errorf("Tool %s is not named", name)
		}
	}
}

// The build-agents Skill's Profile fields section lists exactly an Agent
// Profile's config.toml keys, less by, which the Tools set (ADR 0048).
func TestBuildAgentsListsEveryProfileField(t *testing.T) {
	var want []string
	rt := reflect.TypeOf(config.Profile{})
	for i := range rt.NumField() {
		if k, _, _ := strings.Cut(rt.Field(i).Tag.Get("toml"), ","); k != "" && k != "by" {
			want = append(want, k)
		}
	}
	_, section, ok := strings.Cut(buildAgentsSkill(t), "### Profile fields\n")
	if !ok {
		t.Fatal("no ### Profile fields section")
	}
	section, _, _ = strings.Cut(section, "\n#")
	var got []string
	for _, m := range regexp.MustCompile("(?m)^- `([a-z_]+)`:").FindAllStringSubmatch(section, -1) {
		got = append(got, m[1])
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("Profile fields listed %v, want %v", got, want)
	}
}

// The build-agents Skill names every field the profile_, provider_ and
// plugin_list Tools give, and every API Shape a Provider's shape may be.
func TestBuildAgentsNamesWhatTheToolsGive(t *testing.T) {
	spans := backticked(buildAgentsSkill(t))
	for _, v := range []any{ProfileListEntry{}, ProfileFull{}, ProviderInfo{}, pluginEntry{}, pluginDetail{}, pluginSkill{}, pluginServer{}} {
		rt := reflect.TypeOf(v)
		for i := range rt.NumField() {
			if k, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ","); !slices.Contains(spans, k) {
				t.Errorf("%s's field %s is not named", rt.Name(), k)
			}
		}
	}
	for _, s := range []agent.Shape{agent.Messages, agent.ChatCompletions, agent.Responses} {
		if !slices.Contains(spans, s.Name) {
			t.Errorf("API Shape %s is not named", s.Name)
		}
	}
}

// The build-agents Skill's examples are profile_add inputs: a valid
// Handle, a profile config.toml accepts granting only Skills a built-in
// Plugin offers, and a brief (ADR 0048).
func TestBuildAgentsExamplesAreProfiles(t *testing.T) {
	examples := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllStringSubmatch(buildAgentsSkill(t), -1)
	if len(examples) == 0 {
		t.Fatal("no example")
	}
	all, err := plugin.All(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var offered []string
	for _, p := range all {
		for _, sk := range p.Skills {
			offered = append(offered, p.Name+"/"+sk.Name)
		}
	}
	for _, m := range examples {
		var in struct {
			Handle  string          `json:"handle"`
			Profile json.RawMessage `json:"profile"`
			Brief   string          `json:"brief"`
		}
		dec := json.NewDecoder(strings.NewReader(m[1]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil || in.Profile == nil || in.Brief == "" {
			t.Fatalf("example %s is not {handle, profile, brief}: %v", m[1], err)
		}
		if err := config.ValidateHandle(in.Handle); err != nil {
			t.Errorf("example %s: %v", in.Handle, err)
		}
		var p config.Profile
		if err := fromFields(in.Profile, &p); err != nil {
			t.Fatalf("example %s: %v", in.Handle, err)
		}
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := config.WriteProfile(path, p); err != nil {
			t.Fatalf("example %s: %v", in.Handle, err)
		}
		if _, err := config.ReadProfile(path); err != nil {
			t.Fatalf("example %s does not load: %v", in.Handle, err)
		}
		for _, sk := range p.Skills {
			if !slices.Contains(offered, sk) {
				t.Errorf("example %s grants %s, which no built-in Plugin offers", in.Handle, sk)
			}
		}
		if _, ok := p.Body["model"].(string); !ok {
			t.Errorf("example %s sets no model", in.Handle)
		}
	}
}
