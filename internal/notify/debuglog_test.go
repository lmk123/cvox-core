package notify

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var fixedNow = func() time.Time { return time.Date(2026, 12, 6, 11, 30, 0, 0, time.FixedZone("CST", 8*3600)) }

func TestDebugLogEventLines(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugin-data") // created on demand
	l := debugLog{enabled: true, dataDir: dir, now: fixedNow}
	l.event(hookInput{HookEventName: "PermissionRequest", Cwd: "/ignored", ToolName: "Bash"}, "/work/alpha", "")
	l.event(hookInput{HookEventName: "Stop"}, "/work/alpha", "child_session")

	got, err := os.ReadFile(filepath.Join(dir, DebugLogFile))
	if err != nil {
		t.Fatal(err)
	}
	want := "2026-12-06T11:30:00+08:00 event=PermissionRequest tool=Bash cwd=/work/alpha\n" +
		"2026-12-06T11:30:00+08:00 event=Stop tool= cwd=/work/alpha muted=child_session\n"
	if string(got) != want {
		t.Errorf("log =\n%s\nwant\n%s", got, want)
	}
}

func TestDebugLogDisabled(t *testing.T) {
	dir := t.TempDir()
	var stderr bytes.Buffer
	l := debugLog{enabled: false, dataDir: dir, stderr: &stderr, now: fixedNow}
	l.event(hookInput{HookEventName: "Stop"}, "/x", "")
	l.errorf("boom")
	if _, err := os.Stat(filepath.Join(dir, DebugLogFile)); !os.IsNotExist(err) {
		t.Errorf("disabled log wrote a file: %v", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("disabled log wrote to stderr: %q", stderr.String())
	}
}

func TestDebugLogStderrFallback(t *testing.T) {
	var stderr bytes.Buffer
	l := debugLog{enabled: true, stderr: &stderr, now: fixedNow}
	l.event(hookInput{HookEventName: "Stop"}, "/x", "")
	l.errorf("speak: %v", errors.New("exec: \"say\": not found\nsecond line"))
	want := "cvox-core: 2026-12-06T11:30:00+08:00 event=Stop tool= cwd=/x\n" +
		"cvox-core: 2026-12-06T11:30:00+08:00 error=\"speak: exec: \\\"say\\\": not found\\nsecond line\"\n"
	if stderr.String() != want {
		t.Errorf("stderr =\n%s\nwant\n%s", stderr.String(), want)
	}

	// An unwritable data dir (a file) also falls back to stderr.
	stderr.Reset()
	file := filepath.Join(t.TempDir(), "file")
	mustWrite(t, file, "")
	l.dataDir = file
	l.event(hookInput{HookEventName: "Stop"}, "/x", "")
	if !strings.Contains(stderr.String(), "event=Stop") {
		t.Errorf("unwritable dir: stderr = %q", stderr.String())
	}
}

func TestDebugLogRotates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DebugLogFile)
	mustWrite(t, path, strings.Repeat("x", debugLogMaxSize+1))
	l := debugLog{enabled: true, dataDir: dir, now: fixedNow}
	l.event(hookInput{HookEventName: "Stop"}, "/x", "")
	got, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(got), "2026-") || len(got) > 200 {
		t.Errorf("new log = %q", got)
	}
	if fi, err := os.Stat(path + ".1"); err != nil || fi.Size() != debugLogMaxSize+1 {
		t.Errorf("rotated log: %v", err)
	}
}

// debugHarness is a harness with debug on and a plugin data dir.
func debugHarness(t *testing.T) (*harness, string) {
	h := newHarness(t)
	data := t.TempDir()
	h.env["CLAUDE_PLUGIN_DATA"] = data
	h.setOption("DEBUG", "true")
	h.setOption("LANGUAGE", "en")
	return h, filepath.Join(data, DebugLogFile)
}

func logLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestRunDebugLogMalformedAndMutedTool(t *testing.T) {
	h, logPath := debugHarness(t)
	proj := h.cwd

	// A syntax error (e.g. truncated stdin) drops the whole event and is
	// logged as an error, unlike a mistyped field.
	h.run(strings.TrimSuffix(event("Stop", map[string]any{"cwd": proj}), "}"))
	h.run(event("PermissionRequest", map[string]any{"cwd": proj, "tool_name": "mcp__Claude_Browser__navigate"}))
	// Ignored events are logged too.
	h.run(event("PreToolUse", map[string]any{"cwd": proj, "tool_name": "Read"}))
	h.wantSpoken()

	lines := logLines(t, logPath)
	if len(lines) != 3 {
		t.Fatalf("log lines = %q, want 3", lines)
	}
	if !strings.Contains(lines[0], ` error="decode stdin: `) {
		t.Errorf("line 1 = %q, want a decode error", lines[0])
	}
	if !strings.HasSuffix(lines[1], "event=PermissionRequest tool=mcp__Claude_Browser__navigate cwd="+proj+" muted=tool") {
		t.Errorf("line 2 = %q, want a PermissionRequest line ending in muted=tool", lines[1])
	}
	if !strings.HasSuffix(lines[2], "event=PreToolUse tool=Read cwd="+proj) {
		t.Errorf("line 3 = %q", lines[2])
	}
	// Nothing is written into the project directory.
	if entries, _ := os.ReadDir(proj); len(entries) != 0 {
		t.Errorf("project dir has files: %v", entries)
	}
}

func TestRunDebugLogNamelessEvent(t *testing.T) {
	// A payload without a (usable) hook_event_name is ignored but logged.
	h, logPath := debugHarness(t)
	h.run(`{}`)
	h.run(`{"hook_event_name":1}`)
	h.wantSpoken()

	lines := logLines(t, logPath)
	if len(lines) != 3 {
		t.Fatalf("log lines = %q, want 3", lines)
	}
	if !strings.HasSuffix(lines[0], "event= tool= cwd="+h.cwd) {
		t.Errorf("line 1 = %q", lines[0])
	}
	if !strings.Contains(lines[1], `error="decode stdin (continuing): `) {
		t.Errorf("line 2 = %q, want the type error", lines[1])
	}
	if !strings.HasSuffix(lines[2], "event= tool= cwd="+h.cwd) {
		t.Errorf("line 3 = %q", lines[2])
	}
}

func TestRunDebugLogSwitchedOffAndSpeakError(t *testing.T) {
	h, logPath := debugHarness(t)
	h.setOption("PERMISSION_ENABLED", "false")
	h.run(event("PermissionRequest", map[string]any{"tool_name": "Bash"}))
	h.wantSpoken()

	speakFunc = func(string) error { return errors.New("exec: \"espeak\": executable file not found") }
	h.run(event("Stop", nil))

	lines := logLines(t, logPath)
	if len(lines) != 3 {
		t.Fatalf("log lines = %q, want 3", lines)
	}
	if !strings.HasSuffix(lines[0], "event=PermissionRequest tool=Bash cwd="+h.cwd) {
		t.Errorf("line 1 = %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], "event=Stop tool= cwd="+h.cwd) {
		t.Errorf("line 2 = %q", lines[1])
	}
	if !strings.Contains(lines[2], `error="speak: exec: \"espeak\"`) {
		t.Errorf("line 3 = %q, want the speak error", lines[2])
	}
}

func TestRunDebugLogPanic(t *testing.T) {
	// A panic is swallowed like any other error and lands in the debug log.
	h, logPath := debugHarness(t)
	speakFunc = func(string) error { panic("boom") }
	h.run(event("Stop", nil))

	lines := logLines(t, logPath)
	if len(lines) != 2 {
		t.Fatalf("log lines = %q, want 2", lines)
	}
	if !strings.Contains(lines[1], `error="panic: boom"`) {
		t.Errorf("line 2 = %q, want the panic", lines[1])
	}
}

func TestRunDebugOffWritesNothing(t *testing.T) {
	h := newHarness(t)
	data := t.TempDir()
	h.env["CLAUDE_PLUGIN_DATA"] = data
	h.setOption("STOP_MESSAGE", "done")
	h.run(event("Stop", nil))
	h.run("garbage")
	if _, err := os.Stat(filepath.Join(data, DebugLogFile)); !os.IsNotExist(err) {
		t.Errorf("debug off wrote a log: %v", err)
	}
	if h.stderr.Len() != 0 {
		t.Errorf("debug off wrote to stderr: %q", h.stderr.String())
	}
}

func TestRunDebugWithoutDataDirUsesStderr(t *testing.T) {
	h := newHarness(t)
	h.setOption("DEBUG", "1")
	h.setOption("STOP_MESSAGE", "done")
	h.run(event("Stop", map[string]any{"cwd": "/work/alpha"}))
	if !strings.Contains(h.stderr.String(), "event=Stop tool= cwd=/work/alpha") {
		t.Errorf("stderr = %q", h.stderr.String())
	}
	h.wantSpoken("done")
}

func TestRunStopMuteDebugLog(t *testing.T) {
	// Debug on and the task-completed alert off: nothing is spoken, yet the
	// mute rules still run and the log carries the mute reason.
	h, logPath := debugHarness(t)
	h.setOption("STOP_ENABLED", "false")
	transcript := writeTranscript(t,
		userPrompt("host_synthetic", "c1", childBrief),
		userPrompt("task_notification", "c2", "<task-notification/>"),
	)
	mainTranscript := writeTranscript(t,
		userPrompt("human", "h1", "/pr-review-loop"),
		userPrompt("host_synthetic", "h2", "<system-reminder>round 1 ended</system-reminder>"),
		startSessionUse("toolu_h2", true),
		toolResultFor("h2", "toolu_h2", startedText, false),
	)

	stop := func(fields map[string]any) string { return event("Stop", fields) }
	for _, p := range []string{
		stop(map[string]any{"background_tasks": []any{map[string]any{"type": "subagent", "status": "running"}}}),
		// A wrongly typed field must not drop the event: it is still logged.
		stop(map[string]any{"prompt_id": 42}),
		stop(map[string]any{"transcript_path": transcript, "prompt_id": "c2", "background_tasks": []any{}}),
		stop(map[string]any{"transcript_path": transcript, "prompt_id": "missing"}),
		stop(map[string]any{"transcript_path": mainTranscript, "prompt_id": "h2"}),
	} {
		h.run(p)
	}
	h.wantSpoken()

	var events []string
	for _, l := range logLines(t, logPath) {
		if strings.Contains(l, " event=") {
			events = append(events, l)
		}
	}
	if len(events) != 5 {
		t.Fatalf("expected 5 event lines, got %d: %q", len(events), events)
	}
	wantSuffix := []string{" muted=background_tasks", "", " muted=child_session", "", " muted=session_pending"}
	for i, suffix := range wantSuffix {
		if suffix == "" {
			if strings.Contains(events[i], "muted=") {
				t.Errorf("event %d = %q, want no mute reason", i+1, events[i])
			}
		} else if !strings.HasSuffix(events[i], suffix) {
			t.Errorf("event %d = %q, want suffix %q", i+1, events[i], suffix)
		}
	}
}
