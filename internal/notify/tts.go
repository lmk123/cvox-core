package notify

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// engine identifies the platform TTS backend.
type engine int

const (
	engineNone   engine = iota
	engineSay           // macOS `say`
	engineEspeak        // Linux `espeak`, or `espeak-ng` when only that is installed
	engineSAPI          // Windows SAPI via PowerShell
)

func engineFor(goos string) engine {
	switch goos {
	case "darwin":
		return engineSay
	case "windows":
		return engineSAPI
	case "linux", "freebsd", "openbsd", "netbsd":
		return engineEspeak
	default:
		return engineNone
	}
}

// sapiScript drives the Windows Speech API; the message arrives via the
// CVOX_MSG environment variable. Using an env var instead of $args because
// PowerShell's -Command does not bind subsequent arguments to $args (and it
// keeps the message out of PowerShell's parser).
const sapiScript = `Add-Type -AssemblyName System.Speech; ` +
	`$s = New-Object System.Speech.Synthesis.SpeechSynthesizer; ` +
	`$s.Speak($env:CVOX_MSG)`

// lookPath finds an executable in PATH; tests replace it.
var lookPath = exec.LookPath

// espeakCommand returns "espeak", or "espeak-ng" when only espeak-ng is on
// PATH: Debian and Ubuntu ship /usr/bin/espeak in a separate compatibility
// package, so an espeak-ng install alone has no `espeak`. Both take the same
// arguments.
func espeakCommand() string {
	if _, err := lookPath("espeak"); err != nil {
		if _, err := lookPath("espeak-ng"); err == nil {
			return "espeak-ng"
		}
	}
	return "espeak"
}

// speakTimeout bounds one utterance, so a hung TTS engine can't hold the hook
// until Claude Code's own hook timeout.
const speakTimeout = 30 * time.Second

// speakCmd builds (but does not start) the TTS command for message, or nil if
// the platform has no known engine.
func speakCmd(ctx context.Context, goos, message string) *exec.Cmd {
	switch engineFor(goos) {
	case engineSay:
		// "--" so a message starting with "-" isn't taken as an option.
		return exec.CommandContext(ctx, "say", "--", message)
	case engineEspeak:
		return exec.CommandContext(ctx, espeakCommand(), "--", message)
	case engineSAPI:
		cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", sapiScript)
		cmd.Env = append(os.Environ(), "CVOX_MSG="+message)
		return cmd
	default:
		return nil
	}
}

// errNoEngine is returned when the platform has no known TTS engine.
type errNoEngine struct{ goos string }

func (e errNoEngine) Error() string { return "no TTS engine for " + e.goos }

// speak says message with the platform TTS engine and waits until it is done.
func speak(message string) error {
	ctx, cancel := context.WithTimeout(context.Background(), speakTimeout)
	defer cancel()
	cmd := speakCmd(ctx, runtime.GOOS, message)
	if cmd == nil {
		return errNoEngine{runtime.GOOS}
	}
	return cmd.Run()
}
