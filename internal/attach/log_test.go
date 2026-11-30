package attach_test

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"defios.com/internal/attach"
)

func TestTheAttachLogKeepsEachAttachInTheOrderItEnded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "group", "vps", "attach-log.jsonl")
	if got, err := attach.ReadLog(path); err != nil || len(got) != 0 {
		t.Fatalf("a log never written reads %+v, %v; want none", got, err)
	}
	start := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	want := []attach.Entry{
		{NodeID: "aa", Start: start, End: start.Add(time.Minute), Reason: attach.ReasonDetached},
		{NodeID: "bb", Start: start.Add(time.Hour), End: start.Add(time.Hour), Reason: attach.ReasonNotGranted},
	}
	for _, e := range want {
		if err := attach.AppendLog(path, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := attach.ReadLog(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read %+v, %v; want %+v", got, err, want)
	}
}
