package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"defios.com/internal/attachgrant"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/nodedir"
	"defios.com/internal/vault"
	groupv1 "defios.com/proto/group/v1"
)

// attachRow is a row of `attach list --json`.
type attachRow struct {
	NodeID      string `json:"node_id"`
	DisplayName string `json:"display_name"`
}

func attachList(t *testing.T, dir string, extra ...string) []attachRow {
	t.Helper()
	r := run(t, nil, "", append([]string{"--dir", dir, "attach", "list", "--json"}, extra...)...)
	if r.code != 0 {
		t.Fatalf("attach list: exit %d, stderr %q", r.code, r.stderr)
	}
	var rows []attachRow
	if err := json.Unmarshal([]byte(r.stdout), &rows); err != nil {
		t.Fatalf("attach list --json: %v\n%s", err, r.stdout)
	}
	return rows
}

// A grant names a Roster Node by Node ID or display name, granting twice
// changes nothing, and a revoke takes it away (ADR 0050).
func TestAttachGrantListRevokeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustGroupNew(t, dir)
	_, alice, bob := formGroup(t, dir, true)

	if rows := attachList(t, dir); len(rows) != 0 {
		t.Fatalf("a Node starts with grants: %+v", rows)
	}
	if r := run(t, nil, "", "--dir", dir, "attach", "grant", "bob"); r.code != 0 {
		t.Fatalf("grant bob: exit %d, stderr %q", r.code, r.stderr)
	}
	if r := run(t, nil, "", "--dir", dir, "attach", "grant", alice.NodeID.String()); r.code != 0 {
		t.Fatalf("grant alice: exit %d, stderr %q", r.code, r.stderr)
	}
	r := run(t, nil, "", "--dir", dir, "attach", "grant", bob.NodeID.String())
	if r.code != 0 || !strings.Contains(r.stdout, "already") {
		t.Fatalf("grant bob again: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	want := []attachRow{{alice.NodeID.String(), "alice"}, {bob.NodeID.String(), "bob"}}
	if alice.NodeID.String() > bob.NodeID.String() {
		want[0], want[1] = want[1], want[0]
	}
	if rows := attachList(t, dir); len(rows) != 2 || rows[0] != want[0] || rows[1] != want[1] {
		t.Fatalf("list = %+v, want %+v", rows, want)
	}

	if r := run(t, nil, "", "--dir", dir, "attach", "revoke", "alice"); r.code != 0 {
		t.Fatalf("revoke alice: exit %d, stderr %q", r.code, r.stderr)
	}
	r = run(t, nil, "", "--dir", dir, "attach", "revoke", "alice")
	if r.code != 0 || !strings.Contains(r.stdout, "no Attach grant") {
		t.Fatalf("revoke alice again: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if rows := attachList(t, dir); len(rows) != 1 || rows[0] != (attachRow{bob.NodeID.String(), "bob"}) {
		t.Fatalf("list after revoke = %+v", rows)
	}

	r = run(t, nil, "", "--dir", dir, "attach", "list")
	if r.code != 0 || r.stdout != bob.NodeID.String()+"  bob\n" {
		t.Fatalf("human list: exit %d, %q", r.code, r.stdout)
	}
}

// selfNode unlocks dir's own Node, as serve does, so a fixture can put it
// on a Roster.
func selfNode(t *testing.T, dir string) *identity.Node {
	t.Helper()
	shared, err := vault.Open(filepath.Join(dir, "vault", "shared"), withPass["DEFIOS_PASSPHRASE"])
	if err != nil {
		t.Fatal(err)
	}
	pub, err := identity.ReadFile(filepath.Join(dir, "identity"))
	if err != nil {
		t.Fatal(err)
	}
	self, err := identity.Unlock(pub, shared.AuthSeed, shared.EncryptionPrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return self
}

// formGroupWithSelf writes a valid Group under alias whose Roster is dir's
// own Node, "laptop", and a fresh Node "vps".
func formGroupWithSelf(t *testing.T, dir, alias string) (self, vps *identity.Node) {
	t.Helper()
	self = selfNode(t, dir)
	vps, _ = identity.Generate()
	is, _ := group.SignIdentity(self, "laptop", "defios-laptop")
	iv, _ := group.SignIdentity(vps, "vps", "defios-vps")
	slot, err := group.OpenSlot(filepath.Join(dir, "group"), alias, self)
	if err != nil {
		t.Fatal(err)
	}
	p, err := slot.Propose([]*groupv1.Identity{is, iv}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	prop, _ := group.VerifyProposal(p)
	acc, _ := group.SignAccept(vps, prop.GroupID)
	if _, err := slot.ReceiveAccept(acc); err != nil {
		t.Fatal(err)
	}
	return self, vps
}

// A grant is for one Group alone, and refuses a Node off that Group's
// Roster, this Node itself, and a Group this Node does not hold.
func TestAttachGrantIsPerGroupAndRefusesWhatItCannotGrant(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustGroupNew(t, dir)
	if r := run(t, nil, "", "--dir", dir, "group", "new", "custody", "--headscale", "https://hs.example"); r.code != 0 {
		t.Fatalf("group new custody: exit %d, stderr %q", r.code, r.stderr)
	}
	self, vps := formGroupWithSelf(t, dir, group.ImplicitAlias)
	_, alice, _ := formGroupAlias(t, dir, "custody", true)

	if r := run(t, nil, "", "--dir", dir, "attach", "grant", "vps", "--group", group.ImplicitAlias); r.code != 0 {
		t.Fatalf("grant vps: exit %d, stderr %q", r.code, r.stderr)
	}
	if rows := attachList(t, dir, "--group", group.ImplicitAlias); len(rows) != 1 || rows[0].NodeID != vps.NodeID.String() {
		t.Fatalf("default grants = %+v", rows)
	}
	if rows := attachList(t, dir, "--group", "custody"); len(rows) != 0 {
		t.Fatalf("a grant in default shows in custody: %+v", rows)
	}

	for _, c := range []struct {
		args []string
		code int
		says string
	}{
		{[]string{"grant", vps.NodeID.String(), "--group", "custody"}, 1, "not on Group custody's Roster"},
		{[]string{"grant", "vps", "--group", "custody"}, 1, "no Node on Group custody's Roster"},
		{[]string{"grant", alice.NodeID.String(), "--group", group.ImplicitAlias}, 1, "not on Group default's Roster"},
		{[]string{"grant", self.NodeID.String(), "--group", group.ImplicitAlias}, 1, "is this Node"},
		{[]string{"grant", "laptop", "--group", group.ImplicitAlias}, 1, "is this Node"},
		{[]string{"grant", "vps", "--group", "nope"}, 2, `no Group "nope"`},
		{[]string{"revoke", "vps", "--group", "nope"}, 2, `no Group "nope"`},
		{[]string{"list", "--group", "nope"}, 2, `no Group "nope"`},
	} {
		r := run(t, nil, "", append([]string{"--dir", dir, "attach"}, c.args...)...)
		if r.code != c.code || !strings.Contains(r.stderr, c.says) {
			t.Errorf("attach %v: exit %d, stderr %q; want exit %d saying %q", c.args, r.code, r.stderr, c.code, c.says)
		}
	}
	if rows := attachList(t, dir, "--group", "custody"); len(rows) != 0 {
		t.Fatalf("a refused grant wrote: %+v", rows)
	}
	if _, err := os.Stat(filepath.Join(dir, "group", "nope")); !os.IsNotExist(err) {
		t.Fatalf("an unknown Group was made: %v", err)
	}
}

// A Backup carries a Group's grants, and a restore brings them back
// (ADR 0027, ADR 0050).
func TestAttachGrantsSurviveBackupAndRestore(t *testing.T) {
	orig := t.TempDir()
	backupNode(t, orig)
	if r := run(t, nil, "", "--dir", orig, "attach", "grant", "bob"); r.code != 0 {
		t.Fatalf("grant bob: exit %d, stderr %q", r.code, r.stderr)
	}
	want := attachList(t, orig)
	src := takeBackup(t, orig)
	dir := filepath.Join(t.TempDir(), "restored")
	if r := run(t, withPass, "", "--dir", dir, "init", "--from-backup", src); r.code != 0 {
		t.Fatalf("restore exit %d: %s", r.code, r.stderr)
	}
	if got := attachList(t, dir); len(got) != 1 || got[0] != want[0] || got[0].DisplayName != "bob" {
		t.Fatalf("restored grants = %+v, want %+v", got, want)
	}
}

// A serve watching a Group's grants hears each change the CLI makes, and
// only a change, so it can end the Attaches a revoke takes away (#215).
func TestAttachGrantWatcherHearsEachGrantAndRevoke(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	mustGroupNew(t, dir)
	_, vps := formGroupWithSelf(t, dir, group.ImplicitAlias)
	p := nodedir.Resolve(nodedir.Lookup{Dir: dir})
	w, err := attachgrant.NewWatcher(p, group.ImplicitAlias)
	if err != nil {
		t.Fatal(err)
	}
	step := func(name string, args []string, want []identity.ID, changed bool) {
		t.Helper()
		if args != nil {
			if r := run(t, nil, "", append([]string{"--dir", dir, "attach"}, args...)...); r.code != 0 {
				t.Fatalf("%s: exit %d, stderr %q", name, r.code, r.stderr)
			}
		}
		ids, ch, err := w.Changed()
		if err != nil || ch != changed || !slices.Equal(ids, want) {
			t.Fatalf("%s: %v, changed %v, err %v; want %v, changed %v", name, ids, ch, err, want, changed)
		}
		granted, err := attachgrant.Granted(p, group.ImplicitAlias, vps.NodeID)
		if err != nil || granted != (len(want) == 1) {
			t.Fatalf("%s: Granted = %v, %v", name, granted, err)
		}
	}
	step("at start", nil, nil, false)
	step("grant", []string{"grant", "vps"}, []identity.ID{vps.NodeID}, true)
	step("grant again", []string{"grant", "vps"}, []identity.ID{vps.NodeID}, false)
	step("revoke", []string{"revoke", vps.NodeID.String()}, nil, true)
	step("unchanged", nil, nil, false)
}
