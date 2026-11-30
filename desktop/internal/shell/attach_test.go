package shell_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"defios.com/desktop/internal/prefs"
	"defios.com/desktop/internal/shell"
	"defios.com/internal/attach"
	"defios.com/internal/node"
	"defios.com/internal/session"
)

// servedWithVPS is a rig serving alpha, whose Roster has vps online.
func servedWithVPS(t *testing.T) (*rig, *shell.Shell, *fakeAttached) {
	t.Helper()
	r := newRig(t, "alpha", "beta")
	vps := r.remoteNode("vps1", "vps", "alpha")
	s := r.start(false)
	if st := s.Unlock("alpha", pw); st.View != shell.ViewServed {
		t.Fatalf("state = %+v", st)
	}
	return r, s, vps
}

func attachOf(st shell.State, id string) *shell.Attach {
	for i := range st.Attaches {
		if st.Attaches[i].ID == id {
			return &st.Attaches[i]
		}
	}
	return nil
}

func TestAttachListsTheServedGroupsOnlineRosterNodes(t *testing.T) {
	_, s, _ := servedWithVPS(t)
	st := s.State()
	if len(st.Attachable) != 1 || st.Attachable[0].ID != "vps1" || st.Attachable[0].Name != "vps" {
		t.Fatalf("Attachable = %+v; want vps only", st.Attachable)
	}
}

func TestAttachViewsTheNodeAndViewingLocalNeverDetaches(t *testing.T) {
	_, s, vps := servedWithVPS(t)
	st := s.Attach("vps1")
	if st.Problem != nil || st.Viewing != "vps1" {
		t.Fatalf("after Attach: %+v", st)
	}
	if a := attachOf(st, "vps1"); a == nil || a.Name != "vps" || a.Group != "alpha" || a.State != "attached" {
		t.Fatalf("Attaches = %+v", st.Attaches)
	}
	if len(st.Attachable) != 0 {
		t.Fatalf("Attachable = %+v; vps is attached already", st.Attachable)
	}
	st = s.ViewNode("")
	if st.Viewing != "" || attachOf(st, "vps1") == nil || vps.isDetached() {
		t.Fatalf("after viewing Local: %+v, detached %v", st, vps.isDetached())
	}
	if st = s.ViewNode("vps1"); st.Viewing != "vps1" {
		t.Fatalf("Viewing = %q; want vps1", st.Viewing)
	}
}

func TestAttachIsRememberedByNodeAndGroupID(t *testing.T) {
	r, s, _ := servedWithVPS(t)
	s.Attach("vps1")
	if got := r.prefs.get().Attaches; len(got) != 1 || got[0].NodeID != "vps1" || got[0].GroupID != gidOf("alpha") {
		t.Fatalf("remembered = %+v", got)
	}
}

func TestDetachEndsTheAttachForgetsItAndViewsLocal(t *testing.T) {
	r, s, vps := servedWithVPS(t)
	s.Attach("vps1")
	st := s.Detach("vps1")
	if st.Viewing != "" || len(st.Attaches) != 0 || !vps.isDetached() {
		t.Fatalf("after Detach: %+v, detached %v", st, vps.isDetached())
	}
	if got := r.prefs.get().Attaches; len(got) != 0 {
		t.Fatalf("still remembered: %+v", got)
	}
	if len(st.Attachable) != 1 {
		t.Fatalf("Attachable = %+v; vps can be attached again", st.Attachable)
	}
}

func TestARememberedAttachIsMadeAgainWhenThisNodeUnlocksIntoItsGroup(t *testing.T) {
	r := newRig(t, "alpha", "beta")
	r.remoteNode("vps1", "vps", "alpha")
	r.prefs.p.Attaches = []prefs.Attach{{NodeID: "vps1", GroupID: gidOf("alpha")}}
	s := r.start(false)
	s.Unlock("beta", pw)
	if st := s.State(); len(st.Attaches) != 0 || r.attachCalls() != 0 {
		t.Fatalf("attached in another Group: %+v", st.Attaches)
	}
	s.Switch("alpha")
	st := eventually(t, s, func(st shell.State) bool {
		a := attachOf(st, "vps1")
		return a != nil && a.State == "attached"
	})
	if st.Viewing != "" {
		t.Fatalf("Viewing = %q; a restored Attach does not take the view", st.Viewing)
	}
	if a := attachOf(st, "vps1"); a.Name != "vps" || a.Group != "alpha" {
		t.Fatalf("Attach = %+v", a)
	}
}

func TestSwitchingGroupOrLockingSuspendsAnAttachWithoutForgettingIt(t *testing.T) {
	r, s, _ := servedWithVPS(t)
	s.Attach("vps1")
	s.ViewNode("")
	s.Switch("beta")
	st := eventually(t, s, func(st shell.State) bool { a := attachOf(st, "vps1"); return a != nil && a.State == "suspended" })
	if len(r.prefs.get().Attaches) != 1 {
		t.Fatal("a suspended Attach was forgotten")
	}
	s.Switch("alpha")
	eventually(t, s, func(st shell.State) bool { a := attachOf(st, "vps1"); return a != nil && a.State == "attached" })
	s.ViewNode("vps1")
	s.Lock()
	st = eventually(t, s, func(st shell.State) bool { a := attachOf(st, "vps1"); return a != nil && a.State == "suspended" })
	if st.Viewing != "vps1" || len(r.prefs.get().Attaches) != 1 {
		t.Fatalf("after Lock: Viewing %q, remembered %+v", st.Viewing, r.prefs.get().Attaches)
	}
	if r.attachCalls() != 1 {
		t.Fatalf("Attach called %d times; the Node resumes what the Shell holds", r.attachCalls())
	}
}

func TestANodeThatHasNotGrantedAnAttachShowsTheCommandToGrantIt(t *testing.T) {
	r, s, _ := servedWithVPS(t)
	r.refuse = map[string]error{"vps1": attach.ErrNotGranted}
	st := s.Attach("vps1")
	if problem(st) != "not-granted" || !strings.Contains(st.Problem.Message, "defios attach grant n0de --group alpha") {
		t.Fatalf("Problem = %+v", st.Problem)
	}
	if len(st.Attaches) != 0 || st.Viewing != "" || len(r.prefs.get().Attaches) != 0 {
		t.Fatalf("a refused Attach is held: %+v", st)
	}
}

func TestWhileViewingAnAttachedNodeTheScreensWorkAgainstIt(t *testing.T) {
	r, s, vps := servedWithVPS(t)
	s.Attach("vps1")
	if v := s.NewSecret("API_KEY", "s3cret"); v.Problem != nil || v.Group != "alpha" {
		t.Fatalf("NewSecret = %+v", v)
	}
	if vps.secret("alpha", "API_KEY") != "s3cret" || r.node.secret("alpha", "API_KEY") != "" {
		t.Fatal("the Secret was not written on the attached Node alone")
	}
	s.ViewNode("")
	s.NewSecret("LOCAL_KEY", "x")
	if r.node.secret("alpha", "LOCAL_KEY") != "x" || vps.secret("alpha", "LOCAL_KEY") != "" {
		t.Fatal("viewing Local, the Secret was not written on the hosted Node")
	}
}

func TestAnUnreachableAttachedNodeShowsWhyKeepsTheViewAndFailsWrites(t *testing.T) {
	_, s, vps := servedWithVPS(t)
	s.Attach("vps1")
	vps.move(node.AttachUnreachable, fmt.Errorf("%w: connection reset", node.ErrUnreachable))
	st := eventually(t, s, func(st shell.State) bool { a := attachOf(st, "vps1"); return a.State == "unreachable" })
	if a := attachOf(st, "vps1"); a.Problem == nil || a.Problem.Code != "attach-unreachable" {
		t.Fatalf("Attach = %+v", a)
	}
	if st.Viewing != "vps1" || st.EditGroupServed {
		t.Fatalf("Viewing %q, EditGroupServed %v; the view stays on vps, not served", st.Viewing, st.EditGroupServed)
	}
	if v := s.NewSecret("API_KEY", "s3cret"); v.Problem == nil || v.Problem.Code != "attach-unreachable" {
		t.Fatalf("NewSecret = %+v; want it to fail, not queue", v)
	}
	vps.move(node.AttachUp, nil)
	eventually(t, s, func(st shell.State) bool { a := attachOf(st, "vps1"); return a.State == "attached" && a.Problem == nil })
}

func TestWhileViewingAnAttachedNodeWhatAnAttachRefusesIsHidden(t *testing.T) {
	_, s, _ := servedWithVPS(t)
	if st := s.State(); len(st.Refused) != 0 {
		t.Fatalf("Refused = %v viewing Local", st.Refused)
	}
	st := s.Attach("vps1")
	for _, op := range []string{shell.RefusedBackup, shell.RefusedRevealSecret, shell.RefusedChangePassphrase, shell.RefusedSwitchGroup, shell.RefusedAddGroup} {
		if !slices.Contains(st.Refused, op) {
			t.Errorf("Refused = %v; want %s in it", st.Refused, op)
		}
	}
	if st = s.ViewNode(""); len(st.Refused) != 0 {
		t.Fatalf("Refused = %v back on Local", st.Refused)
	}
}

func TestAnAttachedNodeRaisesNoOSNotificationButMarksItsSwitcherEntry(t *testing.T) {
	r, s, vps := servedWithVPS(t)
	s.Attach("vps1")
	s.ViewNode("")
	vps.emit(node.Event{Session: &node.SessionEvent{Group: "alpha", Session: node.Session{
		SessionID: "07he7", Status: session.Open, Curve: "eddsa", T: 2, N: 2, ProposedAlias: "treasury"}}})
	eventually(t, s, func(st shell.State) bool { return attachOf(st, "vps1").Alert })
	notices(t, r, 0)
	if st := s.ViewNode("vps1"); attachOf(st, "vps1").Alert {
		t.Fatal("the mark stays once the Node is viewed")
	}
	r.node.emit(node.Event{Session: &node.SessionEvent{Group: "alpha", Session: node.Session{
		SessionID: "10ca1", Status: session.Open, Curve: "eddsa", T: 2, N: 2}}})
	notices(t, r, 1) // the hosted Node still notifies, whatever is viewed
}

func TestARememberedAttachTurnedAwayShowsWhyAndAttachTriesAgain(t *testing.T) {
	r := newRig(t, "alpha")
	r.remoteNode("vps1", "vps", "alpha")
	r.refuse = map[string]error{"vps1": attach.ErrNotGranted}
	r.prefs.p.Attaches = []prefs.Attach{{NodeID: "vps1", GroupID: gidOf("alpha")}}
	s := r.start(false)
	s.Unlock("alpha", pw)
	st := eventually(t, s, func(st shell.State) bool {
		a := attachOf(st, "vps1")
		return a != nil && a.State == "unreachable" && a.Problem != nil
	})
	if a := attachOf(st, "vps1"); a.Problem.Code != "not-granted" || !strings.Contains(a.Problem.Message, "defios attach grant n0de --group alpha") {
		t.Fatalf("Attach = %+v, %+v", a, a.Problem)
	}
	if len(r.prefs.get().Attaches) != 1 {
		t.Fatal("a refused Attach was forgotten; only Detach forgets")
	}
	r.mu.Lock()
	r.refuse = nil // granted on vps meanwhile
	r.mu.Unlock()
	st = s.Attach("vps1")
	if a := attachOf(st, "vps1"); a == nil || a.State != "attached" || a.Problem != nil || st.Viewing != "vps1" {
		t.Fatalf("after Attach: %+v", st)
	}
}

func TestMutingNotificationsKeepsTheMarkOnAnAttachedNode(t *testing.T) {
	r, s, vps := servedWithVPS(t)
	s.SetNotifications(false)
	s.Attach("vps1")
	s.ViewNode("")
	vps.emit(node.Event{Session: &node.SessionEvent{Group: "alpha", Session: node.Session{
		SessionID: "07he7", Status: session.Open, Curve: "eddsa", T: 2, N: 2}}})
	eventually(t, s, func(st shell.State) bool { return attachOf(st, "vps1").Alert })
	notices(t, r, 0)
}

func TestARememberedAttachNeverReachedIsSuspendedOnceItsGroupIsNotServed(t *testing.T) {
	r := newRig(t, "alpha", "beta")
	r.remoteNode("vps1", "vps", "alpha")
	r.refuse = map[string]error{"vps1": attach.ErrNotGranted}
	r.prefs.p.Attaches = []prefs.Attach{{NodeID: "vps1", GroupID: gidOf("alpha")}}
	s := r.start(false)
	s.Unlock("alpha", pw)
	eventually(t, s, func(st shell.State) bool { a := attachOf(st, "vps1"); return a != nil && a.State == "unreachable" })
	s.Switch("beta")
	eventually(t, s, func(st shell.State) bool { a := attachOf(st, "vps1"); return a.State == "suspended" && a.Problem == nil })
	s.Lock()
	if a := attachOf(s.State(), "vps1"); a == nil || a.State != "suspended" {
		t.Fatalf("after Lock: %+v", a)
	}
}
