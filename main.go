// cvox-core is the runtime of the cvox Claude Code plugin. The plugin's hooks
// pipe each hook event into `cvox-core notify`, which decides whether the
// event deserves a voice alert and speaks it. It is not meant to be installed
// or run by hand.
package main

import (
	"fmt"
	"os"

	"github.com/lmk123/cvox-core/internal/notify"
)

// version is injected at build time by goreleaser (-X main.version=...).
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "notify":
		runNotify()
		// A hook must never fail because of cvox: always exit 0.
		os.Exit(0)
	case "--version", "-v", "version":
		fmt.Println("cvox-core", version)
	case "--help", "-h", "help":
		usage()
	default:
		fmt.Fprintln(os.Stderr, "cvox-core: unknown command:", os.Args[1])
		usage()
		os.Exit(2)
	}
}

// runNotify handles one hook event. Every failure is swallowed (fail-open),
// including a panic, so the hook that called us never reports an error.
func runNotify() {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintln(os.Stderr, "cvox-core: panic:", r)
		}
	}()

	stdinIsTTY := false
	if fi, err := os.Stdin.Stat(); err == nil {
		// Run by hand in a terminal: don't hang waiting for input.
		stdinIsTTY = fi.Mode()&os.ModeCharDevice != 0
	}
	cwd, _ := os.Getwd()
	notify.Run(os.Stdin, notify.Env{
		Getenv:     os.Getenv,
		Cwd:        cwd,
		StdinIsTTY: stdinIsTTY,
		Stderr:     os.Stderr,
	})
}

func usage() {
	fmt.Fprintln(os.Stderr, `cvox-core - runtime of the cvox Claude Code plugin

Usage:
  cvox-core notify      Handle one Claude Code hook event read from stdin
  cvox-core --version   Print the version

This binary is installed and called by the cvox plugin; see
https://github.com/lmk123/cc-plugins to install the plugin.`)
}
