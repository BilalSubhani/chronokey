package capture

import (
	"testing"

	"github.com/BilalSubhani/chronokey/internal/parse"
)

func TestShadowCanLoad(t *testing.T) {
	sv := func(name string, major, minor int) server { return server{name: name, major: major, minor: minor} }
	valkey81 := sv("valkey", 8, 1)
	for _, tt := range []struct {
		primary, shadow server
		ok              bool
	}{
		{sv("redis", 6, 2), valkey81, true},
		{sv("redis", 7, 2), valkey81, true},
		{sv("valkey", 8, 0), valkey81, true},
		{sv("redis", 7, 4), valkey81, false},
		{sv("redis", 8, 12), valkey81, false},
		{sv("valkey", 9, 0), valkey81, false},
		{sv("redis", 8, 12), sv("redis", 8, 12), true},
		{sv("redis", 8, 12), sv("redis", 8, 2), false},
		{sv("redis", 8, 0), sv("valkey", 9, 2), false},
		{sv("valkey", 9, 0), sv("valkey", 9, 2), true},
		{sv("redis", 7, 0), sv("redis", 6, 2), false},
		{sv("redis", 6, 0), sv("redis", 8, 12), true},
	} {
		if got := shadowCanLoad(tt.primary, tt.shadow); got != tt.ok {
			t.Errorf("primary %v, shadow %v: %v, want %v", tt.primary, tt.shadow, got, tt.ok)
		}
	}
}

func TestMarkUnreplayable(t *testing.T) {
	r := &recorder{canReplay: func(cmd string) bool { return cmd != "hsetex" }}
	in := []parse.Change{
		{Cmd: "SET", Keys: []string{"a"}, Replayable: true},
		{Cmd: "HSETEX", Keys: []string{"h"}, Replayable: true},
		{Cmd: "XGROUP CREATE", Keys: []string{"s"}, Replayable: true},
		{Cmd: "SINTERSTORE", Keys: []string{"d"}, Replayable: false},
	}
	out := r.markUnreplayable(in)
	want := []bool{true, false, true, false}
	for i, c := range out {
		if c.Replayable != want[i] {
			t.Errorf("%s: replayable %v, want %v", c.Cmd, c.Replayable, want[i])
		}
	}
	if !in[1].Replayable {
		t.Error("the caller's slice was changed")
	}
}
