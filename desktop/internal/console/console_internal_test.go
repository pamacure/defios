package console

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
)

func newTest(width int) (*Console, *slog.Logger, *bytes.Buffer) {
	var out bytes.Buffer
	c := &Console{out: &out, width: func() int { return width }}
	next := slog.NewTextHandler(c.out, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})
	return c, slog.New(c.Handler(next)), &out
}

func TestAssetLinesShareOneLine(t *testing.T) {
	c, log, out := newTest(80)
	log.Info(assetRequest, "url", "/", "file", ".")
	log.Info(assetRequest, "url", "/app.js", "file", "app.js")
	log.Warn("something else")
	c.Write([]byte("node: started\n"))
	log.Info(assetRequest, "url", "/app.css", "file", "app.css")
	c.Close()

	want := "\r\x1b[K" + assetRequest + " /" +
		"\r\x1b[K" + assetRequest + " /app.js" +
		"\nlevel=WARN msg=\"something else\"\n" +
		"node: started\n" +
		"\r\x1b[K" + assetRequest + " /app.css" +
		"\n"
	if got := out.String(); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func TestAssetLineIsCutToTheTerminal(t *testing.T) {
	_, log, out := newTest(20)
	log.Info(assetRequest, "url", "/a/long/path.js")
	if got, want := out.String(), "\r\x1b[K"+assetRequest[:19]; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestAssetLinesStayWhenNotATerminal(t *testing.T) {
	_, log, out := newTest(0)
	log.Info(assetRequest, "url", "/")
	want := "level=INFO msg=\"" + assetRequest + "\" url=/\n"
	if got := out.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestDisabledLevelsStayDisabled(t *testing.T) {
	c := &Console{out: &bytes.Buffer{}, width: func() int { return 80 }}
	h := c.Handler(slog.NewTextHandler(c.out, &slog.HandlerOptions{Level: slog.LevelWarn}))
	if h.Enabled(context.Background(), slog.LevelInfo) {
		t.Error("an Info record is enabled under a Warn handler")
	}
}
