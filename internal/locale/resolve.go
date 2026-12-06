package locale

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CacheFile is the file under the plugin data directory that caches the
// detected system language.
const CacheFile = "detected-language"

// cacheTTL bounds how long a detected language is reused, so a change of the
// system language is picked up within a day without probing on every event.
const cacheTTL = 24 * time.Hour

// Resolve returns the Locales key for the language option. "auto" (any case)
// detects the system language; the result is cached in dataDir so the probe
// command doesn't run on every event. An empty dataDir means no cache: detect
// every time. Any other value is normalized by ResolveLanguage.
func Resolve(option, dataDir string) string {
	if !strings.EqualFold(strings.TrimSpace(option), "auto") {
		return ResolveLanguage(option)
	}
	return cachedDetect(dataDir, time.Now(), DetectLanguage)
}

// cachedDetect returns the language cached in dataDir when it is a supported
// code younger than cacheTTL, else runs detect and caches its result. A result
// detect reports as not probed (no OS probe command answered) is used but not
// cached, so a slow or failing probe isn't remembered as the system language
// for a whole day. A cache dated in the future (the clock was set back) counts
// as expired. Cache errors only cost a fresh detection.
func cachedDetect(dataDir string, now time.Time, detect func() (string, bool)) string {
	if dataDir == "" {
		code, _ := detect()
		return code
	}
	path := filepath.Join(dataDir, CacheFile)
	if fi, err := os.Stat(path); err == nil && fresh(now.Sub(fi.ModTime())) {
		if b, err := os.ReadFile(path); err == nil {
			if code := strings.TrimSpace(string(b)); isSupported(code) {
				return code
			}
		}
	}
	code, probed := detect()
	if probed {
		_ = writeFileAtomic(path, []byte(code+"\n"))
	}
	return code
}

// fresh reports whether a cache of the given age may be reused.
func fresh(age time.Duration) bool {
	return age >= 0 && age < cacheTTL
}

func isSupported(code string) bool {
	_, ok := Locales[code]
	return ok
}

// writeFileAtomic writes data to a temp file next to path and renames it into
// place, so a concurrent reader never sees a half-written cache.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		os.Remove(tmp)
	}
	return werr
}
