package notify

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lmk123/cvox-core/internal/locale"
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

func TestRunChildPending(t *testing.T) {
	// A child session stops to wait for a background shell, and the app wakes
	// its parent with the report. Both run cvox-core with the same plugin data
	// directory, each with its own Desktop session id.
	h := newHarness(t)
	h.setOption("STOP_MESSAGE", "stop")
	h.setOption("DEBUG", "true")
	data := t.TempDir()
	h.env["CLAUDE_PLUGIN_DATA"] = data
	marker := filepath.Join(data, pendingDirName, childID)

	// Each Stop belongs to the transcript's last turn, so the transcripts grow
	// turn by turn.
	childTurn1 := append(append([]string{userPrompt("host_synthetic", "c1", childBrief)},
		backgroundBash("c1")...),
		assistantEntry("Waiting for the background lint."))
	childTurn2 := []string{
		userPrompt("task_notification", "c2", "<task-notification/>"),
		wrapUpUse("assistant"),
		assistantEntry("PR #9 opened."),
	}
	parentTurns := []string{
		userPrompt("human", "p1", "fix issue 9 in a new session"),
		startSessionUse("toolu_p1", true),
		toolResultFor("p1", "toolu_p1", startedText, false),
		reportPrompt("p2", reportNote(childID, finishedBranch)),
		assistantEntry("It's still running the lint; waiting for it."),
	}
	child := writeTranscript(t, childTurn1...)
	parent := writeTranscript(t, parentTurns...)
	grow := func(path string, lines ...string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	stop := func(session, transcript, promptID string, bg json.RawMessage) {
		h.env[envHostSessionID] = session
		fields := map[string]any{"transcript_path": transcript, "prompt_id": promptID}
		if bg != nil {
			fields["background_tasks"] = bg
		}
		h.run(event("Stop", fields))
	}

	// The child's brief turn stops with the lint running: muted as a child
	// session, and its marker is written.
	stop(childID, child, "c1", runningShell)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("child marker not written: %v", err)
	}
	// The parent's turn woken by that report: muted.
	stop("local_parent", parent, "p2", nil)
	h.wantSpoken()

	// The lint ends, the child finishes and wraps up: its marker is removed,
	// and the parent's turn woken by that report alerts.
	grow(child, childTurn2...)
	stop(childID, child, "c2", nil)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("child marker not removed: %v", err)
	}
	grow(parent, reportPrompt("p3", reportNote(childID, finishedBranch)), assistantEntry("PR #9 is open."))
	stop("local_parent", parent, "p3", nil)
	h.wantSpoken("stop")

	log, err := os.ReadFile(filepath.Join(data, DebugLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "muted=child_pending"); n != 1 {
		t.Errorf("debug log has %d muted=child_pending lines, want 1:\n%s", n, log)
	}
}

func TestRunPendingMarkerErrorIsLogged(t *testing.T) {
	// A data directory that can't hold the marker leaves the mute decision
	// unchanged (muted here, by the running subagent) and logs the error.
	h := newHarness(t)
	h.setOption("STOP_MESSAGE", "stop")
	h.setOption("DEBUG", "true")
	data := t.TempDir()
	h.env["CLAUDE_PLUGIN_DATA"] = data
	h.env[envHostSessionID] = childID
	mustWrite(t, filepath.Join(data, pendingDirName), "not a directory")
	h.run(event("Stop", map[string]any{"background_tasks": []any{
		map[string]any{"type": "subagent", "status": "running"},
	}}))
	h.wantSpoken()
	log, err := os.ReadFile(filepath.Join(data, DebugLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), `error="pending marker: `) {
		t.Errorf("marker error not logged:\n%s", log)
	}
}

func TestRunStopOffWritesNoMarker(t *testing.T) {
	// With the Stop alert and debug off, the rules aren't evaluated at all.
	h := newHarness(t)
	h.setOption("STOP_ENABLED", "false")
	data := t.TempDir()
	h.env["CLAUDE_PLUGIN_DATA"] = data
	h.env[envHostSessionID] = childID
	h.run(event("Stop", map[string]any{"background_tasks": []any{
		map[string]any{"type": "subagent", "status": "running"},
	}}))
	if _, err := os.Stat(filepath.Join(data, pendingDirName)); !os.IsNotExist(err) {
		t.Errorf("marker directory written with the Stop alert off: %v", err)
	}
}

func TestRunBuiltinMessagesByLanguage(t *testing.T) {
	h := newHarness(t)
	cases := []struct{ lang, perm, stop string }{
		{"en", "Claude Code needs permission, from alpha", "Claude Code task completed, from alpha"},
		{"zh-CN", "Claude Code 需要权限，来自 alpha", "Claude Code 任务完成，来自 alpha"},
		{"ja_JP.UTF-8", "Claude Code 権限が必要です、alpha より", "Claude Code タスクが完了しました、alpha より"},
		{"ko", "Claude Code 권한이 필요합니다, alpha 에서", "Claude Code 작업이 완료되었습니다, alpha 에서"},
		{"fr", "Claude Code needs permission, from alpha", "Claude Code task completed, from alpha"},
	}
	for _, c := range cases {
		h.spoken = nil
		h.setOption("LANGUAGE", c.lang)
		h.run(event("PermissionRequest", map[string]any{"cwd": "/work/alpha", "tool_name": "Bash"}))
		h.run(event("Stop", map[string]any{"cwd": "/work/alpha"}))
		h.wantSpoken(c.perm, c.stop)
	}
}

func TestRunAutoLanguageUsesCache(t *testing.T) {
	// A fresh cache in CLAUDE_PLUGIN_DATA answers "auto" without probing.
	h := newHarness(t)
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, locale.CacheFile), []byte("ko\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.env["CLAUDE_PLUGIN_DATA"] = data
	h.run(event("Stop", map[string]any{"cwd": "/work/alpha"}))
	h.wantSpoken("Claude Code 작업이 완료되었습니다, alpha 에서")
}

func TestRunProjectName(t *testing.T) {
	h := newHarness(t)
	h.setOption("LANGUAGE", "en")
	root := t.TempDir()
	repo := filepath.Join(root, "myrepo")
	wt := filepath.Join(repo, ".claude", "worktrees", "frosty-burnell-ed71e8")
	gitdir := filepath.Join(repo, ".git", "worktrees", "frosty-burnell-ed71e8")
	for _, d := range []string{wt, gitdir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, filepath.Join(gitdir, "commondir"), "../..\n")
	mustWrite(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")

	// A Desktop worktree speaks the main repository's name.
	h.run(event("Stop", map[string]any{"cwd": wt}))
	// .cvox.yml under CLAUDE_PROJECT_DIR wins over git.
	mustWrite(t, filepath.Join(wt, ".cvox.yml"), "project: Shiny App\n")
	h.env["CLAUDE_PROJECT_DIR"] = wt
	h.run(event("Stop", map[string]any{"cwd": filepath.Join(root, "unrelated")}))
	// No cwd in the payload: the process cwd is used.
	delete(h.env, "CLAUDE_PROJECT_DIR")
	h.cwd = wt
	h.run(event("Stop", nil))
	h.wantSpoken(
		"Claude Code task completed, from myrepo",
		"Claude Code task completed, from Shiny App",
		"Claude Code task completed, from Shiny App",
	)
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
