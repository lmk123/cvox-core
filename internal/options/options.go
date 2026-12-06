// Package options reads the cvox plugin's user options. Claude Code exports
// each userConfig value of the plugin as an environment variable
// CLAUDE_PLUGIN_OPTION_<KEY>, where KEY is the userConfig key upper-cased.
package options

import (
	"strings"
)

// EnvPrefix is the prefix Claude Code puts before an upper-cased userConfig key.
const EnvPrefix = "CLAUDE_PLUGIN_OPTION_"

// LanguageAuto asks for the system language to be detected.
const LanguageAuto = "auto"

// Options are the plugin's user options. The zero value is not the default:
// use FromEnv, which fills in a default for every missing or unparsable value.
type Options struct {
	// Language is "auto" or a language tag. It picks the built-in message
	// text when a message option is empty.
	Language string
	// PermissionEnabled turns the permission alert (PermissionRequest) on.
	PermissionEnabled bool
	// PermissionMessage overrides the built-in permission alert text. Empty
	// means the built-in text for Language.
	PermissionMessage string
	// StopEnabled turns the task-completed alert (Stop) on.
	StopEnabled bool
	// StopMessage overrides the built-in task-completed text.
	StopMessage string
	// Debug logs every received hook event.
	Debug bool
}

// Defaults returns the options used when no environment variable is set.
func Defaults() Options {
	return Options{
		Language:          LanguageAuto,
		PermissionEnabled: true,
		StopEnabled:       true,
	}
}

// FromEnv reads the options through getenv (os.Getenv in production). A
// missing variable keeps its default; so does a boolean that doesn't parse.
func FromEnv(getenv func(string) string) Options {
	o := Defaults()
	get := func(key string) (string, bool) {
		v := getenv(EnvPrefix + key)
		return v, v != ""
	}
	if v, ok := get("LANGUAGE"); ok && strings.TrimSpace(v) != "" {
		o.Language = strings.TrimSpace(v)
	}
	if v, ok := get("PERMISSION_ENABLED"); ok {
		o.PermissionEnabled = parseBool(v, o.PermissionEnabled)
	}
	if v, ok := get("PERMISSION_MESSAGE"); ok {
		o.PermissionMessage = strings.TrimSpace(v)
	}
	if v, ok := get("STOP_ENABLED"); ok {
		o.StopEnabled = parseBool(v, o.StopEnabled)
	}
	if v, ok := get("STOP_MESSAGE"); ok {
		o.StopMessage = strings.TrimSpace(v)
	}
	if v, ok := get("DEBUG"); ok {
		o.Debug = parseBool(v, o.Debug)
	}
	return o
}

// parseBool accepts true/false/1/0 in any case (surrounding blanks ignored)
// and returns def for anything else. How Claude Code writes a boolean
// userConfig value into the environment is not documented, so be lenient.
func parseBool(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1":
		return true
	case "false", "0":
		return false
	default:
		return def
	}
}
