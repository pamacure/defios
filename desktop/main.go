//go:build windows || (darwin && (cgo || purego)) || (linux && (purego || desktop))

// Command desktop is the DeFiOS desktop app (ADR 0034): a Wails v3 window
// and tray icon that host the Node through internal/node, as `defios
// serve` does for the terminal. Closing the window hides it to the tray
// and the Node keeps serving; Lock or Quit stops it.
//
// On Linux it builds only when asked, so `go test ./...` needs no GTK:
// -tags desktop for Wails' cgo backend, which needs the GTK 4 and
// WebKitGTK 6.0 development packages, or CGO_ENABLED=0 -tags purego,
// which loads those libraries at run time. On macOS it needs cgo (or
// -tags purego); on Windows nothing.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"defios.com/desktop/internal/console"
	"defios.com/desktop/internal/prefs"
	"defios.com/desktop/internal/shell"
	"defios.com/internal/builtinmcp"
	"defios.com/internal/node"
	"defios.com/internal/nodedir"
)

//go:embed all:frontend
var frontend embed.FS

//go:embed build/tray.png
var trayIcon []byte

//go:embed build/appicon.png
var appIcon []byte

// loginFlag is the argument start at login launches the app with.
const loginFlag = "--login"

func main() {
	// The serve runs a built-in Plugin's MCP Server as this binary, `<exe>
	// mcp <plugin>/<server>` (ADR 0030): serve it over stdio, as `defios
	// mcp` does, rather than open a second app.
	if len(os.Args) == 3 && os.Args[1] == "mcp" {
		if err := builtinmcp.Serve(context.Background(), os.Args[2], &mcp.StdioTransport{}); err != nil {
			log.Fatal(err)
		}
		return
	}
	dir := flag.String("dir", "", "the Node directory, as `defios --dir`")
	atLogin := flag.Bool("login", false, "the OS started the app at login")
	flag.Parse()
	if err := run(*dir, *atLogin); err != nil {
		log.Fatal(err)
	}
}

func run(dir string, atLogin bool) error {
	// The window's asset requests share one line of the terminal.
	con := console.New(os.Stderr)
	defer con.Close()
	log.SetOutput(con)

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	paths := nodedir.Resolve(nodedir.Lookup{Dir: dir, Getenv: os.Getenv, Home: home})
	userConfig, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	prefsFile, err := prefs.Path(userConfig, paths)
	if err != nil {
		return err
	}
	store := prefs.Store{File: prefsFile}
	noticeIcon := notificationIcon()
	saved, _ := store.Load() // a bad file shows in the app once Start loads it

	assets, err := fs.Sub(frontend, "frontend")
	if err != nil {
		return err
	}
	notifier := notifications.New()
	var noticeSeq atomic.Uint64
	ui := &UI{}
	app := application.New(application.Options{
		Name:        "DeFiOS",
		Description: "A self-hosted multi-party computation wallet",
		Icon:        appIcon,
		Services:    []application.Service{application.NewService(ui), application.NewService(notifier)},
		Assets:      application.AssetOptions{Handler: application.BundledAssetFileServer(assets)},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		Windows:     application.WindowsOptions{DisableQuitOnLastWindowClosed: true},
		Linux:       application.LinuxOptions{DisableQuitOnLastWindowClosed: true, ProgramName: "defios-desktop"},
		Logger:      slog.New(con.Handler(application.DefaultLogger(slog.LevelInfo).Handler())),
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               "com.defios.desktop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { ui.show() },
		},
	})

	width, height := 1200, 800
	if saved.Width > 0 && saved.Height > 0 {
		width, height = saved.Width, saved.Height
	}
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     "DeFiOS",
		Width:     width,
		Height:    height,
		MinWidth:  720,
		MinHeight: 520,
		// Started at login, the app waits hidden in the tray.
		Hidden: atLogin && saved.StartAtLogin,
		URL:    "/",
	})

	var autostartArgs []string
	if dir != "" {
		autostartArgs = append(autostartArgs, "--dir", dir)
	}
	sh := shell.New(shell.Deps{
		Create: func(c node.Creation) error {
			_, err := node.Create(paths, c)
			return err
		},
		CheckRestore: func(file string) error { return node.CheckRestore(paths, file) },
		Restore: func(ctx context.Context, file, passphrase string) (node.Restored, error) {
			return node.Restore(ctx, paths, file, passphrase)
		},
		Open: func() (shell.Node, error) {
			h, err := node.Open(paths, node.Options{Logf: log.Printf})
			if err != nil {
				return nil, err
			}
			return h, nil
		},
		// Open opens a *node.Host, so the Node attached from is always one.
		Attach: func(ctx context.Context, host shell.Node, nodeID string) (shell.AttachedNode, error) {
			a, err := host.(*node.Host).Attach(ctx, nodeID)
			if err != nil {
				return nil, err
			}
			return a, nil
		},
		Prefs:     store,
		Keychain:  osKeychain{},
		Autostart: autostart{app: app, args: append(autostartArgs, loginFlag)},
		Notify: func(n shell.Notice) {
			opts := notifications.NotificationOptions{
				ID: fmt.Sprintf("defios-%d", noticeSeq.Add(1)), Title: n.Title, Body: n.Body,
				Data: map[string]any{"group": n.Group, "conversation": n.Conversation, "signRequest": n.SignRequestID},
			}
			if noticeIcon != "" {
				opts.Attachments = []notifications.NotificationAttachment{{Path: noticeIcon}}
			}
			if err := notifier.SendNotification(opts); err != nil {
				log.Printf("notification: %v", err)
			}
		},
		OnChange: func(st shell.State) {
			app.Event.Emit(stateEvent, st)
			ui.trayFor(st)
		},
		OnTalk: func(ts shell.TalkState) { app.Event.Emit(talkEvent, ts) },
	})
	ui.shell, ui.app, ui.win = sh, app, win

	// Clicking a notification opens the app on what it is about.
	notifier.OnNotificationResponse(func(r notifications.NotificationResult) {
		if r.Error != nil {
			log.Printf("notification: %v", r.Error)
			return
		}
		data := func(k string) string { s, _ := r.Response.UserInfo[k].(string); return s }
		ui.opened(shell.Notice{Group: data("group"), Conversation: data("conversation"), SignRequestID: data("signRequest")})
	})

	// Closing the window hides it; the Node keeps serving.
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		w, h := win.Size()
		sh.SetWindowSize(w, h)
		win.Hide()
		e.Cancel()
	})
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { ui.show() })

	tray := app.SystemTray.New()
	tray.SetIcon(trayIcon)
	tray.SetTooltip("DeFiOS")
	menu := app.NewMenu()
	menu.Add("Show DeFiOS").OnClick(func(*application.Context) { ui.show() })
	ui.lockItem = menu.Add("Lock").OnClick(func(*application.Context) { sh.Lock() })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)
	tray.OnClick(ui.show)
	ui.trayFor(sh.State())

	// Quit stops serving before the process exits.
	app.OnShutdown(sh.Close)
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go sh.Start(atLogin)
	})
	if err := app.Run(); err != nil {
		return fmt.Errorf("desktop: %w", err)
	}
	return nil
}

// notificationIcon is the app icon as a file for Linux notifications,
// which Wails sends with no icon: the daemon then draws a placeholder.
// Attached, it goes as the image-path hint, which daemons show as the
// notification's icon. macOS takes the bundle's icon, so it is "" there,
// as on Windows, and when the file cannot be written.
func notificationIcon() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	file := filepath.Join(cache, "defios-desktop", "notification-icon.png")
	if old, err := os.ReadFile(file); err == nil && string(old) == string(appIcon) {
		return file
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		log.Printf("notification icon: %v", err)
		return ""
	}
	if err := os.WriteFile(file, appIcon, 0o600); err != nil {
		log.Printf("notification icon: %v", err)
		return ""
	}
	return file
}
