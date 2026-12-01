// Package console is the terminal the desktop app logs to. Wails' dev
// logger writes a line for each asset the window loads, dozens at launch,
// pushing everything else off the screen. In a terminal those lines share
// one line, each rewriting the last, and any other line starts below it.
package console

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"

	"golang.org/x/term"
)

// assetRequest starts the line Wails logs for each asset it serves.
const assetRequest = "[AssetFileServerFS] Handling request"

// Console writes log lines to a terminal, or to any writer.
type Console struct {
	mu    sync.Mutex
	out   io.Writer
	width func() int // the terminal's width; 0 when out is not a terminal
	open  bool       // an asset line is on screen, with no newline after it
}

// New is the console on f, which rewrites asset lines only when f is a
// terminal.
func New(f *os.File) *Console {
	fd := int(f.Fd())
	if !term.IsTerminal(fd) {
		return &Console{out: f, width: func() int { return 0 }}
	}
	return &Console{out: f, width: func() int {
		w, _, err := term.GetSize(fd)
		if err != nil || w <= 0 {
			return 80
		}
		return w
	}}
}

// Write writes a lasting line, as the log package does: below the asset
// line, if one is on screen.
func (c *Console) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endLocked()
	return c.out.Write(p)
}

// Close ends the asset line on screen, if any, so what follows the app
// starts on a line of its own.
func (c *Console) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endLocked()
}

func (c *Console) endLocked() {
	if c.open {
		io.WriteString(c.out, "\n")
		c.open = false
	}
}

// asset writes line over the asset line on screen, cut to the terminal's
// width so the carriage return reaches all of it.
func (c *Console) asset(line string, width int) {
	if r := []rune(line); len(r) >= width {
		line = string(r[:width-1])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	io.WriteString(c.out, "\r\x1b[K"+line)
	c.open = true
}

// Handler is next with Wails' asset lines on one line. Its other records
// go through next, below the asset line.
func (c *Console) Handler(next slog.Handler) slog.Handler {
	return &handler{c: c, next: next}
}

type handler struct {
	c    *Console
	next slog.Handler
}

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, assetRequest) {
		if width := h.c.width(); width > 0 {
			line := assetRequest
			r.Attrs(func(a slog.Attr) bool {
				if a.Key == "url" {
					line += " " + a.Value.String()
				}
				return true
			})
			h.c.asset(line, width)
			return nil
		}
	}
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	h.c.endLocked()
	return h.next.Handle(ctx, r)
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	return &handler{c: h.c, next: h.next.WithAttrs(as)}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{c: h.c, next: h.next.WithGroup(name)}
}
