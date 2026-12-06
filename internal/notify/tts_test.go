package notify

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestSpeakCmd(t *testing.T) {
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
