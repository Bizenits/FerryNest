package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/platform"
)

// joinHook, when set, replaces the plain connect of a headless start: the
// unattended join of `ferrynest join` / `--headless --join`.
var joinHook func(ctx context.Context, a *agent.Agent, stop context.CancelFunc)

// joinExit is the process exit code after an unattended join run.
var joinExit int

const fullAccountRefusal = `ferrynest: refusing to join: this is a normal "add computer" link, which gives this
machine access to EVERY space of the account. For sandboxes, containers and CI use an
agent device link (Hub web page → My computers → Agent device link, the client app,
or the MCP tool create_agent_device_link): it is limited to chosen spaces and expires.
If this machine really should get the whole account, run again with --allow-full-account.`

// joinErrorText maps a join error to the message and exit code printed.
func joinErrorText(err error) (string, int) {
	if errors.Is(err, agent.ErrFullAccountLink) {
		return fullAccountRefusal, 2
	}
	var ue *agent.UserError
	if errors.As(err, &ue) {
		return "ferrynest: join failed: " + ue.Localize("en"), 1
	}
	return "ferrynest: join failed: " + err.Error(), 1
}

// printJoinSummary writes what was joined, for people and scripts.
func printJoinSummary(w io.Writer, s *agent.JoinSummary, asJSON bool) {
	if asJSON {
		b, _ := json.MarshalIndent(s, "", "  ")
		fmt.Fprintln(w, string(b))
		return
	}
	verb := "joined"
	if s.AlreadyJoined {
		verb = "already joined"
	}
	fmt.Fprintf(w, "FerryNest: %s %s (%s) as %q, account %s\n", verb, s.HubName, s.HubURL, s.Device, s.Account)
	if s.Agent != nil {
		fmt.Fprintf(w, "  agent device: %s, removed automatically at %s\n", s.Agent.Mode, s.Agent.ExpiresAt.Local().Format(time.RFC3339))
	} else {
		fmt.Fprintln(w, "  full computer of the account (every space is offered to it)")
	}
	if s.Unconfirmed {
		fmt.Fprintf(w, "  NOT CONFIRMED YET: nothing syncs until you open FerryNest on a computer that is\n  already connected and click \"It is mine\". Code of this computer: %s\n", s.Fingerprint)
	}
	for _, sp := range s.Spaces {
		fmt.Fprintf(w, "  space %q → %s (%s)\n", sp.Name, sp.Path, sp.Mode)
	}
	if len(s.PendingSpaces) > 0 {
		fmt.Fprintf(w, "  still being set up: %s\n", strings.Join(s.PendingSpaces, ", "))
	}
}

func setJoinHook(link string, opts agent.JoinOptions, asJSON, exitAfter bool) {
	joinHook = func(ctx context.Context, a *agent.Agent, stop context.CancelFunc) {
		res, err := a.UnattendedJoin(ctx, link, opts)
		if err != nil {
			msg, code := joinErrorText(err)
			fmt.Fprintln(os.Stderr, msg)
			joinExit = code
			stop()
			return
		}
		printJoinSummary(os.Stdout, res, asJSON)
		if exitAfter {
			stop()
		}
	}
}

// runJoin implements `ferrynest join <link>`: connect this machine without
// any dialog (running the command is the operator's explicit action), then
// keep syncing in the foreground like `--headless` (or exit with --exit).
func runJoin(args []string) {
	fs := flag.NewFlagSet("join", flag.ExitOnError)
	root := fs.String("root", "", "folder where the spaces are placed (default: the FerryNest folder)")
	name := fs.String("name", "", "device name shown on the other computers (default: host name)")
	mcpLevel := fs.String("mcp", "", "AI agent access on this machine: off, read or manage (default: unchanged)")
	allowFull := fs.Bool("allow-full-account", false, "also accept a normal \"add computer\" link (access to the whole account)")
	dir := fs.String("config-dir", "", "configuration directory (default: <user config dir>/FerryNest)")
	port := fs.Int("port", 8385, "local port of the web UI")
	exitAfter := fs.Bool("exit", false, "exit after joining instead of syncing in the foreground")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	wait := fs.Duration("wait", 90*time.Second, "how long to wait for the spaces to be set up before printing")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: ferrynest join <link> [--root DIR] [--name NAME] [--mcp read|manage] [--allow-full-account] [--exit] [--json]")
		fs.PrintDefaults()
	}
	// flags may come before or after the link
	_ = fs.Parse(args)
	link := ""
	if fs.NArg() > 0 {
		link = fs.Arg(0)
		_ = fs.Parse(fs.Args()[1:])
	}
	if link == "" {
		link = os.Getenv("FERRYNEST_JOIN_LINK")
	}
	if link == "" || fs.NArg() > 0 {
		fs.Usage()
		os.Exit(2)
	}
	if *dir == "" {
		*dir = platform.ConfigDir()
	}
	setupLogging(*dir)
	setJoinHook(link, agent.JoinOptions{Root: *root, Name: *name, AllowFullAccount: *allowFull, MCP: *mcpLevel, Wait: *wait}, *asJSON, *exitAfter)
	runHeadless(*dir, *port, "")
	os.Exit(joinExit)
}
