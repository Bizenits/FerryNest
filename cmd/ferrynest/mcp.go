package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"

	"github.com/Bizenits/FerryNest/internal/mcpserver"
	"github.com/Bizenits/FerryNest/internal/platform"
)

// runMCP implements `ferrynest mcp`: an MCP server on stdio for AI agents.
// stdout carries the protocol, so all logging goes to stderr.
func runMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	dir := fs.String("config-dir", "", "configuration directory (default: <user config dir>/FerryNest)")
	noStart := fs.Bool("no-autostart", false, "do not start FerryNest automatically when it is not running")
	_ = fs.Parse(args)
	if *dir == "" {
		*dir = platform.ConfigDir()
	}
	log.SetOutput(os.Stderr)
	b := &mcpserver.Bridge{Dir: *dir, Version: version}
	if !*noStart {
		b.Launch = func() error { return launchBackground(*dir) }
	}
	ctx, cancel := signalContext()
	defer cancel()
	if err := mcpserver.Run(ctx, b); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "ferrynest mcp:", err)
		os.Exit(1)
	}
}

// launchBackground starts the FerryNest app detached from this process.
func launchBackground(dir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"--config-dir", dir}
	if desktopAvailable {
		args = append(args, "--hidden")
	} else {
		args = append(args, "--headless")
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
