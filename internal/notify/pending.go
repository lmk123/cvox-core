package notify

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Pending markers carry rule 4 of the Stop mute rules (see stopmute.go) from
// one Claude Desktop session to another. When a session stops in a state where
// it will run another turn on its own (a background task still running), its
// Stop writes $CLAUDE_PLUGIN_DATA/pending-sessions/<its Desktop session id>;
// any other Stop of that session removes the file. A parent session woken by
// that session's report then finds the marker and knows it will be woken again.

// envHostSessionID names the Claude Desktop session id (local_<uuid>) that the
// app sets for every local session it runs, the same id a parent's report
// notes carry. Hook processes inherit it. Unset outside Claude Desktop.
const envHostSessionID = "CLAUDE_CODE_HOST_SESSION_ID"

// pendingDirName is the marker directory under the plugin data directory.
const pendingDirName = "pending-sessions"

// pendingMaxAge bounds how old a marker may be and still count. A session
// rewrites its marker on every Stop, and a parent reads it right after that
// session's report, so the bound only drops markers left behind by sessions
// closed while pending.
const pendingMaxAge = 24 * time.Hour

// hostSessionIDPattern is the shape of a Desktop session id as both the
// environment and the report notes write it. It also keeps the id a plain file
// name.
var hostSessionIDPattern = regexp.MustCompile(`^local_[0-9A-Za-z-]+$`)

// pendingMarks reads and writes the markers. The zero value does nothing.
type pendingMarks struct {
	// dir is the marker directory, "" when CLAUDE_PLUGIN_DATA is unset.
	dir string
	// self is this session's Desktop session id, "" when unknown.
	self string
	now  func() time.Time
}

func newPendingMarks(dataDir, hostSessionID string) pendingMarks {
	m := pendingMarks{self: hostSessionID, now: time.Now}
	if dataDir != "" {
		m.dir = filepath.Join(dataDir, pendingDirName)
	}
	return m
}

// record writes this session's marker when pending, else removes it. Without
// a data directory or a valid session id it does nothing.
func (m pendingMarks) record(pending bool) error {
	if m.dir == "" || !hostSessionIDPattern.MatchString(m.self) {
		return nil
	}
	path := filepath.Join(m.dir, m.self)
	if !pending {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return err
	}
	// The file's mtime is the marker; its content is unused. Rewriting it
	// refreshes the mtime.
	return os.WriteFile(path, nil, 0o644)
}

// isPending reports whether session id has a marker written within
// pendingMaxAge (one dated in the future doesn't count either).
func (m pendingMarks) isPending(id string) bool {
	if m.dir == "" || !hostSessionIDPattern.MatchString(id) {
		return false
	}
	info, err := os.Stat(filepath.Join(m.dir, id))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	age := m.now().Sub(info.ModTime())
	return age >= 0 && age < pendingMaxAge
}
