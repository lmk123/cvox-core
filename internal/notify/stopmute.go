package notify

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
)

// Built-in mute rules for the Stop path. A Stop event only deserves an alert
// when the session is really waiting on the user. Four cases are muted:
//
//  1. background_tasks has a running background subagent: the session merely
//     paused and will be woken automatically when the subagent finishes. The
//     official hook docs describe background_tasks as exactly this
//     distinction. Background shells don't count: a dev server or a watcher
//     started in the background stays "running" for the rest of the session,
//     so muting on them would silence every later Stop.
//  2. The session is a Claude Desktop child session (started by another
//     session) and the turn that just ended was not started by the user. The
//     Stop payload of a Desktop child session carries no marker at all, so the
//     transcript is the only source: the first real user prompt of a child
//     session has `"turnOrigin":"host_synthetic"`, and the turn's own origin is
//     found by matching the Stop payload's prompt_id against the entries'
//     promptId. Claude Desktop can reuse a prompt id for later turns, so
//     every real prompt carrying it counts. Only turns from a known automated
//     origin are muted: host_synthetic, task_notification and peer (a
//     subagent's hand-back, whose prompt is a meta entry; see isUserPrompt).
//     A prompt without turnOrigin counts as automated only when it has
//     promptSource "system" and a known automated origin.kind (the shape of
//     the task notification written after a hand-back; see automatedOrigin).
//     "human", "sdk" (slash commands typed in Claude Desktop) and any unknown
//     origin alert, and so does a prompt id shared with any such prompt. A
//     turn that took in a message the user may have typed mid-turn (a
//     queued_command attachment not from a known automated source) alerts too.
//  3. In any session, a turn from a known automated origin (with no user
//     message mid-turn, as in 2) that successfully started a local Claude
//     Desktop session in this project with wake_when_done: the new session will
//     wake this one when its turn ends, so the user isn't needed yet. The
//     start_session tool's description says the app wakes the parent whether
//     or not wake_when_done is set, but every start seen in real transcripts
//     set it, so a start without it isn't known to wake anyone and alerts.
//     This is a parent session driving a chain of child sessions (e.g. one
//     review round after another): each report wakes it, it starts the next
//     round and stops. The turn that only summarizes, relays a question or
//     proposes a session card started no waking session, so it alerts.
//  4. In any session, a turn from a known automated origin (with no user
//     message mid-turn, as in 2) woken by Claude Desktop's reports of sessions
//     it started, where every reported session will run another turn on its
//     own: it stopped with background work still running (see pending.go).
//     The app reports a session that finished a turn even when that session
//     only stopped to wait for a background command, and the woken session
//     then just says "it's still running, waiting for it" and stops. When the
//     reported session's background work ends it runs another turn, and the
//     app wakes this session again after it. Each Stop records whether this
//     session is pending in that sense (selfPending in stopMuteReason):
//     a running background subagent; or, in a turn from a known automated
//     origin, a waking session started as in 3, or a running background
//     shell while the turn did not call the wrap_up tool. A running shell
//     alone isn't enough, since a dev server may run forever (see rule 1).
//     Claude Desktop's wrap_up closes a turn whose work is done: in real
//     child-session transcripts no automated turn that later woke on its own
//     background work had called it, while nearly every turn that ended a
//     session's work had. A note with other wording (the session is waiting
//     on the user, or was stopped) or a session without a fresh marker alerts.
//
// turnOrigin is an undocumented internal field, so every rule fails open: an
// unreadable transcript, a missing field, broken JSON or no matching entry all
// mean "alert as usual". Better an extra sound than a missed one.
//
// Not verified: whether a running Desktop local child session shows up in the
// parent's background_tasks.
//
// Known gap in rule 3: Claude Desktop stops auto-waking a session after many
// session reports in a row with no user message; the report then waits for the
// user's next turn. If that happens right after a muted session_pending Stop
// (and the child's own Stop was muted as child_session), nothing alerts. The
// cap's value is not visible in the transcript, so cvox-core can't account for it.
//
// Known gap in rule 2: the app doesn't wake the parent for a child session
// started in a folder never opened in Claude Desktop, on an SSH host or from a
// saved environment (rule 3 alerts for those starts, see
// wakingStartSessionIDs), nor for one the user started themself, such as by
// clicking a session card the parent proposed. Rule 2 still mutes that
// child's automated turns, so nothing alerts when it finishes. A child's
// transcript doesn't say how it was started, so cvox-core can't tell.
//
// Known gap in rule 4: a reported session that stopped without calling wrap_up
// while a shell that never ends (a dev server) was running, and that won't run
// another turn on its own, still counts as pending, so nothing alerts. Rule
// 3's gap (the cap on automatic wakes) applies to rule 4 as well.

const (
	muteReasonBackgroundTasks = "background_tasks"
	muteReasonChildSession    = "child_session"
	muteReasonSessionPending  = "session_pending"
	muteReasonChildPending    = "child_pending"
)

// stopMuteReason returns why a Stop event should be muted ("" to alert), and
// whether this session will run another turn on its own (selfPending, the
// marker rule 4 reads; see pending.go). isPending reports whether a session
// reported in this turn's prompt has a fresh marker; nil means none has.
func stopMuteReason(input hookInput, isPending func(id string) bool) (reason string, selfPending bool) {
	bg := runningBackgroundTasks(input.BackgroundTasks)
	if bg.subagent {
		return muteReasonBackgroundTasks, true
	}
	if input.TranscriptPath == "" || input.PromptID == "" {
		return "", false
	}
	s := scanTurn(input.TranscriptPath, input.PromptID)
	if !s.automatedTurn {
		return "", false
	}
	selfPending = s.startedWakingSession || (bg.shell && !s.wrappedUp)
	switch {
	case s.childSession:
		return muteReasonChildSession, selfPending
	case s.startedWakingSession:
		return muteReasonSessionPending, selfPending
	case allPending(s.reported, isPending):
		return muteReasonChildPending, selfPending
	}
	return "", selfPending
}

// allPending reports whether ids is not empty and every session in it is
// pending.
func allPending(ids []string, isPending func(string) bool) bool {
	if len(ids) == 0 || isPending == nil {
		return false
	}
	for _, id := range ids {
		if !isPending(id) {
			return false
		}
	}
	return true
}

// backgroundTasks is what Stop's background_tasks says is still running.
type backgroundTasks struct {
	// subagent: a background subagent, which always finishes and wakes the
	// session.
	subagent bool
	// shell: a background shell, which may finish and wake the session (a
	// lint or build run) or run forever (a dev server or watcher).
	shell bool
}

// runningBackgroundTasks reads the raw background_tasks value: an array of
// entries with type and status. Only "running" subagents and shells count;
// unknown types fail open. It is decoded here, separately from the rest of the
// payload, so an unexpected shape only disables the rules that read it instead
// of failing the whole hook input decode.
func runningBackgroundTasks(raw json.RawMessage) backgroundTasks {
	var bg backgroundTasks
	if len(raw) == 0 {
		return bg
	}
	var tasks []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &tasks); err != nil {
		return bg
	}
	for _, t := range tasks {
		if t.Status != "running" {
			continue
		}
		switch t.Type {
		case "subagent":
			bg.subagent = true
		case "shell":
			bg.shell = true
		}
	}
	return bg
}

// transcriptEntry is the subset of a transcript JSONL line scanTurn needs to
// find user prompts and their origin. message.content stays raw so big prompts
// aren't fully decoded, and so does origin, so an odd shape there only
// disables the checks that read it instead of failing the whole line.
type transcriptEntry struct {
	Type         string          `json:"type"`
	IsMeta       bool            `json:"isMeta"`
	TurnOrigin   string          `json:"turnOrigin"`
	PromptSource string          `json:"promptSource"`
	Origin       json.RawMessage `json:"origin"`
	PromptID     string          `json:"promptId"`
	Message      struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// originKind returns origin.kind, or "" when it is missing or doesn't decode.
func (e *transcriptEntry) originKind() string {
	var o struct {
		Kind string `json:"kind"`
	}
	if len(e.Origin) == 0 || json.Unmarshal(e.Origin, &o) != nil {
		return ""
	}
	return o.Kind
}

// isUserPrompt reports whether the entry is a real user prompt, the entry that
// starts a turn: a "user" entry that is not a tool_result carrier and either
// is not a meta entry or is a meta entry that carries the turn's origin
// (turnOrigin or origin.kind). A subagent hand-back starts its turn with such a
// meta entry (turnOrigin "peer", origin.kind "peer"). The other meta entries
// carry the turn's promptId too (system-reminders the app adds alongside the
// prompt), but in real transcripts none of them has turnOrigin or origin;
// they are marked turnCompanion instead. Subagent transcripts also hold meta
// messages injected mid-turn with origin.kind (coordinator, task-notification)
// but no turnOrigin or promptSource. Taking such an entry for a prompt only
// ever makes the Stop alert (automatedOrigin rejects it), so it is left that
// way on purpose: better an extra sound than a missed one.
func (e *transcriptEntry) isUserPrompt() bool {
	if e.Type != "user" {
		return false
	}
	if e.IsMeta && e.TurnOrigin == "" && e.originKind() == "" {
		return false
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	// String content (or anything that isn't an array of blocks) is a prompt.
	if err := json.Unmarshal(e.Message.Content, &blocks); err != nil {
		return true
	}
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return false
		}
	}
	return true
}

var userTypeMarker = []byte(`"user"`)

// toolUseIDMarker is in every tool_result line, which is never a prompt.
var toolUseIDMarker = []byte(`"tool_use_id"`)

// automatedTurnOrigins are the turnOrigin values of turns the user didn't start:
// a host-injected event (a child session's brief, a side-session report), a
// background task's notification and a message from a peer (a subagent's
// hand-back, which starts its turn with a meta entry). Anything else, including
// "sdk" (a slash command typed in Claude Desktop) and values not seen yet,
// alerts.
var automatedTurnOrigins = map[string]bool{
	"host_synthetic":    true,
	"task_notification": true,
	"peer":              true,
}

// automatedOriginKinds are the origin.kind values of messages the user didn't
// send: a background task's notification and a peer's message (such as a
// subagent's hand-back). They decide both a queued_command attachment injected
// into a running turn and a prompt that lacks turnOrigin (automatedOrigin). A
// message the user types while the turn runs lands as a queued_command too,
// with origin kind "human"; it means the user is waiting on this turn. A
// missing origin or a kind not listed here is taken for one as well.
var automatedOriginKinds = map[string]bool{
	"task-notification": true,
	"peer":              true,
}

// automatedOrigin reports whether a prompt (isUserPrompt) comes from a known
// automated source. turnOrigin decides when present. Without it, the prompt
// counts as automated only when promptSource is "system" and origin.kind is a
// known automated kind: Claude Code 2.1.335 wrote the task notification that
// follows a subagent hand-back without turnOrigin but with both of those,
// while prompts the user types have promptSource "sdk" and origin.kind
// "human". Every such entry seen so far was a transcript-only record
// (queueTranscriptOnly) that started no turn of its own (its text reached the
// model with the next prompt), so no Stop has matched one yet; this covers the
// case where one does start a turn. Anything else (such as "[Request
// interrupted by user]", which has none of the three) alerts.
func (e *transcriptEntry) automatedOrigin() bool {
	if e.TurnOrigin != "" {
		return automatedTurnOrigins[e.TurnOrigin]
	}
	return e.PromptSource == "system" && automatedOriginKinds[e.originKind()]
}

var queuedCommandMarker = []byte(`"queued_command"`)

// isUserQueuedMessage reports whether the line is a queued_command attachment
// that a known automated source did not send, i.e. one that may have come from
// the user. A line that doesn't decode as one is not.
func isUserQueuedMessage(line []byte) bool {
	var e struct {
		Type       string `json:"type"`
		Attachment struct {
			Type   string          `json:"type"`
			Origin json.RawMessage `json:"origin"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "attachment" ||
		e.Attachment.Type != "queued_command" {
		return false
	}
	var origin struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(e.Attachment.Origin, &origin) // missing or odd origin: unknown kind
	return !automatedOriginKinds[origin.Kind]
}

var startSessionMarker = []byte("start_session")

// startedSessionPrefix opens the result text of a start_session call that
// actually started a session. A refused call, or a proposal card the user has
// yet to start, reads differently.
const startedSessionPrefix = "Started session"

// isStartSessionTool reports whether a tool name is the start_session tool,
// bare or under an MCP server prefix (mcp__<server>__start_session). A name
// that merely ends in the same letters, such as restart_session, is not.
func isStartSessionTool(name string) bool {
	return name == "start_session" || strings.HasSuffix(name, "__start_session")
}

// wakingStartSessionIDs returns the tool_use ids of the start_session calls in
// an assistant line that asked to be woken when the new session's turn ends
// (input.wake_when_done == true; absent or not a boolean true fails open, see
// rule 3). Only "assistant" entries count: other entry types (such as
// api-request-blob) repeat tool_use blocks. Only a plain local start in this
// project counts: target absent or "local", and no cwd, host or preset. A
// cloud session never wakes the one that started it, and the app doesn't wake
// it either for a session whose folder was never opened in Claude Desktop,
// which a start in another folder, on an SSH host or from a saved environment
// may be. cvox-core can't tell, so those starts fail open.
func wakingStartSessionIDs(line []byte) [][]byte {
	var ids [][]byte
	for _, b := range assistantToolUses(line) {
		if b.ID == "" || !isStartSessionTool(b.Name) {
			continue
		}
		var in struct {
			WakeWhenDone bool   `json:"wake_when_done"`
			Target       string `json:"target"`
			Cwd          string `json:"cwd"`
			Host         string `json:"host"`
			Preset       string `json:"preset"`
		}
		if json.Unmarshal(b.Input, &in) != nil || !in.WakeWhenDone {
			continue
		}
		localHere := (in.Target == "" || in.Target == "local") &&
			in.Cwd == "" && in.Host == "" && in.Preset == ""
		if localHere {
			ids = append(ids, []byte(b.ID))
		}
	}
	return ids
}

// toolUse is a tool_use block of an assistant entry.
type toolUse struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// assistantToolUses returns the tool_use blocks of an "assistant" line, or nil
// for any other line (other entry types, such as api-request-blob, repeat
// tool_use blocks) or one that doesn't decode.
func assistantToolUses(line []byte) []toolUse {
	var e struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type string `json:"type"`
				toolUse
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "assistant" {
		return nil
	}
	var uses []toolUse
	for _, b := range e.Message.Content {
		if b.Type == "tool_use" {
			uses = append(uses, b.toolUse)
		}
	}
	return uses
}

var wrapUpMarker = []byte(`wrap_up"`)

// isWrapUpTool reports whether a tool name is Claude Desktop's wrap_up tool
// (mcp__ccd_turn__wrap_up), which closes a turn whose work is done, bare or
// under an MCP server prefix.
func isWrapUpTool(name string) bool {
	return name == "wrap_up" || strings.HasSuffix(name, "__wrap_up")
}

// callsWrapUp reports whether an assistant line calls the wrap_up tool.
func callsWrapUp(line []byte) bool {
	for _, b := range assistantToolUses(line) {
		if isWrapUpTool(b.Name) {
			return true
		}
	}
	return false
}

var reportNoteMarker = []byte("you started (")

// reportNotePattern finds the notes Claude Desktop puts in the prompt that
// wakes a session when sessions it started end a turn:
//
//	The session "<title>" you started (local_<id>) finished a turn (branch "…", PR #1). It reported …
//
// The text after the id is matched separately (plainReportNote).
var reportNotePattern = regexp.MustCompile(`you started \(([^)]*)\) `)

// plainReportNote reports whether the text following a note's session id is
// the plain "finished a turn" note: "finished a turn" ends the sentence,
// right away or after its details in parentheses (branch, PR). Other wordings
// seen in real transcripts are "finished a turn and then reported that it was
// waiting on the user", which may also follow the details, and "was stopped
// before its turn …".
func plainReportNote(rest string) bool {
	rest, ok := strings.CutPrefix(rest, "finished a turn")
	if !ok {
		return false
	}
	if details, ok := strings.CutPrefix(rest, " ("); ok {
		end := strings.IndexByte(details, ')')
		if end < 0 {
			return false
		}
		rest = details[end+1:]
	}
	return strings.HasPrefix(rest, ".")
}

// reportedSessions returns the session ids of the report notes in a prompt
// (see reportNotePattern), or nil when there are none or any of them is not a
// plain "finished a turn" note for a well-formed session id: rule 4 then
// doesn't apply.
func reportedSessions(line []byte, e *transcriptEntry) []string {
	if !bytes.Contains(line, reportNoteMarker) {
		return nil
	}
	text := promptText(e.Message.Content)
	var ids []string
	for _, m := range reportNotePattern.FindAllStringSubmatchIndex(text, -1) {
		id := text[m[2]:m[3]]
		if !hostSessionIDPattern.MatchString(id) || !plainReportNote(text[m[1]:]) {
			return nil
		}
		ids = append(ids, id)
	}
	return ids
}

// promptText returns a prompt's text: its content when that is a string, else
// its text blocks joined by newlines.
func promptText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// startedSessionResult reports whether a user line carries a successful
// tool_result for one of the pending start_session tool_use ids: not an error,
// and its text opens with startedSessionPrefix.
func startedSessionResult(line []byte, pending [][]byte) bool {
	var e struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type      string          `json:"type"`
				ToolUseID string          `json:"tool_use_id"`
				IsError   bool            `json:"is_error"`
				Content   json.RawMessage `json:"content"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "user" {
		return false
	}
	for _, b := range e.Message.Content {
		if b.Type != "tool_result" || b.IsError || !containsID(pending, b.ToolUseID) {
			continue
		}
		if strings.HasPrefix(toolResultText(b.Content), startedSessionPrefix) {
			return true
		}
	}
	return false
}

// toolResultText returns a tool_result's text: the content itself when it is a
// string, else its first text block's text.
func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	for _, b := range blocks {
		if b.Type == "text" {
			return b.Text
		}
	}
	return ""
}

func containsID(ids [][]byte, id string) bool {
	for _, x := range ids {
		if string(x) == id {
			return true
		}
	}
	return false
}

func containsAny(line []byte, markers [][]byte) bool {
	for _, m := range markers {
		if bytes.Contains(line, m) {
			return true
		}
	}
	return false
}

// turnScan is what scanTurn learns about the transcript and the turn that just
// ended. The zero value means "alert".
type turnScan struct {
	// childSession: the first real user prompt is host_synthetic, i.e. the
	// session was started by another Claude Desktop session.
	childSession bool
	// automatedTurn: the turn's prompt was found, came from a known automated
	// origin (automatedOrigin) and the turn took in no message the user
	// may have typed mid-turn (isUserQueuedMessage).
	automatedTurn bool
	// startedWakingSession: the turn successfully started a local session in
	// this project with wake_when_done, which will wake this session when its
	// turn ends.
	startedWakingSession bool
	// wrappedUp: the turn called Claude Desktop's wrap_up tool.
	wrappedUp bool
	// reported: the sessions whose plain "finished a turn" notes are in the
	// turn's prompt (reportedSessions); nil when there are none or any note
	// reads otherwise.
	reported []string
}

// scanTurn streams the transcript once for every transcript-based Stop rule.
// It notes whether the first real user prompt is host_synthetic, scans on to
// the prompt matching promptID, and then reads the rest of that turn, which is
// the tail of the file since Stop belongs to the latest turn. A prompt id can
// start several turns: every real prompt carrying it must be automated, and
// rules 3 and 4 only count that last one and what follows it. Before the match
// only lines holding the prompt id are decoded; after it, only lines holding a
// queued_command, a start_session or wrap_up call, the result of a pending
// start_session call, or the prompt id outside a tool_result.
func scanTurn(path, promptID string) turnScan {
	f, err := os.Open(path)
	if err != nil {
		return turnScan{}
	}
	defer f.Close()

	// bufio.Reader instead of bufio.Scanner: lines holding pasted images can
	// exceed any fixed Scanner token limit.
	r := bufio.NewReaderSize(f, 64*1024)
	promptMarker := []byte(promptID)
	var s turnScan
	seenFirstPrompt := false
	matched := false
	var pending [][]byte // tool_use ids of waking start_session calls this turn
	for {
		line, err := r.ReadBytes('\n')
		switch {
		case len(line) == 0:
		case matched:
			if bytes.Contains(line, queuedCommandMarker) && isUserQueuedMessage(line) {
				return turnScan{}
			}
			// Claude Desktop can reuse a prompt id for later turns (a prompt
			// sent without going through its queue keeps the previous id), and
			// the Stop belongs to the last of them. A later prompt with this id
			// must come from a known automated origin too, and only it and what
			// follows it count for rules 3 and 4. tool_result lines carry the id
			// as well but are never prompts, so they skip the decode.
			if bytes.Contains(line, promptMarker) && bytes.Contains(line, userTypeMarker) &&
				!bytes.Contains(line, toolUseIDMarker) {
				var e transcriptEntry
				if json.Unmarshal(line, &e) != nil {
					return turnScan{} // may be a later prompt: can't tell, fail open
				}
				if e.PromptID == promptID && e.isUserPrompt() {
					if !e.automatedOrigin() {
						return turnScan{}
					}
					pending = nil
					s.startedWakingSession = false
					s.wrappedUp = false
					s.reported = reportedSessions(line, &e)
					break
				}
			}
			if bytes.Contains(line, wrapUpMarker) && callsWrapUp(line) {
				s.wrappedUp = true
			}
			if s.startedWakingSession {
				break // only a user message mid-turn can still change the answer
			}
			if bytes.Contains(line, startSessionMarker) {
				pending = append(pending, wakingStartSessionIDs(line)...)
			}
			if containsAny(line, pending) && startedSessionResult(line, pending) {
				s.startedWakingSession = true
			}
		case bytes.Contains(line, userTypeMarker) &&
			(!seenFirstPrompt || bytes.Contains(line, promptMarker)):
			var e transcriptEntry
			if err := json.Unmarshal(line, &e); err != nil {
				if !seenFirstPrompt {
					// This broken line may be the first real prompt; skipping it
					// would make a later (maybe host_synthetic) prompt look like
					// the first one. Can't tell: fail open.
					return turnScan{}
				}
			} else if e.isUserPrompt() {
				if !seenFirstPrompt {
					seenFirstPrompt = true
					s.childSession = e.TurnOrigin == "host_synthetic"
				}
				if e.PromptID == promptID {
					if !e.automatedOrigin() {
						return turnScan{}
					}
					matched = true
					s.reported = reportedSessions(line, &e)
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				return turnScan{} // read error: fail open
			}
			s.automatedTurn = matched
			return s
		}
	}
}
