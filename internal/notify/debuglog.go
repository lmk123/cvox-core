package notify

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DebugLogFile is the debug log's file name under the plugin data directory.
const DebugLogFile = "debug.log"

// debugLogMaxSize caps the debug log: past it, the log is moved to
// debug.log.1 (replacing an older one) and a new one is started.
const debugLogMaxSize = 1 << 20

// debugLog appends one line per event (and per swallowed error) when the
// debug option is on. It writes to <dataDir>/debug.log, or to stderr when
// there is no data directory or the file can't be written. Never into the
// project directory.
type debugLog struct {
	enabled bool
	dataDir string
	stderr  io.Writer
	now     func() time.Time
}

// event logs a received hook event: time, hook_event_name, tool_name, cwd and,
// when a built-in mute rule silenced it, muted=<reason>. Only these parsed
// fields are written, never tool_input or prompts.
func (l debugLog) event(input hookInput, cwd, muteReason string) {
	if !l.enabled {
		return
	}
	line := "event=" + input.HookEventName + " tool=" + input.ToolName + " cwd=" + cwd
	if muteReason != "" {
		line += " muted=" + muteReason
	}
	l.write(line)
}

// errorf logs an error that was swallowed to keep the hook silent.
func (l debugLog) errorf(format string, args ...any) {
	if !l.enabled {
		return
	}
	l.write("error=" + fmt.Sprintf("%q", fmt.Sprintf(format, args...)))
}

func (l debugLog) write(line string) {
	line = l.now().Format(time.RFC3339) + " " + strings.ReplaceAll(line, "\n", " ") + "\n"
	if l.dataDir != "" {
		if err := appendLog(filepath.Join(l.dataDir, DebugLogFile), line); err == nil {
			return
		}
	}
	if l.stderr != nil {
		io.WriteString(l.stderr, "cvox-core: "+line)
	}
}

func appendLog(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if fi, err := os.Stat(path); err == nil && fi.Size() > debugLogMaxSize {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}
