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
	engineEspeak        // Linux `espeak`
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
		return exec.CommandContext(ctx, "espeak", "--", message)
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
