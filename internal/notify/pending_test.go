package notify

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	childID  = "local_7a1c2b3d-0000-4000-8000-000000000001"
	child2ID = "local_7a1c2b3d-0000-4000-8000-000000000002"
)

func TestPendingMarksRecord(t *testing.T) {
	data := filepath.Join(t.TempDir(), "plugin-data") // doesn't exist yet
	m := newPendingMarks(data, childID)
	marker := filepath.Join(data, pendingDirName, childID)

	if m.isPending(childID) {
		t.Fatal("isPending before any record")
	}
	// Removing a marker that isn't there is not an error.
	if err := m.record(false); err != nil {
		t.Fatalf("record(false) without a marker: %v", err)
	}
	if err := m.record(true); err != nil {
		t.Fatalf("record(true): %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("marker not written: %v", err)
	}
	if !m.isPending(childID) || m.isPending(child2ID) {
		t.Errorf("isPending(%s), isPending(%s) = %v, %v; want true, false",
			childID, child2ID, m.isPending(childID), m.isPending(child2ID))
	}
	// Rewriting refreshes the marker's mtime.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	if err := m.record(true); err != nil {
		t.Fatalf("record(true) again: %v", err)
	}
	info, err := os.Stat(marker)
	if err != nil {
		t.Fatalf("marker gone after rewriting: %v", err)
	}
	if !info.ModTime().After(old.Add(time.Minute)) {
		t.Errorf("marker mtime %v not refreshed (backdated to %v)", info.ModTime(), old)
	}
	if err := m.record(false); err != nil {
		t.Fatalf("record(false): %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("marker still there after record(false): %v", err)
	}
	if m.isPending(childID) {
		t.Error("isPending after record(false)")
	}
}

func TestPendingMarksNoop(t *testing.T) {
	// Without a data directory or a valid session id nothing is written.
	for name, m := range map[string]pendingMarks{
		"no data dir":       newPendingMarks("", childID),
		"no session id":     newPendingMarks(t.TempDir(), ""),
		"path in id":        newPendingMarks(t.TempDir(), "local_x/../../evil"),
		"dot dot":           newPendingMarks(t.TempDir(), ".."),
		"not a local id":    newPendingMarks(t.TempDir(), "7a1c2b3d-0000-4000-8000-000000000001"),
		"trailing newline":  newPendingMarks(t.TempDir(), childID+"\n"),
		"zero value":        {},
		"id with a space":   newPendingMarks(t.TempDir(), "local_a b"),
		"id with backslash": newPendingMarks(t.TempDir(), `local_a\b`),
	} {
		t.Run(name, func(t *testing.T) {
			if err := m.record(true); err != nil {
				t.Fatalf("record(true): %v", err)
			}
			if m.dir != "" {
				if _, err := os.Stat(m.dir); !os.IsNotExist(err) {
					t.Errorf("marker directory created: %v", err)
				}
			}
			if m.isPending(m.self) {
				t.Error("isPending after a no-op record")
			}
		})
	}
}

func TestPendingMarksFreshness(t *testing.T) {
	data := t.TempDir()
	m := newPendingMarks(data, childID)
	if err := m.record(true); err != nil {
		t.Fatal(err)
	}
	written := time.Now()
	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"just written", written.Add(time.Second), true},
		{"an hour later", written.Add(time.Hour), true},
		{"past the max age", written.Add(pendingMaxAge + time.Minute), false},
		// A marker dated in the future (clock moved back) doesn't count.
		{"dated in the future", written.Add(-time.Hour), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m.now = func() time.Time { return c.now }
			if got := m.isPending(childID); got != c.want {
				t.Errorf("isPending = %v, want %v", got, c.want)
			}
		})
	}

	t.Run("directory named like a session", func(t *testing.T) {
		m := newPendingMarks(data, child2ID)
		if err := os.MkdirAll(filepath.Join(m.dir, child2ID), 0o755); err != nil {
			t.Fatal(err)
		}
		if m.isPending(child2ID) {
			t.Error("a directory counted as a marker")
		}
	})
	t.Run("malformed id is never pending", func(t *testing.T) {
		if newPendingMarks(data, childID).isPending("../" + pendingDirName + "/" + childID) {
			t.Error("isPending followed a path")
		}
	})
}

func TestPendingMarksRecordError(t *testing.T) {
	// The data directory is a file: the marker can't be written.
	data := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(data, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := newPendingMarks(data, childID).record(true); err == nil {
		t.Error("record(true) under a file: want an error")
	}
}
