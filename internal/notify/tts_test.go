package notify

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// fakePath makes lookPath find only the given executables.
func fakePath(t *testing.T, installed ...string) {
	t.Helper()
	prev := lookPath
	lookPath = func(name string) (string, error) {
		for _, n := range installed {
			if n == name {
				return "/usr/bin/" + name, nil
			}
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { lookPath = prev })
}

func TestSpeakCmd(t *testing.T) {
	fakePath(t, "espeak", "espeak-ng")
	ctx := context.Background()
	msg := "-dash first, from proj"

	cmd := speakCmd(ctx, "darwin", msg)
	if cmd == nil || !reflect.DeepEqual(cmd.Args, []string{"say", "--", msg}) {
		t.Errorf("darwin args = %v", cmd.Args)
	}
	cmd = speakCmd(ctx, "linux", msg)
	if cmd == nil || !reflect.DeepEqual(cmd.Args, []string{"espeak", "--", msg}) {
		t.Errorf("linux args = %v", cmd.Args)
	}
	cmd = speakCmd(ctx, "windows", msg)
	if cmd == nil || cmd.Args[0] != "powershell" || cmd.Args[len(cmd.Args)-1] != sapiScript {
		t.Fatalf("windows args = %v", cmd.Args)
	}
	found := false
	for _, kv := range cmd.Env {
		if kv == "CVOX_MSG="+msg {
			found = true
		}
	}
	if !found {
		t.Errorf("windows env lacks CVOX_MSG")
	}
	for _, a := range cmd.Args {
		if strings.Contains(a, msg) {
			t.Errorf("windows message must travel via env, found in args: %v", cmd.Args)
		}
	}
	if speakCmd(ctx, "plan9", msg) != nil {
		t.Errorf("unknown OS should have no engine")
	}
}

func TestSpeakCmdEspeakFallback(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		installed []string
		want      string
	}{
		{[]string{"espeak"}, "espeak"},
		{[]string{"espeak", "espeak-ng"}, "espeak"},
		{[]string{"espeak-ng"}, "espeak-ng"},
		// Neither installed: keep "espeak" so the error names the usual engine.
		{nil, "espeak"},
	} {
		fakePath(t, tc.installed...)
		cmd := speakCmd(ctx, "linux", "hi")
		if want := []string{tc.want, "--", "hi"}; !reflect.DeepEqual(cmd.Args, want) {
			t.Errorf("installed %v: args = %v, want %v", tc.installed, cmd.Args, want)
		}
	}
}
