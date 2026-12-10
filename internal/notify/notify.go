// Package notify handles a single Claude Code hook event read from stdin:
// it decides whether the event deserves a voice alert and speaks it.
//
// Everything here fails open: an unreadable payload, a missing field or a TTS
// error means "stay silent" (or, for the mute rules, "alert as usual"), and
// never an error the calling hook would report.
package notify

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/lmk123/cvox-core/internal/locale"
	"github.com/lmk123/cvox-core/internal/options"
	"github.com/lmk123/cvox-core/internal/project"
)

// hookInput is the subset of the hook stdin payload cvox-core reads.
type hookInput struct {
	HookEventName  string `json:"hook_event_name"`
	Cwd            string `json:"cwd"`
	ToolName       string `json:"tool_name"`
	TranscriptPath string `json:"transcript_path"`
	PromptID       string `json:"prompt_id"`
	// BackgroundTasks stays raw and is decoded on its own, so an unexpected
	// shape can't break decoding of the whole payload.
	BackgroundTasks json.RawMessage `json:"background_tasks"`
}

// envPluginData names the plugin's persistent data directory (may be unset).
const envPluginData = "CLAUDE_PLUGIN_DATA"

// envProjectDir names the project root Claude Code was started in (may be
// unset). It is searched for .cvox.yml before the hook's cwd.
const envProjectDir = "CLAUDE_PROJECT_DIR"

// Event keys: which alert a hook event drives.
const (
	keyPermission = "permission"
	keyStop       = "stop"
)

// eventKey maps a hook event name to the alert it drives, or "" for events
// cvox-core ignores.
func eventKey(hookEventName string) string {
	switch hookEventName {
	case "PermissionRequest":
		return keyPermission
	case "Stop":
		return keyStop
	default:
		return ""
	}
}

// Env is what Run reads from the process.
type Env struct {
	// Getenv reads an environment variable (os.Getenv in production).
	Getenv func(string) string
	// Cwd is the process working directory, used when the payload has no cwd.
	Cwd string
	// StdinIsTTY makes Run a no-op, so running `cvox-core notify` by hand in a
	// terminal doesn't hang waiting for input.
	StdinIsTTY bool
	// Stderr receives the debug log when there is no plugin data directory
	// (or it can't be written).
	Stderr io.Writer
}

// speakFunc speaks a message. Tests replace it to capture what would be said.
var speakFunc = speak

// Run handles one hook event read from r. It never returns an error: every
// failure leaves the event silent.
func Run(r io.Reader, env Env) {
	if env.StdinIsTTY {
		return
	}
	opts := options.FromEnv(env.Getenv)

	log := debugLog{
		enabled: opts.Debug,
		dataDir: env.Getenv(envPluginData),
		stderr:  env.Stderr,
		now:     time.Now,
	}
	// A panic is one more swallowed error: keep it out of the hook, but put it
	// in the debug log like the others.
	defer func() {
		if p := recover(); p != nil {
			log.errorf("panic: %v", p)
		}
	}()

	raw, err := io.ReadAll(r)
	if err != nil {
		log.errorf("read stdin: %v", err)
		return
	}
	if strings.TrimSpace(string(raw)) == "" {
		return
	}
	var input hookInput
	if err := json.Unmarshal(raw, &input); err != nil {
		// A field with an unexpected type still leaves every other field
		// decoded; only the rule that needs the bad field loses its input.
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			log.errorf("decode stdin: %v", err)
			return
		}
		log.errorf("decode stdin (continuing): %v", err)
	}
	// A payload without a usable hook_event_name maps to no alert (eventKey)
	// but is still logged below, like any other ignored event.
	cwd := input.Cwd
	if cwd == "" {
		cwd = env.Cwd
	}

	key := eventKey(input.HookEventName)
	enabled, message := alertFor(key, opts)

	// Built-in mute rules. Evaluated only when they matter (the alert is on,
	// or debug wants to log the reason), so a silenced alert never reads the
	// transcript or writes a pending marker.
	muteReason := ""
	if key != "" && (enabled || opts.Debug) {
		marks := newPendingMarks(env.Getenv(envPluginData), env.Getenv(envHostSessionID))
		muteReason = muteReasonFor(key, input, marks, log)
	}

	// In debug mode every received event is logged, including the ones that
	// are ignored, switched off or muted below.
	log.event(input, cwd, muteReason)

	if key == "" || !enabled || muteReason != "" {
		return
	}
	if message == "" {
		lang := locale.Resolve(opts.Language, env.Getenv(envPluginData))
		message = builtinMessage(key, lang)
	}
	if strings.Contains(message, "{project}") {
		name := project.Name(env.Getenv(envProjectDir), cwd)
		message = strings.ReplaceAll(message, "{project}", name)
	}
	if err := speakFunc(message); err != nil {
		log.errorf("speak: %v", err)
	}
}

// alertFor returns whether the alert for key is on and its custom message
// ("" for the built-in text).
func alertFor(key string, opts options.Options) (enabled bool, message string) {
	switch key {
	case keyPermission:
		return opts.PermissionEnabled, opts.PermissionMessage
	case keyStop:
		return opts.StopEnabled, opts.StopMessage
	}
	return false, ""
}

// muteReasonFor returns why the event for key should stay silent under the
// built-in mute rules, or "" to alert. For Stop it also records whether this
// session will run another turn on its own (pending.go).
func muteReasonFor(key string, input hookInput, marks pendingMarks, log debugLog) string {
	switch key {
	case keyPermission:
		// Some tools (Claude Desktop's Preview tools) fire PermissionRequest
		// but are auto-approved without ever prompting the user.
		if input.ToolName != "" && IsToolMuted(input.ToolName) {
			return muteReasonTool
		}
	case keyStop:
		reason, pending := stopMuteReason(input, marks.isPending)
		if err := marks.record(pending); err != nil {
			log.errorf("pending marker: %v", err)
		}
		return reason
	}
	return ""
}

// builtinMessage returns the built-in text of the alert for key in lang (a
// Locales key).
func builtinMessage(key, lang string) string {
	m, ok := locale.Locales[lang]
	if !ok {
		m = locale.Locales[locale.DefaultLanguage]
	}
	if key == keyPermission {
		return m.Permission
	}
	return m.Stop
}
