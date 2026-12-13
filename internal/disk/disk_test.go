package disk

import (
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestDecide(t *testing.T) {
	l := Limits{WarnPct: 85, StopPct: 95, MaxStore: 100 << 30}
	disk := func(pct float64) Status { return Status{DiskTotal: 1000, DiskUsedPct: pct} }
	for _, tt := range []struct {
		name   string
		s      Status
		paused bool
		want   State
	}{
		{"plenty", disk(50), false, OK},
		{"warn", disk(85), false, Warn},
		{"stop", disk(95), false, Paused},
		{"still paused just under the limit", disk(94), true, Paused},
		{"resumes 2 points under", disk(92.9), true, Warn},
		{"store near its limit", Status{StoreBytes: 91 << 30}, false, Warn},
		{"store at its limit", Status{StoreBytes: 100 << 30}, false, Paused},
		{"unknown disk, small store", Status{StoreBytes: 1}, false, OK},
	} {
		if got, reason := decide(l, tt.s, tt.paused); got != tt.want {
			t.Errorf("%s: %s (%s), want %s", tt.name, got, reason, tt.want)
		}
	}
	if _, reason := decide(l, disk(96.04), false); reason != "the disk is 96% full (recording pauses at 95%)" {
		t.Errorf("reason: %q", reason)
	}
	if b := bytes(3 << 29); b != "1.5 GiB" {
		t.Errorf("bytes: %q", b)
	}
}

// The numbers match df.
func TestUsageMatchesDf(t *testing.T) {
	out, err := exec.Command("df", "-P", "-k", os.TempDir()).Output()
	if err != nil {
		t.Skip("no df here")
	}
	f := strings.Fields(strings.Split(strings.TrimSpace(string(out)), "\n")[1])
	used, _ := strconv.ParseInt(f[2], 10, 64)
	avail, _ := strconv.ParseInt(f[3], 10, 64)
	total, free, err := usage(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dfPct := 100 * float64(used) / float64(used+avail)
	ourPct := 100 * float64(total-free) / float64(total)
	if d := dfPct - ourPct; d > 1 || d < -1 {
		t.Errorf("df says %.1f%% used, we say %.1f%%", dfPct, ourPct)
	}
}

func TestMonitorPauses(t *testing.T) {
	size := int64(10)
	m := New(t.TempDir(), Limits{MaxStore: 100}, func() int64 { return size }, slog.New(slog.DiscardHandler))
	if s := m.Check(); s.State != OK || m.Paused() || s.DiskTotal == 0 {
		t.Errorf("%+v", s)
	}
	size = 100
	if m.Check(); !m.Paused() {
		t.Error("not paused at the store limit")
	}
	size = 99
	if m.Check(); !m.Paused() {
		t.Error("resumed too early")
	}
	size = 50
	if m.Check(); m.Paused() || m.Status().State != OK {
		t.Errorf("still paused: %+v", m.Status())
	}
}
