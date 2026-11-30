// Package cli is the defios command tree (docs/spec/mvp.md §9).
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"defios.com/internal/nodedir"
)

// App is the process environment the CLI runs in. Everything is injected so
// tests can run verbs in-process.
type App struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	Home   string
}

// globals are the root flags every verb sees.
type globals struct {
	app  App
	dir  string
	json bool
	// group is the --group override read verbs set (#28): target this Group
	// by alias instead of the Current Group. "" means use the Current Group.
	// Only the read commands that call bindGroupFlag can set it.
	group string
}

// paths resolves the Node layout for this invocation.
func (g *globals) paths() nodedir.Paths {
	return nodedir.Resolve(nodedir.Lookup{Dir: g.dir, Getenv: g.app.Getenv, Home: g.app.Home})
}

// emitJSON writes v as indented JSON to stdout.
func (g *globals) emitJSON(v any) error {
	enc := json.NewEncoder(g.app.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// emitJSONL writes each row as one compact JSON line: a log's rows under
// --json (ADR 0017).
func emitJSONL[T any](g *globals, rows []T) error {
	enc := json.NewEncoder(g.app.Stdout)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}

// Run executes args and returns the process exit code.
func (a App) Run(ctx context.Context, args []string) int {
	g := &globals{app: a}
	root := a.rootCommand(g)
	root.SetArgs(args)
	if err := root.ExecuteContext(ctx); err != nil {
		code := ExitUsage // cobra's own errors: unknown verb, bad flag, arity
		var exit *ExitError
		if errors.As(err, &exit) {
			code = exit.Code
			if exit.Err == nil {
				return code
			}
		}
		fmt.Fprintf(a.Stderr, "%s %v\n", paletteFor(a.Stderr, a.Getenv).concern("defios:"), err)
		return code
	}
	return ExitOK
}

func (a App) rootCommand(g *globals) *cobra.Command {
	root := &cobra.Command{
		Use:           "defios",
		Short:         "A self-hosted multi-party computation wallet Node",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetIn(a.Stdin)
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	root.PersistentFlags().StringVar(&g.dir, "dir", "", "config and data directory (one tree; overrides env and XDG)")
	root.PersistentFlags().BoolVar(&g.json, "json", false, "machine-readable output")

	root.AddCommand(initCommand(g))
	root.AddCommand(nodeCommand(g))
	root.AddCommand(groupCommand(g))
	root.AddCommand(serveCommand(g))
	root.AddCommand(conversationCommand(g))
	root.AddCommand(networkCommand(g))
	root.AddCommand(providerCommand(g))
	root.AddCommand(agentCommand(g))
	root.AddCommand(hookCommand(g))
	root.AddCommand(scheduleCommand(g))
	root.AddCommand(jobCommand(g))
	root.AddCommand(triggerCommand(g))
	root.AddCommand(pluginCommand(g))
	root.AddCommand(mcpCommand())
	root.AddCommand(secretCommand(g))
	root.AddCommand(signCommand(g))
	root.AddCommand(sessionCommand(g))
	root.AddCommand(keyCommand(g))
	root.AddCommand(coslCommand(g))
	root.AddCommand(outboxCommand(g))
	root.AddCommand(backupCommand(g))
	root.AddCommand(passphraseCommand(g))
	root.AddCommand(attachCommand(g))
	for _, c := range root.Commands() {
		rejectUnknownVerbs(c)
	}
	return root
}

// rejectUnknownVerbs makes cmd, and each group of verbs under it, refuse a
// verb it does not have, as the root does; cobra would print the group's
// help and succeed. A group named alone still prints its help.
func rejectUnknownVerbs(cmd *cobra.Command) {
	if !cmd.HasSubCommands() {
		return
	}
	if !cmd.Runnable() {
		cmd.Args = func(c *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown command %q for %q", args[0], c.CommandPath())
			}
			return nil
		}
		cmd.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	}
	for _, c := range cmd.Commands() {
		rejectUnknownVerbs(c)
	}
}
