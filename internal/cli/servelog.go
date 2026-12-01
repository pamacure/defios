package cli

import (
	"fmt"
	"io"
	"regexp"
	"strings"
)

// serveTag is the component a serve log line starts with.
var serveTag = regexp.MustCompile(`^(serve|raft|node|outbox|session|tailnet)\b:?`)

// Phrases that set a serve log line's role (docs/style.md). A caution
// phrase wins over an error the line carries: the error is one that will
// be retried or worked around.
var (
	serveCaution = []string{
		"[warn]", "warning", "will retry", "waiting", "not reachable", "no leader",
		"skipped", "pending", "expired", "starting it again", "saved tailnet state",
		"signing with its proposed fields",
	}
	serveConcern = []string{
		"[error]", "refused", "rejected", "dropped", "failed", "cancelled", "declined",
		"did not start", "not delivered", "not recorded",
	}
)

// serveLogf writes serve's log lines to w: the component tag as primary,
// and the rest as caution or concern when it says something is waiting or
// has gone wrong, plain when all is well.
func serveLogf(w io.Writer, p palette) func(format string, args ...any) {
	return func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Fprintln(w, p.serveLine(line, carriesError(args)))
	}
}

func (p palette) serveLine(line string, failed bool) string {
	tag := serveTag.FindString(line)
	body := line[len(tag):]
	lower := strings.ToLower(body)
	switch {
	case containsAny(lower, serveCaution):
		body = p.caution(body)
	case failed, containsAny(lower, serveConcern):
		body = p.concern(body)
	}
	return p.primary(tag) + body
}

// carriesError reports whether any of a line's args is an error.
func carriesError(args []any) bool {
	for _, a := range args {
		if err, ok := a.(error); ok && err != nil {
			return true
		}
	}
	return false
}

func containsAny(s string, phrases []string) bool {
	for _, ph := range phrases {
		if strings.Contains(s, ph) {
			return true
		}
	}
	return false
}
