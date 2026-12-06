package locale

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// langProbe holds the OS hooks DetectLanguage uses, so tests can fake them.
type langProbe struct {
	goos   string
	getenv func(string) string
	run    func(name string, args ...string) (string, error)
}

// DetectLanguage guesses the user's preferred language from the OS and
// returns a supported Locales key (DefaultLanguage if nothing matches). It runs
// a short external command on macOS/Windows; Resolve caches its result.
//
// probed is false when no OS command answered: it failed (an error or the
// timeout), or the OS has none to run (Linux and the rest). The code is then
// only the environment fallback, not the system language, and must not be
// cached: it can differ between processes, and reading it again costs
// nothing.
func DetectLanguage() (code string, probed bool) {
	return detectLanguage(langProbe{goos: runtime.GOOS, getenv: os.Getenv, run: runProbeCmd})
}

func detectLanguage(p langProbe) (code string, probed bool) {
	// The OS UI language is the most reliable signal: GUI apps such as Claude
	// Desktop often run without LANG, and terminals may set LANG=en_US.UTF-8
	// regardless of the system language.
	probed = false
	switch p.goos {
	case "darwin":
		out, err := p.run("defaults", "read", "-g", "AppleLanguages")
		if err != nil {
			break
		}
		probed = true
		// AppleLanguages is the user's ordered preference list; take the
		// first entry there is a built-in text for.
		for _, tag := range parseAppleLanguages(out) {
			if code, ok := matchLanguage(tag); ok {
				return code, true
			}
		}
	case "windows":
		out, err := p.run("powershell", "-NoProfile", "-NonInteractive", "-Command", "(Get-UICulture).Name")
		if err != nil {
			break
		}
		probed = true
		if code, ok := matchLanguage(out); ok {
			return code, true
		}
	}
	return envLanguage(p.getenv), probed
}

// envLanguage reads the language from the locale environment variables, or
// DefaultLanguage when none is set.
func envLanguage(getenv func(string) string) string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := getenv(key)
		if v == "" {
			continue
		}
		base, _, _ := strings.Cut(v, ".")
		if base == "C" || base == "POSIX" {
			continue
		}
		// The first set variable is the effective locale (LC_ALL overrides
		// LC_MESSAGES overrides LANG), so stop here even if it's unsupported.
		return ResolveLanguage(v)
	}
	return DefaultLanguage
}

// parseAppleLanguages parses `defaults read -g AppleLanguages` output, a
// plist-style array such as:
//
//	(
//	    "zh-Hans-CN",
//	    en
//	)
func parseAppleLanguages(out string) []string {
	var tags []string
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		t = strings.TrimSuffix(t, ",")
		t = strings.Trim(t, `"`)
		if t == "" || t == "(" || t == ")" {
			continue
		}
		tags = append(tags, t)
	}
	return tags
}

// runProbeCmd runs a language probe command with a short timeout so a hung
// helper can't stall the hook.
func runProbeCmd(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}
