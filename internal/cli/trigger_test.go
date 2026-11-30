package cli_test

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"defios.com/internal/cli"
	"defios.com/internal/group"
	"defios.com/internal/jobrun"
	"defios.com/internal/nodedir"
	"defios.com/internal/serve"
	"defios.com/internal/trigger"
)

// triggerNode is a Node with a Group whose config.toml also holds body.
func triggerNode(t *testing.T, body string) string {
	t.Helper()
	dir := secretNode(t)
	path := nodedir.Resolve(nodedir.Lookup{Dir: dir}).GroupConfigFile(group.ImplicitAlias)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte(body)...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

const triggersBody = `
[jobs.notify]
webhook = "https://ntfy.example/x"

[jobs.ping]
exec = ["true"]

[hooks.review_requests]
events = ["sign.request", "request.expired"]
from = "others"
handles = ["user"]
text = "(?i)urgent"
jobs = ["notify", "sign_refuse"]

[hooks.everything]
jobs = ["ping"]

[schedules.daily]
cron = "0 9 * * *"
tz = "Europe/Paris"
jobs = ["ping"]

[schedules.launch]
at = "2099-12-01T09:00:00Z"
jobs = ["notify", "ping"]

[schedules.gone]
at = "2001-01-01T00:00:00Z"
jobs = ["ping"]
`

// hook list and schedule list read the Group's config.toml, with no serve
// running: each Trigger by name with what it fires on and the Jobs it runs,
// and a Schedule's next firing, none once an at time has passed.
func TestHookAndScheduleListReadConfig(t *testing.T) {
	dir := triggerNode(t, triggersBody)
	r := run(t, nil, "", "--dir", dir, "hook", "list")
	want := "everything  on every event  jobs ping\n" +
		"review_requests  on sign.request, request.expired  from others  handles user  text (?i)urgent  jobs notify, sign_refuse\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("hook list exit %d:\n%s%s\nwant:\n%s", r.code, r.stdout, r.stderr, want)
	}
	r = run(t, nil, "", "--dir", dir, "schedule", "list")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if r.code != 0 || len(lines) != 3 {
		t.Fatalf("schedule list exit %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.HasPrefix(lines[0], `daily  cron "0 9 * * *" Europe/Paris  next `) || !strings.Contains(lines[0], "T09:00:00+0") || !strings.HasSuffix(lines[0], "  jobs ping") {
		t.Errorf("daily = %q", lines[0])
	}
	if want := "gone  at 2001-01-01T00:00:00Z  next none  jobs ping"; lines[1] != want {
		t.Errorf("gone = %q, want %q", lines[1], want)
	}
	if want := "launch  at 2099-12-01T09:00:00Z  next 2099-12-01T09:00:00Z  jobs notify, ping"; lines[2] != want {
		t.Errorf("launch = %q, want %q", lines[2], want)
	}

	r = run(t, nil, "", "--dir", dir, "--json", "schedule", "list")
	var sv []struct {
		Name string   `json:"name"`
		At   string   `json:"at"`
		Next string   `json:"next"`
		Jobs []string `json:"jobs"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &sv); err != nil || len(sv) != 3 || sv[2].Name != "launch" || sv[2].Next != "2099-12-01T09:00:00Z" || sv[1].Next != "" {
		t.Fatalf("schedule list --json = %s (%v)", r.stdout, err)
	}
	r = run(t, nil, "", "--dir", dir, "--json", "hook", "list")
	var hv []struct {
		Name   string   `json:"name"`
		Events []string `json:"events"`
		From   []string `json:"from"`
		Jobs   []string `json:"jobs"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &hv); err != nil || len(hv) != 2 || hv[1].Name != "review_requests" || hv[1].From[0] != "others" || len(hv[1].Jobs) != 2 {
		t.Fatalf("hook list --json = %s (%v)", r.stdout, err)
	}

	// None defined is nothing to list.
	empty := secretNode(t)
	if r := run(t, nil, "", "--dir", empty, "hook", "list"); r.code != 0 || r.stdout != "" {
		t.Errorf("no hooks: exit %d %q", r.code, r.stdout)
	}
}

// job list reads the Group's config.toml, with no serve running: each Job
// by name with its kind and what it runs, a webhook's URL never shown, for
// it may carry a token, and the agent that wrote it, if one did.
func TestJobListReadsConfig(t *testing.T) {
	dir := triggerNode(t, triggersBody+`
[jobs.slow]
exec = ["sleep", "10"]
timeout = "30s"
by = "builder"
`)
	r := run(t, nil, "", "--dir", dir, "job", "list")
	want := "notify  webhook\n" +
		"ping  exec true\n" +
		"sign_accept  exec defios sign accept $DEFIOS_SIGN_REQUEST_ID\n" +
		"sign_refuse  exec defios sign refuse $DEFIOS_SIGN_REQUEST_ID --reason \"refused by this Node's sign_refuse Job\"\n" +
		"slow  exec sleep 10  timeout 30s  by @builder\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("job list exit %d:\n%s%s\nwant:\n%s", r.code, r.stdout, r.stderr, want)
	}
	r = run(t, nil, "", "--dir", dir, "--json", "job", "list")
	var jv []struct {
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		Exec    []string `json:"exec"`
		Webhook string   `json:"webhook"`
		Timeout string   `json:"timeout"`
		By      string   `json:"by"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &jv); err != nil || len(jv) != 5 || jv[0].Kind != "webhook" || jv[0].Webhook != "" ||
		jv[4].Exec[1] != "10" || jv[4].Timeout != "30s" || jv[4].By != "builder" || jv[1].By != "" || strings.Contains(r.stdout, "ntfy.example") {
		t.Fatalf("job list --json = %s (%v)", r.stdout, err)
	}
}

// fakeJobRun answers POST /v1/job/run with view, keeping the body.
func fakeJobRun(t *testing.T, dir string, view serve.JobView) *atomic.Value {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(dir, "serve.sock"))
	if err != nil {
		t.Fatal(err)
	}
	body := new(atomic.Value)
	body.Store("")
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/job/run", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body.Store(string(b))
		json.NewEncoder(w).Encode(view)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return body
}

// job run asks serve to run a Job on the event in --event, or none, and
// exits as the Job ended: 0 if it succeeded, 2 with its error if not.
func TestJobRunThroughServe(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	body := fakeJobRun(t, dir, serve.JobView{Job: "ping", OK: true})
	r := run(t, nil, "", "--dir", dir, "job", "run", "ping")
	if r.code != 0 || r.stdout != "job ping done\n" {
		t.Fatalf("exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
	if got := body.Load().(string); strings.TrimSpace(got) != `{"job":"ping"}` {
		t.Errorf("body %s, want the Job with no event", got)
	}
	event := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(event, []byte(`{"type":"sign.request","sign_request_id":"ab","depth":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := run(t, nil, "", "--dir", dir, "job", "run", "ping", "--event", event); r.code != 0 {
		t.Fatalf("--event exit %d: %s", r.code, r.stderr)
	}
	var req struct {
		Event trigger.Event `json:"event"`
	}
	if err := json.Unmarshal([]byte(body.Load().(string)), &req); err != nil || req.Event.Type != "sign.request" || req.Event.SignRequestID != "ab" || req.Event.Depth != 2 {
		t.Errorf("body %s (%v), want the event", body.Load(), err)
	}
	// An event file that does not read as one is a usage error.
	if err := os.WriteFile(event, []byte(`{"typo":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := run(t, nil, "", "--dir", dir, "job", "run", "ping", "--event", event); r.code != 1 || !strings.Contains(r.stderr, "typo") {
		t.Errorf("bad event: exit %d stderr %q", r.code, r.stderr)
	}

	failing := t.TempDir()
	mustInit(t, failing)
	fakeJobRun(t, failing, serve.JobView{Job: "ping", Error: "exit status 1"})
	if r := run(t, nil, "", "--dir", failing, "job", "run", "ping"); r.code != 2 || !strings.Contains(r.stderr, "job ping failed: exit status 1") {
		t.Errorf("failed Job: exit %d stderr %q", r.code, r.stderr)
	}
	unknown := t.TempDir()
	mustInit(t, unknown)
	fakeLocalServe(t, unknown, "/v1/job/", 404, "no-job", "serve: no such Job: no [jobs.pong] in this Group's config.toml")
	if r := run(t, nil, "", "--dir", unknown, "job", "run", "pong"); r.code != 1 || !strings.Contains(r.stderr, "no [jobs.pong]") {
		t.Errorf("unknown Job: exit %d stderr %q", r.code, r.stderr)
	}
	idle := t.TempDir()
	mustInit(t, idle)
	if r := run(t, nil, "", "--dir", idle, "job", "run", "ping"); r.code != 2 || !strings.Contains(r.stderr, "defios serve") {
		t.Errorf("no serve: exit %d stderr %q", r.code, r.stderr)
	}
}

// follow shows a Trigger firing, a Job run by hand, and how each Job
// ended.
func TestConversationFollowShowsTriggersAndJobs(t *testing.T) {
	dir := t.TempDir()
	mustInit(t, dir)
	ok, failed := true, false
	newChainServe(t, dir, &chainServe{playAtOnce: true, events: []serve.ChainEvent{
		{Type: serve.EventTriggerFire, Trigger: "greeted", Event: &trigger.Event{Type: "app.freeform", Trigger: "greeted", Seq: 4}},
		{Type: serve.EventJobEnd, Job: "notify", OK: &ok},
		{Type: serve.EventJobEnd, Job: "sign_refuse", OK: &failed, Error: "exit status 1"},
		{Type: serve.EventTriggerFire, Trigger: "daily", Event: &trigger.Event{Type: trigger.ScheduleEvent, Trigger: "daily", Time: "2026-11-09T09:00:00+01:00"}},
		{Type: serve.EventJobRun, Job: "ping"},
		{Type: serve.EventJobRun, Job: "ping", Event: &trigger.Event{Type: "request.open", Seq: 9}},
		{Type: serve.EventJobEnd, Job: "ping", OK: &ok},
	}})
	r := run(t, nil, "", "--dir", dir, "conversation", "follow")
	want := `[hook greeted fired on app.freeform at seq 4]
[job notify done]
[job sign_refuse failed: exit status 1]
[schedule daily fired for 2026-11-09T09:00:00+01:00]
[job ping run by hand]
[job ping run by hand on request.open at seq 9]
[job ping done]
`
	if r.stdout != want {
		t.Fatalf("stdout:\n%s\nwant:\n%s", r.stdout, want)
	}
}

// jobRunsNode is a Node keeping seven Job Runs: Hook greeted's firing of
// say, fail and after; Schedule daily's of summary, an agent Job; Hook
// greeted's of notify, a webhook; and say run by hand, on no event, then on
// a request.open.
func jobRunsNode(t *testing.T) string {
	t.Helper()
	dir := triggerNode(t, "")
	s, err := jobrun.Open(nodedir.Resolve(nodedir.Lookup{Dir: dir}).JobRunsDir(group.ImplicitAlias))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	greeted := trigger.Event{Type: "app.freeform", Trigger: "greeted", Seq: 7, Text: "hi"}
	one, zero := 1, 0
	firings := [][]jobrun.Run{
		{
			{Trigger: "greeted", Event: greeted, Fired: at, Job: "say", Kind: "exec", State: jobrun.OK, Started: at, Ended: at.Add(time.Second),
				Output:   trigger.Output{Exec: &trigger.ExecOutput{Command: []string{"sh", "-c", "echo said"}, ExitCode: &zero, Stdout: "said\n"}},
				Messages: []string{"ab12", "cd34"}, Signs: []jobrun.Sign{{Act: jobrun.Accept, MsgID: "ef56"}},
				Sessions: []jobrun.Session{{Act: jobrun.Start, SessionID: "0a0b"}, {Act: jobrun.Abort, SessionID: "0a0b"}}},
			{Trigger: "greeted", Event: greeted, Fired: at, Job: "fail", Kind: "exec", State: jobrun.Failed, Error: "exit status 1", Started: at, Ended: at,
				Output: trigger.Output{Exec: &trigger.ExecOutput{Command: []string{"false"}, ExitCode: &one, Stderr: "no\n"}}},
			{Trigger: "greeted", Event: greeted, Fired: at, Job: "after", Kind: "exec", State: jobrun.NotRun},
		},
		{{Trigger: "daily", Event: trigger.Event{Type: "schedule", Trigger: "daily", Time: "2026-11-19T11:00:00Z"}, Fired: at.Add(time.Hour),
			Job: "summary", Kind: "agent", Handle: "auditor", Chain: "c0ffee", State: jobrun.OK, Started: at.Add(time.Hour), Ended: at.Add(time.Hour)}},
		{{Trigger: "greeted", Event: greeted, Fired: at.Add(2 * time.Hour), Job: "notify", Kind: "webhook", State: jobrun.OK,
			Output: trigger.Output{Webhook: &trigger.WebhookOutput{Method: "POST", URL: "$HOOK_URL",
				Attempts: []trigger.Attempt{{Status: 503, Error: "webhook: 503 Service Unavailable"}, {Status: 200}}, Body: "thanks", ContentType: "text/plain"}}}},
		{{ByHand: true, Fired: at.Add(3 * time.Hour), Job: "say", Kind: "exec", State: jobrun.OK}},
		{{ByHand: true, Event: trigger.Event{Type: "request.open", SignRequestID: "ab"}, Fired: at.Add(4 * time.Hour), Job: "say", Kind: "exec", State: jobrun.OK}},
	}
	for _, f := range firings {
		if err := s.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// trigger runs lists the Job Runs the Group keeps, newest first, with no
// serve running: all, one Job's, or the last few.
func TestTriggerRunsListsJobRuns(t *testing.T) {
	dir := jobRunsNode(t)
	r := run(t, nil, "", "--dir", dir, "trigger", "runs")
	want := "7  2026-11-19T14:00:00Z  run by hand  say exec  ok\n" +
		"6  2026-11-19T13:00:00Z  run by hand  say exec  ok\n" +
		"5  2026-11-19T12:00:00Z  hook greeted  notify webhook  ok\n" +
		"4  2026-11-19T11:00:00Z  schedule daily  summary agent @auditor  ok\n" +
		"3  2026-11-19T10:00:00Z  hook greeted  after exec  not_run\n" +
		"2  2026-11-19T10:00:00Z  hook greeted  fail exec  failed: exit status 1\n" +
		"1  2026-11-19T10:00:00Z  hook greeted  say exec  ok\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("trigger runs exit %d:\n%s%s\nwant:\n%s", r.code, r.stdout, r.stderr, want)
	}
	r = run(t, nil, "", "--dir", dir, "trigger", "runs", "--job", "fail")
	if r.code != 0 || r.stdout != "2  2026-11-19T10:00:00Z  hook greeted  fail exec  failed: exit status 1\n" {
		t.Errorf("--job fail:\n%s%s", r.stdout, r.stderr)
	}
	r = run(t, nil, "", "--dir", dir, "trigger", "runs", "--last", "2", "--json")
	var runs []jobrun.Run
	if err := json.Unmarshal([]byte(r.stdout), &runs); err != nil || len(runs) != 2 || runs[0].ID != 7 || !runs[0].ByHand || runs[1].ID != 6 {
		t.Errorf("--last 2 --json: %s%s (%v)", r.stdout, r.stderr, err)
	}
	if r = run(t, nil, "", "--dir", dir, "trigger", "runs", "--last", "-1"); r.code != cli.ExitUsage {
		t.Errorf("--last -1 exit %d", r.code)
	}
}

// trigger run shows one Job Run in full: what fired it, and what its Job
// produced.
func TestTriggerRunShowsAJobRun(t *testing.T) {
	dir := jobRunsNode(t)
	for id, wants := range map[string][]string{
		"2": {"Job Run 2", "hook greeted on app.freeform at seq 7", "fail (exec)", "failed: exit status 1",
			"started    2026-11-19T10:00:00Z", "command    false", "exit code  1", "stderr\n  no\n"},
		"1": {"stdout\n  said\n", "ended      2026-11-19T10:00:01Z", "messages\n  ab12\n  cd34\n", "sign requests\n  accept ef56\n",
			"sessions\n  start 0a0b\n  abort 0a0b\n"},
		"4": {"schedule daily for 2026-11-19T11:00:00Z", "summary (agent)", "agent      @auditor in Group-level talk", "chain      c0ffee"},
		"6": {"trigger    run by hand\n"},
		"7": {"trigger    run by hand on request.open\n"},
		"5": {"request    POST $HOOK_URL", "attempts   503: webhook: 503 Service Unavailable, 200", "response   text/plain\n  thanks\n"},
	} {
		r := run(t, nil, "", "--dir", dir, "trigger", "run", id)
		if r.code != 0 {
			t.Fatalf("trigger run %s exit %d: %s", id, r.code, r.stderr)
		}
		for _, w := range wants {
			if !strings.Contains(r.stdout, w) {
				t.Errorf("trigger run %s lacks %q:\n%s", id, w, r.stdout)
			}
		}
	}
	r := run(t, nil, "", "--dir", dir, "trigger", "run", "5", "--json")
	var got jobrun.Run
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || got.Webhook == nil || got.Webhook.Body != "thanks" {
		t.Errorf("--json: %s (%v)", r.stdout, err)
	}
	for _, id := range []string{"9", "x"} {
		if r := run(t, nil, "", "--dir", dir, "trigger", "run", id); r.code != cli.ExitUsage {
			t.Errorf("trigger run %s exit %d, want usage: %s", id, r.code, r.stderr)
		}
	}
}
