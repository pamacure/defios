package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"defios.com/internal/config"
)

// groupTool is a Group Tool.
const groupTool = config.ToolJobList

// A profile's tier is that of the tiered Tools it grants; the talk_ Tools,
// group_inspect, Skills and MCP Servers have none.
func TestAProfilesTierComesFromItsTools(t *testing.T) {
	for name, c := range map[string]struct {
		tools []string
		want  config.Tier
	}{
		"none":     {nil, config.TierNone},
		"talk":     {[]string{"talk_write", "talk_read", "talk_summon", "talk_parties"}, config.TierNone},
		"key":      {[]string{"talk_write", "sign_accept"}, config.TierKey},
		"key_addr": {[]string{"key_address"}, config.TierKey},
		"group":    {[]string{"talk_read", groupTool}, config.TierGroup},
		// group_inspect grants no privilege, so a signer may check whether
		// co-signers are online (ADR 0049).
		"inspect":       {[]string{"group_inspect"}, config.TierNone},
		"key_inspect":   {[]string{"sign_accept", "group_inspect"}, config.TierKey},
		"group_inspect": {[]string{"group_inspect", groupTool}, config.TierGroup},
	} {
		p := config.Profile{Provider: "claude", Tools: c.tools, Skills: []string{"audit/review"}}
		if got, err := p.Tier(); err != nil || got != c.want {
			t.Fatalf("%s: tier %v, %v; want %v", name, got, err, c.want)
		}
	}
	for _, tool := range []string{"sign_list", "sign_inspect", "sign_propose", "sign_accept", "sign_refuse", "network_fill", "network_balance", "key_address"} {
		if config.ToolTier(tool) != config.TierKey {
			t.Fatalf("%s is not a Key Tool", tool)
		}
	}
	if err := config.ValidateTool("group_inspect"); err != nil {
		t.Fatalf("group_inspect is no built-in Tool: %v", err)
	}
	// network_list reads only this Node's own config, so goes anywhere,
	// though its family's other Tools are Key Tools (ADR 0051).
	if config.ToolTier("network_list") != config.TierNone {
		t.Fatal("network_list is tiered")
	}
	// key_list reads only the Group's Keys and who is included where, so
	// goes anywhere: a signer may find another Key's address (ADR 0052).
	if config.ToolTier("key_list") != config.TierNone {
		t.Fatal("key_list is tiered")
	}
	// The keygen Session Tools are Group Tools, so no signer may start or
	// accept a Key (ADR 0049).
	for _, tool := range []string{"job_runs", "session_start", "session_accept", "session_abort", "session_list"} {
		if config.ToolTier(tool) != config.TierGroup {
			t.Fatalf("%s is not a Group Tool", tool)
		}
	}
}

// A profile granting Tools of both tiers is refused by the loader, so
// never written, and a grant that would make one is refused.
func TestAMixedTierProfileIsRefused(t *testing.T) {
	mixed := config.Profile{Provider: "claude", Tools: []string{"sign_list", groupTool}}
	if _, err := mixed.Tier(); err == nil {
		t.Fatal("a mixed profile has a tier")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("provider = \"claude\"\ntools = [\"sign_list\", \""+groupTool+"\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.ReadProfile(path); err == nil || !strings.Contains(err.Error(), "sign_list") || !strings.Contains(err.Error(), groupTool) {
		t.Fatalf("read a mixed profile: %v; want a refusal naming both Tools", err)
	}
	if err := config.WriteProfile(path+".new", mixed); !errors.Is(err, config.ErrNotWritten) {
		t.Fatalf("write a mixed profile: %v; want ErrNotWritten", err)
	}

	key := config.Profile{Provider: "claude", Tools: []string{"talk_write", "sign_list", "sign_accept"}}
	_, _, _, err := key.Grant(t.TempDir(), groupTool, nil)
	if !errors.Is(err, config.ErrGrantRefused) || !strings.Contains(err.Error(), "sign_list, sign_accept") {
		t.Fatalf("grant a Group Tool to a Key-tier profile: %v; want ErrGrantRefused naming its Key Tools", err)
	}
	group := config.Profile{Provider: "claude", Tools: []string{groupTool}}
	if _, _, _, err := group.Grant(t.TempDir(), "network_fill", nil); !errors.Is(err, config.ErrGrantRefused) {
		t.Fatalf("grant a Key Tool to a Group-tier profile: %v; want ErrGrantRefused", err)
	}
	if _, _, changed, err := key.Grant(t.TempDir(), "talk_summon", nil); err != nil || !changed {
		t.Fatalf("grant an untiered Tool: %v, %v", changed, err)
	}
}

// No default Job accepts a keygen: that would be the blind rubberstamp
// ADR 0003 rejected (ADR 0049).
func TestNoDefaultJobTouchesAKeygen(t *testing.T) {
	for name, j := range config.DefaultJobs() {
		if strings.HasPrefix(name, "session") || slices.Contains(j.Exec, "session") {
			t.Errorf("default Job %s acts on Sessions: %v", name, j.Exec)
		}
	}
}
