package locale

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveExplicit(t *testing.T) {
	// Explicit values never probe the system, with or without a data dir.
	for in, want := range map[string]string{
		"en":    "en",
		"zh-cn": "zh-cn",
		"zh-TW": "zh-cn",
		"ja":    "ja",
		"ko":    "ko",
		"fr":    "en",
		"bogus": "en",
	} {
		if got := Resolve(in, t.TempDir()); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", in, got, want)
		}
	}
}

func counter(code string) (func() (string, bool), *int) {
	n := 0
	return func() (string, bool) { n++; return code, true }, &n
}

func TestCachedDetectWritesAndReuses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing", "data") // created on demand
	now := time.Now()
	detect, n := counter("ja")

	if got := cachedDetect(dir, now, detect); got != "ja" || *n != 1 {
		t.Fatalf("first call = %q (detections %d), want ja (1)", got, *n)
	}
	b, err := os.ReadFile(filepath.Join(dir, CacheFile))
	if err != nil || string(b) != "ja\n" {
		t.Fatalf("cache file = %q, %v; want \"ja\\n\"", b, err)
	}
	if got := cachedDetect(dir, now.Add(time.Hour), detect); got != "ja" || *n != 1 {
		t.Errorf("cached call = %q (detections %d), want ja (1)", got, *n)
	}
}

func TestCachedDetectExpires(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, CacheFile)
	if err := os.WriteFile(path, []byte("ja\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	detect, n := counter("ko")
	if got := cachedDetect(dir, time.Now(), detect); got != "ko" || *n != 1 {
		t.Errorf("expired cache: got %q (detections %d), want ko (1)", got, *n)
	}
	if b, _ := os.ReadFile(path); string(b) != "ko\n" {
		t.Errorf("cache not refreshed: %q", b)
	}
}

func TestCachedDetectFutureCacheExpires(t *testing.T) {
	// A cache dated in the future (the clock was set back) is not fresh.
	dir := t.TempDir()
	path := filepath.Join(dir, CacheFile)
	if err := os.WriteFile(path, []byte("ja\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(72 * time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	detect, n := counter("ko")
	if got := cachedDetect(dir, time.Now(), detect); got != "ko" || *n != 1 {
		t.Errorf("future cache: got %q (detections %d), want ko (1)", got, *n)
	}
}

func TestCachedDetectIgnoresBadCache(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, CacheFile), []byte("klingon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	detect, n := counter("zh-cn")
	if got := cachedDetect(dir, time.Now(), detect); got != "zh-cn" || *n != 1 {
		t.Errorf("bad cache: got %q (detections %d), want zh-cn (1)", got, *n)
	}
}

func TestCachedDetectSkipsFailedProbe(t *testing.T) {
	// A fallback answer from a failed probe is used but not cached, so the
	// next event probes again.
	dir := t.TempDir()
	path := filepath.Join(dir, CacheFile)
	failed := func() (string, bool) { return "en", false }
	if got := cachedDetect(dir, time.Now(), failed); got != "en" {
		t.Fatalf("failed probe: got %q, want en", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("failed probe wrote the cache: %v", err)
	}

	// An expired cache stays as it was (and expired) too.
	if err := os.WriteFile(path, []byte("ja\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	cachedDetect(dir, time.Now(), failed)
	detect, n := counter("ko")
	if got := cachedDetect(dir, time.Now(), detect); got != "ko" || *n != 1 {
		t.Errorf("after failed probe: got %q (detections %d), want ko (1)", got, *n)
	}
}

func TestCachedDetectNoDataDir(t *testing.T) {
	detect, n := counter("ko")
	cachedDetect("", time.Now(), detect)
	cachedDetect("", time.Now(), detect)
	if *n != 2 {
		t.Errorf("detections without data dir = %d, want 2", *n)
	}
}

func TestCachedDetectUnwritableDir(t *testing.T) {
	// A data dir path that is a file can't hold the cache: still answer.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	detect, _ := counter("ja")
	if got := cachedDetect(file, time.Now(), detect); got != "ja" {
		t.Errorf("got %q, want ja", got)
	}
}

func TestLocalesHaveProjectPlaceholder(t *testing.T) {
	for code, m := range Locales {
		for _, s := range []string{m.Permission, m.Stop} {
			if !strings.Contains(s, "{project}") {
				t.Errorf("Locales[%q] text %q lacks {project}", code, s)
			}
		}
	}
}
