// Package locale holds the built-in alert texts and resolves the language
// option ("auto" or a language tag) to one of them.
package locale

import (
	"strings"
)

// Messages are the built-in alert texts of one language. Both contain the
// {project} placeholder.
type Messages struct {
	Permission string
	Stop       string
}

// DefaultLanguage is used when a tag names no supported language.
const DefaultLanguage = "en"

// Locales holds the built-in texts, keyed by supported language code.
var Locales = map[string]Messages{
	"en":    {Permission: "Claude Code needs permission, from {project}", Stop: "Claude Code task completed, from {project}"},
	"zh-cn": {Permission: "Claude Code 需要权限，来自 {project}", Stop: "Claude Code 任务完成，来自 {project}"},
	"ja":    {Permission: "Claude Code 権限が必要です、{project} より", Stop: "Claude Code タスクが完了しました、{project} より"},
	"ko":    {Permission: "Claude Code 권한이 필요합니다, {project} 에서", Stop: "Claude Code 작업이 완료되었습니다, {project} 에서"},
}

// matchLanguage maps a locale tag ("zh_CN.UTF-8", "zh-Hans-CN", "en-US", "ja",
// ...) to a supported Locales key. It lowercases, turns "_" into "-", drops any
// ".charset" / "@modifier" suffix, then tries an exact match followed by the
// primary language subtag. Every Chinese variant maps to "zh-cn", the only
// Chinese text. ok is false when the tag names no supported language.
func matchLanguage(tag string) (code string, ok bool) {
	t := strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(t, ".@"); i >= 0 {
		t = t[:i]
	}
	t = strings.ReplaceAll(t, "_", "-")
	if t == "" {
		return "", false
	}
	if _, ok := Locales[t]; ok {
		return t, true
	}
	base, _, _ := strings.Cut(t, "-")
	if base == "zh" {
		return "zh-cn", true
	}
	if _, ok := Locales[base]; ok {
		return base, true
	}
	return "", false
}

// ResolveLanguage returns the supported Locales key for tag, or
// DefaultLanguage when tag is empty or names an unsupported language.
func ResolveLanguage(tag string) string {
	if code, ok := matchLanguage(tag); ok {
		return code
	}
	return DefaultLanguage
}
