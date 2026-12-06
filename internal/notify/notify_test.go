package notify

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// harness runs Run with a fake environment and records what would be spoken.
type harness struct {
	t      *testing.T
	env    map[string]string
	cwd    string
	stderr bytes.Buffer
	spoken []string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, env: map[string]string{}, cwd: t.TempDir()}
	prev := speakFunc
	speakFunc = func(msg string) error {
		h.spoken = append(h.spoken, msg)
		return nil
	}
	t.Cleanup(func() { speakFunc = prev })
	return h
}

// setOption sets CLAUDE_PLUGIN_OPTION_<key>.
func (h *harness) setOption(key, value string) {
	h.env["CLAUDE_PLUGIN_OPTION_"+key] = value
}

func (h *harness) run(payload string) {
	h.t.Helper()
	Run(strings.NewReader(payload), Env{
		Getenv: func(k string) string { return h.env[k] },
		Cwd:    h.cwd,
		Stderr: &h.stderr,
	})
}

// event builds a hook payload; fields override the defaults.
func event(name string, fields map[string]any) string {
	m := map[string]any{"hook_event_name": name}
	for k, v := range fields {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func (h *harness) wantSpoken(want ...string) {
	h.t.Helper()
	if len(h.spoken) != len(want) {
		h.t.Fatalf("spoken = %q, want %q", h.spoken, want)
	}
	for i := range want {
		if h.spoken[i] != want[i] {
			h.t.Errorf("spoken[%d] = %q, want %q", i, h.spoken[i], want[i])
		}
	}
}

func TestRunIgnoresNonEvents(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{
		"",
		"   \n",
		"not json",
		`{"hook_event_name":"Stop"`, // truncated
		`{}`,
		event("PreToolUse", map[string]any{"tool_name": "Bash"}),
		event("Notification", nil),
		event("SubagentStop", nil),
	} {
		h.run(p)
	}
	h.wantSpoken()
}

func TestRunStdinTTYIsNoop(t *testing.T) {
	h := newHarness(t)
	Run(strings.NewReader(event("Stop", nil)), Env{
		Getenv:     func(string) string { return "" },
		Cwd:        h.cwd,
		StdinIsTTY: true,
	})
	h.wantSpoken()
}

func TestRunCustomMessages(t *testing.T) {
	h := newHarness(t)
	h.setOption("PERMISSION_MESSAGE", "approve something in {project}")
	h.setOption("STOP_MESSAGE", "{project}: all done")
	h.run(event("PermissionRequest", map[string]any{"cwd": "/work/alpha", "tool_name": "Bash"}))
	h.run(event("Stop", map[string]any{"cwd": "/work/alpha"}))
	h.wantSpoken("approve something in alpha", "alpha: all done")
}

func TestRunSwitches(t *testing.T) {
	h := newHarness(t)
	h.setOption("PERMISSION_MESSAGE", "perm")
	h.setOption("STOP_MESSAGE", "stop")

	h.setOption("PERMISSION_ENABLED", "false")
	h.run(event("PermissionRequest", nil))
	h.run(event("Stop", nil))
	h.wantSpoken("stop")

	h.spoken = nil
	h.setOption("PERMISSION_ENABLED", "TRUE")
	h.setOption("STOP_ENABLED", "0")
	h.run(event("PermissionRequest", nil))
	h.run(event("Stop", nil))
	h.wantSpoken("perm")

	// An unparsable boolean keeps the default (on).
	h.spoken = nil
	h.setOption("STOP_ENABLED", "maybe")
	h.run(event("Stop", nil))
	h.wantSpoken("stop")
}

func TestRunMistypedFieldKeepsEvent(t *testing.T) {
	// A field with the wrong type must not drop the whole event.
	h := newHarness(t)
	h.setOption("STOP_MESSAGE", "done")
	h.run(event("Stop", map[string]any{"prompt_id": 42, "transcript_path": true}))
	h.wantSpoken("done")
}

func TestRunMuteRules(t *testing.T) {
	h := newHarness(t)
	h.setOption("PERMISSION_MESSAGE", "perm")
	h.setOption("STOP_MESSAGE", "stop")

	// Auto-approved Preview/Browser tools stay silent; preview_start alerts.
	h.run(event("PermissionRequest", map[string]any{"tool_name": "mcp__Claude_Browser__navigate"}))
	h.run(event("PermissionRequest", map[string]any{"tool_name": "mcp__Claude_Preview__preview_start"}))
	// A running background subagent will wake the session: silent.
	h.run(event("Stop", map[string]any{"background_tasks": []any{
		map[string]any{"type": "subagent", "status": "running"},
	}}))
	// A Desktop child session's automated turn: silent.
	child := writeTranscript(t,
		userPrompt("host_synthetic", "c1", childBrief),
		userPrompt("task_notification", "c2", "<task-notification/>"),
	)
	h.run(event("Stop", map[string]any{"transcript_path": child, "prompt_id": "c2"}))
	// The child's first turn answers its own brief: also automated, silent.
	h.run(event("Stop", map[string]any{"transcript_path": child, "prompt_id": "c1"}))
	// An unknown prompt id fails open.
	h.run(event("Stop", map[string]any{"transcript_path": child, "prompt_id": "missing"}))
	h.wantSpoken("perm", "stop")
}
