package cli

import (
	"bytes"
	"errors"
	"testing"
)

func TestServeLogColorsTheTagAndWhatGoesWrong(t *testing.T) {
	on := palette{on: true}
	tag := func(s string) string { return on.primary(s) }
	for _, c := range []struct {
		format string
		args   []any
		want   string
	}{
		{"raft: %s leads the Group", []any{"bob (defios-bob)"}, tag("raft:") + " bob (defios-bob) leads the Group"},
		{"raft: no leader; writes wait until 2 of the Group's 3 Nodes reach each other", nil,
			tag("raft:") + on.caution(" no leader; writes wait until 2 of the Group's 3 Nodes reach each other")},
		{"serve: hooks: %v", []any{errors.New("bad config")}, tag("serve:") + on.concern(" hooks: bad config")},
		{"outbox: %x not committed, will retry: %v", []any{[]byte{0xab}, errors.New("no leader")},
			tag("outbox:") + on.caution(" ab not committed, will retry: no leader")},
		{"raft: [ERROR] failed to take snapshot: error=%q", []any{"disk full"},
			tag("raft:") + on.concern(` [ERROR] failed to take snapshot: error="disk full"`)},
		{"serve: %sjob %s failed: %s", []any{"", "backup", "exit 1"}, tag("serve:") + on.concern(" job backup failed: exit 1")},
		{"session %s waiting for accept", []any{"ab12"}, tag("session") + on.caution(" ab12 waiting for accept")},
		{"generating ECDSA preparams", nil, "generating ECDSA preparams"},
	} {
		var buf bytes.Buffer
		serveLogf(&buf, on)(c.format, c.args...)
		if got := buf.String(); got != c.want+"\n" {
			t.Errorf("%q:\n got %q\nwant %q", c.format, got, c.want+"\n")
		}
	}
}

func TestServeLogIsPlainWithoutColor(t *testing.T) {
	var buf bytes.Buffer
	serveLogf(&buf, palette{})("serve: hooks: %v", errors.New("bad config"))
	if got := buf.String(); got != "serve: hooks: bad config\n" {
		t.Fatalf("got %q", got)
	}
}
