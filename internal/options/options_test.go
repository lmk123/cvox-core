package options

import "testing"

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestFromEnvDefaults(t *testing.T) {
	got := FromEnv(envOf(nil))
	if got != Defaults() {
		t.Errorf("FromEnv(empty) = %+v, want %+v", got, Defaults())
	}
	want := Options{Language: "auto", PermissionEnabled: true, StopEnabled: true}
	if got != want {
		t.Errorf("Defaults() = %+v, want %+v", got, want)
	}
}

func TestFromEnvValues(t *testing.T) {
	got := FromEnv(envOf(map[string]string{
		"CLAUDE_PLUGIN_OPTION_LANGUAGE":           " zh-CN ",
		"CLAUDE_PLUGIN_OPTION_PERMISSION_ENABLED": "FALSE",
		"CLAUDE_PLUGIN_OPTION_PERMISSION_MESSAGE": "need you in {project}",
		"CLAUDE_PLUGIN_OPTION_STOP_ENABLED":       "0",
		"CLAUDE_PLUGIN_OPTION_STOP_MESSAGE":       "done in {project}",
		"CLAUDE_PLUGIN_OPTION_DEBUG":              "1",
	}))
	want := Options{
		Language:          "zh-CN",
		PermissionEnabled: false,
		PermissionMessage: "need you in {project}",
		StopEnabled:       false,
		StopMessage:       "done in {project}",
		Debug:             true,
	}
	if got != want {
		t.Errorf("FromEnv = %+v, want %+v", got, want)
	}
}

func TestFromEnvBlankLanguageIsAuto(t *testing.T) {
	got := FromEnv(envOf(map[string]string{"CLAUDE_PLUGIN_OPTION_LANGUAGE": "  "}))
	if got.Language != LanguageAuto {
		t.Errorf("Language = %q, want %q", got.Language, LanguageAuto)
	}
}

func TestParseBool(t *testing.T) {
	cases := []struct {
		in   string
		def  bool
		want bool
	}{
		{"true", false, true},
		{"TRUE", false, true},
		{" True ", false, true},
		{"1", false, true},
		{"false", true, false},
		{"False", true, false},
		{"0", true, false},
		{"", true, true},
		{"", false, false},
		{"yes", false, false},
		{"yes", true, true},
		{"2", false, false},
		{"off", true, true},
	}
	for _, c := range cases {
		if got := parseBool(c.in, c.def); got != c.want {
			t.Errorf("parseBool(%q, %v) = %v, want %v", c.in, c.def, got, c.want)
		}
	}
}
