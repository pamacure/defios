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
	"defios.com/internal/plugin"
)

// Each catalog Tool's description.
var catalogToolDescriptions = map[string]string{
	config.ToolPluginList: `List this Node's Plugins, built in and installed, as JSON: [{"plugin":"<plugin>","skills":["<plugin>/<skill>", …],"mcp":["<plugin>/<server>", …]}]. ` +
		`An Agent Profile's skills and mcp grant these. Give {"plugin": "<plugin>"} for that one Plugin with each Skill's and MCP Server's description, and the Secrets a Server asks for. Read-only.`,
	config.ToolSecretList: `List this Group's Secret names, as JSON: ["<NAME>", …]. ` +
		"An Agent Profile grants an MCP Server a Secret it asks for by name. No value is ever given. Read-only.",
}

// Each catalog Tool's input.
var (
	pluginListSchema = json.RawMessage(`{"type":"object","properties":{"plugin":{"type":"string","description":"A Plugin's name, for its Skills' and MCP Servers' descriptions."}},"additionalProperties":false}`)
	secretListSchema = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
)

// catalogTool is catalog Tool name, ok false if name is none.
func (s *server) catalogTool(name string) (agent.Tool, bool) {
	t := agent.Tool{Name: name, Description: catalogToolDescriptions[name]}
	switch name {
	case config.ToolPluginList:
		t.Schema, t.Call = pluginListSchema, s.pluginListTool
	case config.ToolSecretList:
		t.Schema, t.Call = secretListSchema, s.secretListTool
	default:
		return agent.Tool{}, false
	}
	return t, true
}

// pluginEntry is what plugin_list gives of a Plugin without input.
type pluginEntry struct {
	Plugin string   `json:"plugin"`
	Skills []string `json:"skills"`
	MCP    []string `json:"mcp"`
}

// pluginDetail is what plugin_list {plugin} gives of it.
type pluginDetail struct {
	Plugin      string         `json:"plugin"`
	Description string         `json:"description"`
	Skills      []pluginSkill  `json:"skills"`
	MCP         []pluginServer `json:"mcp"`
}

// pluginSkill is a Skill as plugin_list {plugin} gives it.
type pluginSkill struct {
	Name        string `json:"name"` // <plugin>/<name>
	Description string `json:"description"`
}

// pluginServer is an MCP Server as plugin_list {plugin} gives it.
type pluginServer struct {
	Name        string   `json:"name"` // <plugin>/<server>
	Description string   `json:"description"`
	Secrets     []string `json:"secrets"` // the Secrets it asks for
}

// pluginListTool is plugin_list: every Plugin this Node has, compactly,
// or the one named, with descriptions; refused for one it lacks, naming
// those it has.
func (s *server) pluginListTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Plugin *string `json:"plugin"`
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if len(bytes.TrimSpace(input)) > 0 && (dec.Decode(&in) != nil || (in.Plugin != nil && *in.Plugin == "")) {
		return "", errors.New(`its input must be {} or {"plugin": "<plugin>"}`)
	}
	all, err := plugin.All(s.opts.Paths.PluginsDir())
	if err != nil {
		return "", toolError(err)
	}
	if in.Plugin == nil {
		out := make([]pluginEntry, len(all))
		for i, p := range all {
			out[i] = pluginEntry{Plugin: p.Name, Skills: []string{}, MCP: []string{}}
			for _, sk := range p.Skills {
				out[i].Skills = append(out[i].Skills, p.Name+"/"+sk.Name)
			}
			for _, name := range p.ServerNames() {
				out[i].MCP = append(out[i].MCP, p.Name+"/"+name)
			}
		}
		return toolJSON(out)
	}
	names := make([]string, len(all))
	for i, p := range all {
		names[i] = p.Name
		if p.Name != *in.Plugin {
			continue
		}
		out := pluginDetail{Plugin: p.Name, Description: p.Description, Skills: []pluginSkill{}, MCP: []pluginServer{}}
		for _, sk := range p.Skills {
			out.Skills = append(out.Skills, pluginSkill{Name: p.Name + "/" + sk.Name, Description: sk.Description})
		}
		for _, name := range p.ServerNames() {
			srv := p.Servers[name]
			out.MCP = append(out.MCP, pluginServer{Name: p.Name + "/" + name, Description: srv.Description, Secrets: append([]string{}, srv.Env...)})
		}
		return toolJSON(out)
	}
	slices.Sort(names)
	return "", fmt.Errorf("%q is not installed: give one of %s", *in.Plugin, strings.Join(names, ", "))
}

// secretListTool is secret_list: the served Group's Secret names, never a
// value or where it comes from.
func (s *server) secretListTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct{}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if len(bytes.TrimSpace(input)) > 0 && dec.Decode(&in) != nil {
		return "", errors.New("its input must be {}")
	}
	if s.opts.SecretNames == nil {
		return "", errors.New("this Group's Secrets cannot be reached from its serve")
	}
	names, err := s.opts.SecretNames(ctx)
	if err != nil {
		return "", toolError(err)
	}
	if names == nil {
		names = []string{}
	}
	return toolJSON(names)
}
