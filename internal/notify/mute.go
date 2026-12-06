package notify

import (
	"regexp"
	"strings"
)

// muteReasonTool is the debug-log reason for a tool on the built-in mute list.
const muteReasonTool = "tool"

// mutedNotificationTools is the built-in mute list for the notification
// (PermissionRequest) path. Claude Desktop's Preview tools are auto-approved
// without ever showing a permission dialog, so a PermissionRequest hook fires
// (and cvox-core would speak) even though the user is never actually
// prompted. Mute the whole tool namespace (mcp__Claude_Preview__* and its
// newer name mcp__Claude_Browser__*) to kill that spurious sound.
//
// Known gap: a Browser tool acting on a site the user hasn't allowed yet asks
// the user to allow it, and that prompt stays silent too. The payload doesn't
// say whether the site is allowed, and un-muting the tools would sound on
// every auto-approved browser action, so the trade-off stays.
//
// Patterns: only `*` is special (matches any run of chars, incl. empty). A
// leading `!` negates (un-mutes). Patterns are evaluated in order; the last one
// that matches a tool name wins — so add e.g.
// "!mcp__Claude_Browser__preview_eval" after the wildcard to re-enable the
// sound for a tool that turns out to really prompt.
var mutedNotificationTools = []string{
	"mcp__Claude_Preview__*",
	"!mcp__Claude_Preview__preview_start",
	"mcp__Claude_Browser__*",
	"!mcp__Claude_Browser__preview_start",
}

// globToRegexp escapes every regex metacharacter except `*`, then turns the
// literal `*` into `.*`, anchored to match the whole string.
func globToRegexp(pattern string) *regexp.Regexp {
	// regexp.QuoteMeta escapes `*` too, so split on `*` and quote each segment.
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile("^" + strings.Join(parts, ".*") + "$")
}

// IsToolMuted reports whether toolName is muted on the notification path. The
// last matching pattern wins; a `!`-prefixed pattern un-mutes.
func IsToolMuted(toolName string) bool {
	muted := false
	for _, pattern := range mutedNotificationTools {
		negated := strings.HasPrefix(pattern, "!")
		body := pattern
		if negated {
			body = pattern[1:]
		}
		if globToRegexp(body).MatchString(toolName) {
			muted = !negated // last matching pattern wins
		}
	}
	return muted
}
