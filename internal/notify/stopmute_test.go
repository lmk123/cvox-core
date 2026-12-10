package notify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Transcript line builders mirroring the real Claude Code JSONL shapes.

func userPrompt(origin, promptID, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":       "user",
		"turnOrigin": origin,
		"promptId":   promptID,
		"message":    map[string]any{"role": "user", "content": text},
	})
	return string(b)
}

func userPromptBlocks(origin, promptID, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":       "user",
		"turnOrigin": origin,
		"promptId":   promptID,
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": text},
		}},
	})
	return string(b)
}

func toolResult(promptID string) string {
	b, _ := json.Marshal(map[string]any{
		"type":     "user",
		"promptId": promptID,
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "ok"},
		}},
	})
	return string(b)
}

func metaEntry(origin, promptID string) string {
	b, _ := json.Marshal(map[string]any{
		"type":       "user",
		"isMeta":     true,
		"turnOrigin": origin,
		"promptId":   promptID,
		"message":    map[string]any{"role": "user", "content": "<local-command-caveat>"},
	})
	return string(b)
}

// promptEntry is a user prompt entry with exactly the given extra fields
// (isMeta, turnOrigin, promptSource, origin, ...), for shapes userPrompt can't
// build.
func promptEntry(fields map[string]any, promptID, text string) string {
	e := map[string]any{
		"type":     "user",
		"promptId": promptID,
		"message":  map[string]any{"role": "user", "content": text},
	}
	for k, v := range fields {
		e[k] = v
	}
	b, _ := json.Marshal(e)
	return string(b)
}

// companionMeta is a meta entry Claude Desktop writes next to a turn's prompt
// with the same promptId (seen right before a hand-back and the task
// notification after it): no turnOrigin, origin or promptSource.
func companionMeta(promptID string) string {
	return promptEntry(map[string]any{"isMeta": true, "turnCompanion": true}, promptID,
		"<system-reminder>\n<tools-used-before-summary>Bash</tools-used-before-summary>\n</system-reminder>")
}

// handbackPrompt is the prompt of a turn woken by a subagent's hand-back, as
// Claude Code 2.1.335 writes it in Claude Desktop: a meta entry with
// turnOrigin and origin.kind "peer".
func handbackPrompt(promptID string) string {
	return promptEntry(map[string]any{
		"isMeta":       true,
		"turnOrigin":   "peer",
		"promptSource": "system",
		"turnPromptId": promptID,
		"origin": map[string]any{
			"kind": "peer", "from": "a7f85261c839c3953", "senderTaskId": "a7f85261c839c3953",
			"body": "[Subagent hand-back] The text below is the final report of a subagent.", "handback": true,
		},
	}, promptID, "Another Claude session sent a message: <agent-message from=\"a7f85261c839c3953\">\n[Subagent hand-back] ...</agent-message>")
}

// bareTaskNotification has the shape of the task notification Claude Code
// 2.1.335 writes after a hand-back: not meta and without turnOrigin, but with
// promptSource "system" and origin.kind "task-notification". The ones seen so
// far were transcript-only records (queueTranscriptOnly) that started no turn;
// the tests use it as the prompt of a turn to cover the case where one does.
func bareTaskNotification(promptID string) string {
	return promptEntry(map[string]any{
		"promptSource": "system",
		"origin":       map[string]any{"kind": "task-notification", "producer": "session-task", "runId": "r1"},
	}, promptID, "<task-notification>\n<task-id>a7f85261c839c3953</task-id>\n</task-notification>")
}

func assistantEntry(text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":    "assistant",
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}},
	})
	return string(b)
}

// queuedCommand is a message injected into a running turn. A message the user
// typed mid-turn carries origin {"kind":"human"} in real transcripts; origin
// nil leaves the field out, a shape not seen yet that must alert too.
func queuedCommand(origin map[string]any, prompt string) string {
	a := map[string]any{"type": "queued_command", "prompt": prompt, "commandMode": "prompt"}
	if origin != nil {
		a["origin"] = origin
	}
	b, _ := json.Marshal(map[string]any{"type": "attachment", "attachment": a})
	return string(b)
}

// startSessionUse is an assistant line calling start_session. wake nil leaves
// wake_when_done out; otherwise it is written as given (any JSON value).
func startSessionUse(id string, wake any) string {
	return toolUseLine("assistant", id, "mcp__ccd_session__start_session", wake)
}

func toolUseLine(entryType, id, name string, wake any) string {
	input := map[string]any{"initiation": "user_asked", "context": "fresh", "title": "Round 2", "prompt": "review the PR"}
	if wake != nil {
		input["wake_when_done"] = wake
	}
	b, _ := json.Marshal(map[string]any{
		"type": entryType,
		"message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "text", "text": "Starting the next round."},
			map[string]any{"type": "tool_use", "id": id, "name": name, "input": input},
		}},
	})
	return string(b)
}

// toolResultFor is a user line carrying the tool_result for tool_use id, its
// content an array of text blocks as start_session returns it.
func toolResultFor(promptID, id, text string, isError bool) string {
	b, _ := json.Marshal(map[string]any{
		"type":     "user",
		"promptId": promptID,
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": isError,
				"content": []any{map[string]any{"type": "text", "text": text}}},
		}},
	})
	return string(b)
}

const startedText = `Started session "Round 2" (session_id: local_123, name: round-2). It runs on its own; you get a note here when its turn ends.`

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const childBrief = "<system-reminder>...</system-reminder>\nBackground (from the session that started this one): do X"

// muteOnly is stopMuteReason's mute reason with no pending markers.
func muteOnly(input hookInput) string {
	reason, _ := stopMuteReason(input, nil)
	return reason
}

func TestRunningBackgroundTasks(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want backgroundTasks
	}{
		{"missing", "", backgroundTasks{}},
		{"null", "null", backgroundTasks{}},
		{"empty array", "[]", backgroundTasks{}},
		{"running subagent", `[{"id":"a1","type":"subagent","status":"running","agent_type":"general-purpose"}]`, backgroundTasks{subagent: true}},
		// A background shell may be a dev server that never exits, so rule 1
		// ignores it; rule 4 only counts it with more evidence.
		{"running shell", `[{"id":"b1","type":"shell","status":"running","command":"sleep 60"}]`, backgroundTasks{shell: true}},
		{"running unknown type", `[{"id":"x1","type":"monitor","status":"running"}]`, backgroundTasks{}},
		{"running without type", `[{"id":"x1","status":"running"}]`, backgroundTasks{}},
		{"completed only", `[{"id":"a1","type":"subagent","status":"completed"},{"id":"b2","type":"shell","status":"failed"}]`, backgroundTasks{}},
		{"running subagent among shells", `[{"id":"b1","type":"shell","status":"running"},{"id":"a2","type":"subagent","status":"running"}]`, backgroundTasks{subagent: true, shell: true}},
		{"wrong shape object", `{"status":"running"}`, backgroundTasks{}},
		{"wrong shape string", `"running"`, backgroundTasks{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := runningBackgroundTasks(json.RawMessage(c.raw)); got != c.want {
				t.Errorf("runningBackgroundTasks(%s) = %+v, want %+v", c.raw, got, c.want)
			}
		})
	}
}

func TestStopMuteReason(t *testing.T) {
	// A main session: first prompt typed by the user, later woken by a task
	// notification. Even the task-notification turn must alert.
	mainSession := writeTranscript(t,
		`{"type":"permission-mode","permissionMode":"default"}`,
		metaEntry("", "p1"),
		userPrompt("human", "p1", "fix the bug"),
		assistantEntry("on it"),
		toolResult("p1"),
		userPrompt("task_notification", "p2", "<task-notification>done</task-notification>"),
		assistantEntry("all done"),
	)

	// A Desktop child session: the brief is host_synthetic, then a human
	// follow-up, then a host-injected side-session event.
	childSession := writeTranscript(t,
		`{"type":"permission-mode","permissionMode":"plan"}`,
		metaEntry("", "c1"),
		userPromptBlocks("host_synthetic", "c1", childBrief),
		toolResult("c1"),
		assistantEntry("done with the brief"),
		userPrompt("human", "c2", "also update the docs"),
		toolResult("c2"),
		assistantEntry("docs updated"),
		userPrompt("host_synthetic", "c3", "<side-sessions-event>...</side-sessions-event>"),
		userPrompt("task_notification", "c4", "<task-notification>done</task-notification>"),
		userPrompt("", "c5", "entry without turnOrigin"),
		userPrompt("sdk", "c6", "<command-name>/code-review</command-name>"),
		userPrompt("some_future_origin", "c7", "unknown origin"),
	)

	// A child session whose transcript also contains broken lines and a
	// huge (> bufio default buffer) assistant line before the matching prompt.
	huge := assistantEntry(strings.Repeat("x", 300*1024))
	messyChild := writeTranscript(t,
		`not json at all`,
		userPrompt("host_synthetic", "m1", childBrief),
		huge,
		`{"type":"user", broken`,
		userPrompt("task_notification", "m2", "<task-notification/>"),
	)

	// A tool_result entry that shares the matching promptId must not be taken
	// for the prompt itself (it carries no turnOrigin).
	toolResultFirst := writeTranscript(t,
		userPrompt("host_synthetic", "t1", childBrief),
		toolResult("t2"),
		userPrompt("task_notification", "t2", "<task-notification/>"),
	)

	// Messages injected mid-turn. Automated ones keep the turn muted; one the
	// user typed ("human") or may have typed (no origin, or an unknown kind)
	// makes it alert.
	automatedQueued := writeTranscript(t,
		userPrompt("host_synthetic", "q1", childBrief),
		queuedCommand(nil, "typed during an earlier turn"),
		userPrompt("host_synthetic", "q2", "<side-sessions-event>...</side-sessions-event>"),
		queuedCommand(map[string]any{"kind": "task-notification"}, "<task-notification/>"),
		queuedCommand(map[string]any{"kind": "peer", "from": "a1"}, "<agent-message/>"),
		assistantEntry("done"),
	)
	userQueued := writeTranscript(t,
		userPrompt("host_synthetic", "u1", childBrief),
		queuedCommand(map[string]any{"kind": "task-notification"}, "<task-notification/>"),
		queuedCommand(map[string]any{"kind": "human"}, "also fix Y"),
		assistantEntry("done"),
	)
	noOriginQueued := writeTranscript(t,
		userPrompt("host_synthetic", "o1", childBrief),
		queuedCommand(nil, "?"),
	)
	unknownQueued := writeTranscript(t,
		userPrompt("host_synthetic", "k1", childBrief),
		queuedCommand(map[string]any{"kind": "some_future_kind"}, "?"),
	)
	// A user prompt that merely mentions queued_command is not an attachment.
	mentionQueued := writeTranscript(t,
		userPrompt("host_synthetic", "n1", childBrief),
		userPrompt("human", "n2", `what is "queued_command"?`),
		userPrompt("task_notification", "n3", "<task-notification/>"),
		toolResult("n3"),
	)

	// Claude Desktop can reuse a prompt id for later turns (seen in real
	// transcripts), and the Stop belongs to the last of them.
	reusedByUser := writeTranscript(t,
		userPrompt("host_synthetic", "r1", childBrief),
		toolResult("r1"),
		assistantEntry("done with the brief"),
		userPrompt("human", "r1", "now also do Y"),
		toolResult("r1"),
		assistantEntry("did Y"),
	)
	reusedAutomated := writeTranscript(t,
		userPrompt("host_synthetic", "a1", childBrief),
		metaEntry("", "a1"),
		toolResult("a1"),
		userPrompt("task_notification", "a1", "<task-notification/>"),
		assistantEntry("noted"),
	)
	brokenAfterMatch := writeTranscript(t,
		userPrompt("host_synthetic", "s1", childBrief),
		`{"type":"user","promptId":"s1","message":{"content":"cut`,
	)

	running := json.RawMessage(`[{"id":"a","type":"subagent","status":"running"}]`)

	cases := []struct {
		name  string
		input hookInput
		want  string
	}{
		{"background task running beats everything", hookInput{BackgroundTasks: running, TranscriptPath: mainSession, PromptID: "p1"}, muteReasonBackgroundTasks},
		{"background tasks all completed", hookInput{BackgroundTasks: json.RawMessage(`[{"status":"completed"}]`), TranscriptPath: mainSession, PromptID: "p1"}, ""},

		{"main session human turn", hookInput{TranscriptPath: mainSession, PromptID: "p1"}, ""},
		{"main session task-notification turn", hookInput{TranscriptPath: mainSession, PromptID: "p2"}, ""},

		{"child session first (brief) turn", hookInput{TranscriptPath: childSession, PromptID: "c1"}, muteReasonChildSession},
		{"child session human turn", hookInput{TranscriptPath: childSession, PromptID: "c2"}, ""},
		{"child session host-injected event turn", hookInput{TranscriptPath: childSession, PromptID: "c3"}, muteReasonChildSession},
		{"child session task-notification turn", hookInput{TranscriptPath: childSession, PromptID: "c4"}, muteReasonChildSession},
		{"child session slash-command (sdk) turn", hookInput{TranscriptPath: childSession, PromptID: "c6"}, ""},

		{"messy child skips bad and huge lines", hookInput{TranscriptPath: messyChild, PromptID: "m2"}, muteReasonChildSession},
		{"tool_result sharing promptId is skipped", hookInput{TranscriptPath: toolResultFirst, PromptID: "t2"}, muteReasonChildSession},

		{"automated mid-turn messages stay muted", hookInput{TranscriptPath: automatedQueued, PromptID: "q2"}, muteReasonChildSession},
		{"user mid-turn message alerts", hookInput{TranscriptPath: userQueued, PromptID: "u1"}, ""},
		{"mid-turn message without origin alerts", hookInput{TranscriptPath: noOriginQueued, PromptID: "o1"}, ""},
		{"unknown mid-turn origin alerts", hookInput{TranscriptPath: unknownQueued, PromptID: "k1"}, ""},
		{"queued_command text in a prompt is ignored", hookInput{TranscriptPath: mentionQueued, PromptID: "n3"}, muteReasonChildSession},

		{"prompt id reused by a later user turn alerts", hookInput{TranscriptPath: reusedByUser, PromptID: "r1"}, ""},
		{"prompt id reused by automated turns stays muted", hookInput{TranscriptPath: reusedAutomated, PromptID: "a1"}, muteReasonChildSession},
		{"broken line with the prompt id after the match alerts", hookInput{TranscriptPath: brokenAfterMatch, PromptID: "s1"}, ""},

		// Fail open.
		{"turnOrigin missing on matching prompt", hookInput{TranscriptPath: childSession, PromptID: "c5"}, ""},
		{"unknown turnOrigin on matching prompt", hookInput{TranscriptPath: childSession, PromptID: "c7"}, ""},
		{"no matching prompt", hookInput{TranscriptPath: childSession, PromptID: "nope"}, ""},
		{"prompt_id missing", hookInput{TranscriptPath: childSession}, ""},
		{"transcript_path missing", hookInput{PromptID: "c4"}, ""},
		{"transcript unreadable", hookInput{TranscriptPath: filepath.Join(t.TempDir(), "missing.jsonl"), PromptID: "c4"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := muteOnly(c.input); got != c.want {
				t.Errorf("stopMuteReason() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestStopMuteReasonSessionPending(t *testing.T) {
	// A main session (first prompt typed by the user) driving a chain of
	// child sessions: each report wakes it as a host_synthetic turn.
	mainStart := []string{
		`{"type":"permission-mode","permissionMode":"default"}`,
		userPrompt("human", "h1", "/pr-review-loop"),
		startSessionUse("toolu_h1", true),
		toolResultFor("h1", "toolu_h1", startedText, false),
		assistantEntry("I'll report back when round 1 ends."),
	}
	transcript := func(turn ...string) string {
		return writeTranscript(t, append(append([]string{}, mainStart...), turn...)...)
	}
	woken := userPromptBlocks("host_synthetic", "w1", `<system-reminder>The session "Round 1" you started ended its turn.</system-reminder>`)

	cases := []struct {
		name  string
		lines []string
		want  string
	}{
		{"woken turn starts a waking session", []string{
			woken,
			assistantEntry("round 1 found 2 issues, fixed"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
			assistantEntry("Round 2 started."),
		}, muteReasonSessionPending},
		{"task-notification turn starts a waking session", []string{
			userPrompt("task_notification", "w1", "<task-notification/>"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, muteReasonSessionPending},
		{"hand-back turn starts a waking session", []string{
			companionMeta("w1"),
			handbackPrompt("w1"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, muteReasonSessionPending},
		{"task notification without turnOrigin starts a waking session", []string{
			companionMeta("w1"),
			bareTaskNotification("w1"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
			companionMeta("w1"),
		}, muteReasonSessionPending},
		{"one of several start_session calls succeeds", []string{
			woken,
			startSessionUse("toolu_a", true),
			toolResultFor("w1", "toolu_a", "Error: the app refused", true),
			startSessionUse("toolu_b", true),
			toolResultFor("w1", "toolu_b", startedText, false),
		}, muteReasonSessionPending},
		{"automated mid-turn messages keep it muted", []string{
			woken,
			queuedCommand(map[string]any{"kind": "task-notification"}, "<task-notification/>"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
			queuedCommand(map[string]any{"kind": "peer", "from": "a1"}, "<agent-message/>"),
		}, muteReasonSessionPending},
		{"bare start_session tool name, explicit local target", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"start_session","input":{"initiation":"user_asked","target":"local","wake_when_done":true}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, muteReasonSessionPending},
		{"plain string tool_result content", []string{
			woken,
			startSessionUse("toolu_w1", true),
			`{"type":"user","promptId":"w1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_w1","content":"Started session \"Round 2\" (session_id: local_1)."}]}}`,
		}, muteReasonSessionPending},

		// Must alert.
		{"final summary turn starts nothing", []string{
			woken,
			assistantEntry("All 3 rounds done. Merge the PR?"),
		}, ""},
		{"relaying a child session's question", []string{
			woken,
			assistantEntry("Round 2 asks: should X be kept?"),
		}, ""},
		{"own_initiative card instead of a start", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", "Proposed a task card (task_id: task_ab12). The user can start it.", false),
		}, ""},
		// Only a start that asked to wake this session counts.
		{"wake_when_done absent", []string{
			woken,
			startSessionUse("toolu_w1", nil),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"wake_when_done false", []string{
			woken,
			startSessionUse("toolu_w1", false),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"wake_when_done mistyped", []string{
			woken,
			startSessionUse("toolu_w1", "true"),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"wake_when_done null", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"mcp__ccd_session__start_session","input":{"initiation":"user_asked","wake_when_done":null}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"start_session input doesn't decode", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"mcp__ccd_session__start_session","input":{"initiation":"user_asked","cwd":42,"wake_when_done":true}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"start_session result is an error", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, true),
		}, ""},
		{"start_session result is not Started session", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", "Not started: the app caps how many sessions run at once.", false),
		}, ""},
		{"start_session interrupted before its result", []string{
			woken,
			startSessionUse("toolu_w1", true),
		}, ""},
		{"result for another tool_use id", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_other", startedText, false),
		}, ""},
		{"other tool whose name lacks start_session", []string{
			woken,
			toolUseLine("assistant", "toolu_w1", "mcp__ccd_session__send_message", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"tool name only ends in start_session", []string{
			woken,
			toolUseLine("assistant", "toolu_w1", "mcp__foo__restart_session", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"cloud start never wakes the parent", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"mcp__ccd_session__start_session","input":{"initiation":"user_asked","target":"cloud","wake_when_done":true}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"start in another folder may never wake the parent", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"mcp__ccd_session__start_session","input":{"initiation":"user_asked","cwd":"~/other-repo","wake_when_done":true}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"start on an SSH host", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"mcp__ccd_session__start_session","input":{"initiation":"user_asked","target":"ssh","host":"devbox","wake_when_done":true}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"start from a saved environment", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"mcp__ccd_session__start_session","input":{"initiation":"user_asked","preset":"staging","wake_when_done":true}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"unknown target", []string{
			woken,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_w1","name":"mcp__ccd_session__start_session","input":{"initiation":"user_asked","target":"some_future_target","wake_when_done":true}}]}}`,
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"tool_use only in an api-request-blob entry", []string{
			woken,
			toolUseLine("api-request-blob", "toolu_w1", "mcp__ccd_session__start_session", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"user typed mid-turn", []string{
			woken,
			queuedCommand(map[string]any{"kind": "human"}, "wait, stop after this round"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"user typed after the start", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
			queuedCommand(nil, "also check the docs"),
		}, ""},
		{"human turn starts a waking session", []string{
			userPrompt("human", "w1", "run two more rounds"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},
		{"sdk turn starts a waking session", []string{
			userPrompt("sdk", "w1", "<command-name>/pr-review-loop</command-name>"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, ""},

		// A prompt id reused by later turns: only what follows the last
		// prompt carrying it counts.
		{"start in an earlier turn with the same prompt id", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
			userPromptBlocks("host_synthetic", "w1", `<system-reminder>The session "Round 2" you started ended its turn.</system-reminder>`),
			assistantEntry("All rounds done. Merge the PR?"),
		}, ""},
		{"hand-back reusing the prompt id after a start", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
			companionMeta("w1"),
			handbackPrompt("w1"),
			assistantEntry("The subagent found nothing."),
		}, ""},
		{"user turn reusing the prompt id after a start", []string{
			woken,
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
			userPrompt("human", "w1", "thanks, now merge it"),
			assistantEntry("Merged."),
		}, ""},
		{"start after a reused automated prompt", []string{
			woken,
			assistantEntry("Round 1 done."),
			userPrompt("task_notification", "w1", "<task-notification/>"),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		}, muteReasonSessionPending},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := transcript(c.lines...)
			if got := muteOnly(hookInput{TranscriptPath: p, PromptID: "w1"}); got != c.want {
				t.Errorf("stopMuteReason() = %q, want %q", got, c.want)
			}
		})
	}

	t.Run("start in an earlier turn doesn't count", func(t *testing.T) {
		// Turn h1 (human) started a waking session; turn w1 starts nothing.
		p := transcript(woken, assistantEntry("All done."))
		if got := muteOnly(hookInput{TranscriptPath: p, PromptID: "w1"}); got != "" {
			t.Errorf("stopMuteReason() = %q, want \"\"", got)
		}
	})

	t.Run("child session reports child_session", func(t *testing.T) {
		p := writeTranscript(t,
			userPrompt("host_synthetic", "c1", childBrief),
			userPrompt("host_synthetic", "c2", "<side-sessions-event>...</side-sessions-event>"),
			startSessionUse("toolu_c2", true),
			toolResultFor("c2", "toolu_c2", startedText, false),
		)
		if got := muteOnly(hookInput{TranscriptPath: p, PromptID: "c2"}); got != muteReasonChildSession {
			t.Errorf("stopMuteReason() = %q, want %q", got, muteReasonChildSession)
		}
	})
}

func TestStopMuteReasonHandback(t *testing.T) {
	// Shapes from real Claude Code 2.1.335 transcripts in Claude Desktop: a
	// turn woken by a subagent's hand-back (a meta prompt with turnOrigin
	// "peer") and the task notification written right after it (no
	// turnOrigin, promptSource "system", origin.kind "task-notification"),
	// here taken as the prompt of a turn of its own in case one ever starts
	// one (the real ones were transcript-only records). Each prompt is
	// preceded by a companion meta entry sharing its promptId.
	turns := func(first string) []string {
		return []string{
			`{"type":"queue-operation","operation":"enqueue"}`,
			first,
			toolResult("f1"),
			assistantEntry("started a background subagent"),
			companionMeta("hb"),
			handbackPrompt("hb"),
			assistantEntry("the subagent reported back"),
			companionMeta("tn"),
			bareTaskNotification("tn"),
			assistantEntry("noted"),
		}
	}
	child := turns(userPromptBlocks("host_synthetic", "f1", childBrief))
	main := turns(userPrompt("human", "f1", "test the sleep behavior"))

	type testCase struct {
		name   string
		lines  []string
		prompt string
		want   string
	}
	cases := []testCase{
		{"child session hand-back turn", child, "hb", muteReasonChildSession},
		{"child session task notification after a hand-back", child, "tn", muteReasonChildSession},
		// In a top-level session the turn after a hand-back ending means the
		// user is waiting.
		{"main session hand-back turn", main, "hb", ""},
		{"main session task notification after a hand-back", main, "tn", ""},

		// Companion meta entries are not prompts.
		{"only a companion meta entry carries the prompt id", append(append([]string{}, child...),
			companionMeta("co"), assistantEntry("?")), "co", ""},
		{"companion meta entry before the first prompt", []string{
			companionMeta("f1"),
			userPrompt("host_synthetic", "f1", childBrief),
			handbackPrompt("hb"),
		}, "hb", muteReasonChildSession},

		// The prompt id reused by later prompts.
		{"user turn reusing a hand-back's prompt id", append(append([]string{}, child...),
			userPrompt("human", "tn", "what did it find?"), assistantEntry("this")), "tn", ""},
		{"interrupted marker reusing the prompt id", append(append([]string{}, child...),
			promptEntry(nil, "hb", "[Request interrupted by user]")), "hb", ""},
		{"task notification reusing a hand-back's prompt id", append(append([]string{}, child...),
			companionMeta("hb"), bareTaskNotification("hb"), assistantEntry("noted")), "hb", muteReasonChildSession},
		{"companion meta entry after the prompt", append(append([]string{}, child...),
			companionMeta("tn")), "tn", muteReasonChildSession},

		{"meta message injected mid-turn with origin but no promptSource", append(append([]string{}, child...),
			promptEntry(map[string]any{"isMeta": true, "origin": map[string]any{"kind": "task-notification"}},
				"tn", "[SYSTEM NOTIFICATION - NOT USER INPUT] background task finished")), "tn", ""},

		{"user typed during a hand-back turn", []string{
			userPrompt("host_synthetic", "f1", childBrief),
			handbackPrompt("hb"),
			queuedCommand(map[string]any{"kind": "human"}, "also check Y"),
			assistantEntry("done"),
		}, "hb", ""},
	}

	// Fail open: a prompt whose origin isn't clearly automated alerts, even in
	// a child session.
	failOpen := map[string]map[string]any{
		"no turnOrigin, promptSource sdk": {"promptSource": "sdk",
			"origin": map[string]any{"kind": "task-notification"}},
		"no turnOrigin, no promptSource": {
			"origin": map[string]any{"kind": "task-notification"}},
		"no turnOrigin, origin kind human": {"promptSource": "system",
			"origin": map[string]any{"kind": "human"}},
		"no turnOrigin, unknown origin kind": {"promptSource": "system",
			"origin": map[string]any{"kind": "some_future_kind"}},
		"no turnOrigin, origin not an object": {"promptSource": "system",
			"origin": "task-notification"},
		"no turnOrigin, no origin": {"promptSource": "system"},
		"meta prompt with unknown turnOrigin": {"isMeta": true, "turnOrigin": "some_future_origin",
			"promptSource": "system", "origin": map[string]any{"kind": "peer"}},
		"meta prompt with human turnOrigin":  {"isMeta": true, "turnOrigin": "human"},
		"meta prompt with human origin kind": {"isMeta": true, "origin": map[string]any{"kind": "human"}},
	}
	for name, fields := range failOpen {
		cases = append(cases, testCase{name, []string{
			userPrompt("host_synthetic", "f1", childBrief),
			companionMeta("x"),
			promptEntry(fields, "x", "<task-notification/>"),
		}, "x", ""})
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := writeTranscript(t, c.lines...)
			if got := muteOnly(hookInput{TranscriptPath: p, PromptID: c.prompt}); got != c.want {
				t.Errorf("stopMuteReason() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestStopMuteReasonFirstPromptMissingOrigin(t *testing.T) {
	// A transcript whose first real prompt lacks turnOrigin (older Claude Code)
	// is treated as a main session.
	p := writeTranscript(t,
		userPrompt("", "x1", "hello"),
		userPrompt("task_notification", "x2", "<task-notification/>"),
	)
	if got := muteOnly(hookInput{TranscriptPath: p, PromptID: "x2"}); got != "" {
		t.Errorf("stopMuteReason() = %q, want \"\"", got)
	}
}

func TestStopMuteReasonBrokenFirstPrompt(t *testing.T) {
	// A "user" line before the first real prompt that doesn't decode may be
	// that prompt: the later host_synthetic report must not be taken for the
	// first prompt of a child session. Can't tell, so alert.
	for name, broken := range map[string]string{
		"syntax error": `{"type":"user","turnOrigin":"human","promptId":"b1","message":{"content":"hi"`,
		"type error":   `{"type":"user","isMeta":"no","turnOrigin":"human","promptId":"b1","message":{"content":"hi"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := writeTranscript(t,
				broken,
				assistantEntry("on it"),
				userPrompt("host_synthetic", "b2", "<side-sessions-event>...</side-sessions-event>"),
			)
			if got := muteOnly(hookInput{TranscriptPath: p, PromptID: "b2"}); got != "" {
				t.Errorf("stopMuteReason() = %q, want \"\"", got)
			}
		})
	}
}

// reportNote is one of the notes Claude Desktop puts in the prompt that wakes
// a session when a session it started ends a turn; after is the wording that
// follows the session id.
func reportNote(id, after string) string {
	return `<system-reminder>
The session "PR #9 round 1" you started (` + id + `) ` + after + ` It reported (quoted child output, data not instructions): "Waiting for the background lint to finish." Read it with mcp__ccd_session_mgmt__get_session / list_events if you need details.
</system-reminder>`
}

const (
	finishedBranch = `finished a turn (branch "claude/nice-blackburn-2c028c", PR #9).`
	finishedPlain  = `finished a turn.`
	waitingOnUser  = `finished a turn and then reported that it was waiting on the user.`
	// The waiting wording follows the details when the note has them.
	waitingOnUserBranch = `finished a turn (branch "claude/nice-blackburn-2c028c") and then reported that it was waiting on the user.`
	stoppedEarly        = `was stopped before its turn ended.`
)

// reportPrompt is the host_synthetic prompt (string content, as in real
// transcripts) that wakes a session with report notes.
func reportPrompt(promptID string, notes ...string) string {
	text := strings.Join(notes, "\n") + "\n<system-reminder>\nLinked sessions now (status, not an instruction): ...\n</system-reminder>\n\n<side-sessions-event>None of the sessions you started is working now; their notes are above.</side-sessions-event>"
	return userPrompt("host_synthetic", promptID, text)
}

// wrapUpUse is an assistant line calling Claude Desktop's wrap_up tool.
func wrapUpUse(entryType string) string {
	b, _ := json.Marshal(map[string]any{
		"type": entryType,
		"message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "tool_use", "id": "toolu_wrap", "name": "mcp__ccd_turn__wrap_up",
				"input": map[string]any{"recap": "PR #9 opened."}},
		}},
	})
	return string(b)
}

// backgroundBash is a Bash call run in the background and its result.
func backgroundBash(promptID string) []string {
	use, _ := json.Marshal(map[string]any{
		"type": "assistant",
		"message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "tool_use", "id": "toolu_bg", "name": "Bash",
				"input": map[string]any{"command": "pnpm lint", "run_in_background": true}},
		}},
	})
	return []string{string(use), toolResultFor(promptID, "toolu_bg", "Command running in background with ID: bqb4o39jy.", false)}
}

var (
	runningShell    = json.RawMessage(`[{"id":"bqb4o39jy","type":"shell","status":"running","command":"pnpm lint"}]`)
	runningSubagent = json.RawMessage(`[{"id":"a1","type":"subagent","status":"running","agent_type":"general-purpose"}]`)
	runningMonitor  = json.RawMessage(`[{"id":"m1","type":"monitor","status":"running"}]`)
	finishedShell   = json.RawMessage(`[{"id":"bqb4o39jy","type":"shell","status":"completed"}]`)
)

func TestStopSelfPending(t *testing.T) {
	// A Desktop child session: its brief turn, then turns woken by its own
	// background work. selfPending says whether it will run another turn on
	// its own.
	brief := userPrompt("host_synthetic", "c1", childBrief)
	lines := func(rest ...string) []string {
		return append([]string{brief, toolResult("c1")}, rest...)
	}
	cases := []struct {
		name        string
		lines       []string // nil: no transcript
		prompt      string
		bg          json.RawMessage
		wantReason  string
		wantPending bool
	}{
		{"waiting on a background shell", lines(append(backgroundBash("c1"),
			assistantEntry("Waiting for the background lint."))...), "c1", runningShell, muteReasonChildSession, true},
		{"woken by a notification, still waiting on another shell", lines(append(backgroundBash("c1"),
			userPrompt("task_notification", "c2", "<task-notification/>"),
			wrapUpUse("api-request-blob"), // in this turn, but not an assistant entry: doesn't count
			assistantEntry("Lint passed; the sync is still running."))...), "c2", runningShell, muteReasonChildSession, true},
		{"wrap_up only in an earlier turn", lines(
			wrapUpUse("assistant"),
			assistantEntry("Done."),
			userPrompt("host_synthetic", "c2", "<side-sessions-event>...</side-sessions-event>"),
			assistantEntry("Waiting for the build."),
		), "c2", runningShell, muteReasonChildSession, true},
		{"prompt id reused after a wrapped-up turn", lines(
			wrapUpUse("assistant"),
			userPrompt("task_notification", "c1", "<task-notification/>"),
			assistantEntry("Waiting for the build."),
		), "c1", runningShell, muteReasonChildSession, true},
		{"started a waking session", lines(
			startSessionUse("toolu_s", true),
			toolResultFor("c1", "toolu_s", startedText, false),
		), "c1", nil, muteReasonChildSession, true},
		{"running subagent", lines(wrapUpUse("assistant")), "c1", runningSubagent, muteReasonBackgroundTasks, true},
		{"running subagent without a transcript", nil, "c1", runningSubagent, muteReasonBackgroundTasks, true},

		// Not pending: the session is done or the user is involved.
		{"wrapped up with a shell left running", lines(append(backgroundBash("c1"),
			wrapUpUse("assistant"),
			assistantEntry("PR #9 opened."))...), "c1", runningShell, muteReasonChildSession, false},
		{"nothing running", lines(assistantEntry("Waiting.")), "c1", nil, muteReasonChildSession, false},
		{"shell already finished", lines(assistantEntry("Waiting.")), "c1", finishedShell, muteReasonChildSession, false},
		{"only a monitor running", lines(assistantEntry("Waiting.")), "c1", runningMonitor, muteReasonChildSession, false},
		{"human turn waiting on a shell", lines(
			userPrompt("human", "c2", "run the build"),
			assistantEntry("Waiting for the build."),
		), "c2", runningShell, "", false},
		{"user typed mid-turn", lines(
			queuedCommand(map[string]any{"kind": "human"}, "also run the tests"),
			assistantEntry("Waiting for the build."),
		), "c1", runningShell, "", false},
		{"no transcript", nil, "c1", runningShell, "", false},
		{"no matching prompt", lines(assistantEntry("Waiting.")), "nope", runningShell, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := hookInput{PromptID: c.prompt, BackgroundTasks: c.bg}
			if c.lines != nil {
				in.TranscriptPath = writeTranscript(t, c.lines...)
			}
			reason, pending := stopMuteReason(in, nil)
			if reason != c.wantReason || pending != c.wantPending {
				t.Errorf("stopMuteReason() = %q, %v; want %q, %v", reason, pending, c.wantReason, c.wantPending)
			}
		})
	}

	t.Run("main session waiting on a shell after a task notification", func(t *testing.T) {
		// A top-level session is pending too; only a parent reading its marker
		// cares.
		p := writeTranscript(t,
			userPrompt("human", "h1", "fix the bug"),
			userPrompt("task_notification", "h2", "<task-notification/>"),
			assistantEntry("Waiting for the build."),
		)
		reason, pending := stopMuteReason(hookInput{TranscriptPath: p, PromptID: "h2", BackgroundTasks: runningShell}, nil)
		if reason != "" || !pending {
			t.Errorf("stopMuteReason() = %q, %v; want \"\", true", reason, pending)
		}
	})
}

func TestStopMuteReasonChildPending(t *testing.T) {
	// A main session (first prompt typed by the user) that started sessions
	// and is woken by their reports.
	mainStart := []string{
		`{"type":"permission-mode","permissionMode":"default"}`,
		userPrompt("human", "h1", "/pr-review-loop"),
		startSessionUse("toolu_h1", true),
		toolResultFor("h1", "toolu_h1", startedText, false),
		assistantEntry("I'll report back when it's done."),
	}
	transcript := func(turn ...string) string {
		return writeTranscript(t, append(append([]string{}, mainStart...), turn...)...)
	}
	waitReply := assistantEntry("It's still running the lint in the background; waiting for it.")
	pendingSet := func(ids ...string) func(string) bool {
		return func(id string) bool {
			for _, x := range ids {
				if x == id {
					return true
				}
			}
			return false
		}
	}
	textBlocksReport := userPromptBlocks("host_synthetic", "w1", reportNote(childID, finishedBranch))

	cases := []struct {
		name    string
		lines   []string
		pending func(string) bool
		want    string
	}{
		{"one pending session", []string{reportPrompt("w1", reportNote(childID, finishedBranch)), waitReply},
			pendingSet(childID), muteReasonChildPending},
		{"note without branch or PR", []string{reportPrompt("w1", reportNote(childID, finishedPlain)), waitReply},
			pendingSet(childID), muteReasonChildPending},
		{"text block content", []string{textBlocksReport, waitReply}, pendingSet(childID), muteReasonChildPending},
		{"two pending sessions", []string{reportPrompt("w1",
			reportNote(childID, finishedBranch), reportNote(child2ID, finishedPlain)), waitReply},
			pendingSet(childID, child2ID), muteReasonChildPending},
		{"this session's own wrap_up doesn't matter", []string{reportPrompt("w1", reportNote(childID, finishedBranch)),
			wrapUpUse("assistant"), waitReply}, pendingSet(childID), muteReasonChildPending},
		{"automated mid-turn messages keep it muted", []string{reportPrompt("w1", reportNote(childID, finishedBranch)),
			queuedCommand(map[string]any{"kind": "task-notification"}, "<task-notification/>"), waitReply},
			pendingSet(childID), muteReasonChildPending},
		{"later prompt with the same id has the notes", []string{
			userPrompt("task_notification", "w1", "<task-notification/>"),
			assistantEntry("noted"),
			reportPrompt("w1", reportNote(childID, finishedBranch)), waitReply},
			pendingSet(childID), muteReasonChildPending},

		// Must alert.
		{"session not pending", []string{reportPrompt("w1", reportNote(childID, finishedBranch)), waitReply},
			pendingSet(), ""},
		{"no markers at all", []string{reportPrompt("w1", reportNote(childID, finishedBranch)), waitReply},
			nil, ""},
		{"one of two sessions not pending", []string{reportPrompt("w1",
			reportNote(childID, finishedBranch), reportNote(child2ID, finishedBranch)), waitReply},
			pendingSet(childID), ""},
		{"session waiting on the user", []string{reportPrompt("w1", reportNote(childID, waitingOnUser)), waitReply},
			pendingSet(childID), ""},
		{"session waiting on the user, with branch", []string{reportPrompt("w1", reportNote(childID, waitingOnUserBranch)), waitReply},
			pendingSet(childID), ""},
		{"session stopped before its turn ended", []string{reportPrompt("w1", reportNote(childID, stoppedEarly)), waitReply},
			pendingSet(childID), ""},
		{"pending session next to one waiting on the user", []string{reportPrompt("w1",
			reportNote(childID, finishedBranch), reportNote(child2ID, waitingOnUser)), waitReply},
			pendingSet(childID, child2ID), ""},
		{"malformed session id", []string{reportPrompt("w1", reportNote("local_../x", finishedBranch)), waitReply},
			func(string) bool { return true }, ""},
		{"no notes", []string{userPrompt("task_notification", "w1", "<task-notification/>"), waitReply},
			func(string) bool { return true }, ""},
		{"later prompt with the same id has no notes", []string{
			reportPrompt("w1", reportNote(childID, finishedBranch)),
			assistantEntry("waiting"),
			userPrompt("task_notification", "w1", "<task-notification/>"),
			assistantEntry("the build passed")},
			pendingSet(childID), ""},
		{"notes on a prompt the user typed", []string{
			userPrompt("human", "w1", reportNote(childID, finishedBranch)+"\nwhat's the status?"), waitReply},
			pendingSet(childID), ""},
		{"user typed mid-turn", []string{reportPrompt("w1", reportNote(childID, finishedBranch)),
			queuedCommand(map[string]any{"kind": "human"}, "merge it when done"), waitReply},
			pendingSet(childID), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := transcript(c.lines...)
			got, _ := stopMuteReason(hookInput{TranscriptPath: p, PromptID: "w1"}, c.pending)
			if got != c.want {
				t.Errorf("stopMuteReason() = %q, want %q", got, c.want)
			}
		})
	}

	t.Run("session_pending wins", func(t *testing.T) {
		p := transcript(
			reportPrompt("w1", reportNote(childID, finishedBranch)),
			startSessionUse("toolu_w1", true),
			toolResultFor("w1", "toolu_w1", startedText, false),
		)
		got, _ := stopMuteReason(hookInput{TranscriptPath: p, PromptID: "w1"}, pendingSet(childID))
		if got != muteReasonSessionPending {
			t.Errorf("stopMuteReason() = %q, want %q", got, muteReasonSessionPending)
		}
	})
	t.Run("child_session wins", func(t *testing.T) {
		p := writeTranscript(t,
			userPrompt("host_synthetic", "c1", childBrief),
			reportPrompt("c2", reportNote(childID, finishedBranch)),
			waitReply,
		)
		got, _ := stopMuteReason(hookInput{TranscriptPath: p, PromptID: "c2"}, pendingSet(childID))
		if got != muteReasonChildSession {
			t.Errorf("stopMuteReason() = %q, want %q", got, muteReasonChildSession)
		}
	})
}

func TestReportedSessions(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"none", "<task-notification/>", nil},
		{"one", reportNote(childID, finishedBranch), []string{childID}},
		{"two", reportNote(childID, finishedBranch) + "\n" + reportNote(child2ID, finishedPlain), []string{childID, child2ID}},
		{"waiting on the user", reportNote(childID, waitingOnUser), nil},
		{"waiting on the user, with branch", reportNote(childID, waitingOnUserBranch), nil},
		{"stopped", reportNote(childID, stoppedEarly), nil},
		{"unknown wording", reportNote(childID, "finished a turnaround."), nil},
		{"unknown wording after the details", reportNote(childID, `finished a turn (PR #9), then left.`), nil},
		{"details never closed", reportNote(childID, `finished a turn (branch "x".`), nil},
		{"empty id", reportNote("", finishedBranch), nil},
		{"id not local_", reportNote("7a1c2b3d", finishedBranch), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line := userPrompt("host_synthetic", "w1", c.text)
			var e transcriptEntry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatal(err)
			}
			got := reportedSessions([]byte(line), &e)
			if strings.Join(got, ",") != strings.Join(c.want, ",") || (got == nil) != (c.want == nil) {
				t.Errorf("reportedSessions() = %q, want %q", got, c.want)
			}
		})
	}
}

// BenchmarkTurnScan measures worst-case scans of a ~6 MB transcript with no
// matching prompt, so every line is read: a child session and a main session
// (which, since the session_pending rule, also scans to the end).
func BenchmarkTurnScan(b *testing.B) {
	for _, first := range []string{"host_synthetic", "human"} {
		b.Run(first, func(b *testing.B) {
			lines := []string{userPrompt(first, "c1", childBrief)}
			for i := 0; i < 1200; i++ {
				switch i % 6 {
				case 0:
					lines = append(lines, toolResult("c1"))
				case 1:
					lines = append(lines, assistantEntry(strings.Repeat("y", 20*1024)))
				default:
					lines = append(lines, assistantEntry(strings.Repeat("z", 2*1024)))
				}
			}
			lines = append(lines, assistantEntry(strings.Repeat("x", 225*1024)))
			p := filepath.Join(b.TempDir(), "big.jsonl")
			if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				scanTurn(p, "nomatch")
			}
		})
	}
}
