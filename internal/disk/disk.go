// Package disk watches how full the disk under the data directory is and
// how large the store has grown, warns before it runs out, and tells the
// recorder to pause when there's no room left. See
// docs/decisions/0022-disk-alerts.md.
package disk

import (
	"context"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Limits say when to warn and when to pause recording.
type Limits struct {
	WarnPct  float64 // warn when the disk is this full (percent)
	StopPct  float64 // pause recording when it is this full
	MaxStore int64   // pause when the store is this large (bytes; 0: no limit)
}

// DefaultLimits warn at 85% and pause at 95%.
var DefaultLimits = Limits{WarnPct: 85, StopPct: 95}

// resumeGap is how far below a stop limit usage must fall before
// recording resumes, so it doesn't flap at the edge.
const resumeGap = 2 // percentage points

// State is the overall state.
type State string

const (
	OK     State = "ok"
	Warn   State = "warn"
	Paused State = "paused" // recording paused: no room
)

// Status is the latest check.
type Status struct {
	State       State     `json:"state"`
	Reason      string    `json:"reason,omitempty"`
	StoreBytes  int64     `json:"store_bytes"`
	DiskTotal   int64     `json:"disk_total,omitempty"` // 0 if unknown
	DiskFree    int64     `json:"disk_free,omitempty"`
	DiskUsedPct float64   `json:"disk_used_pct,omitempty"`
	Checked     time.Time `json:"checked"`
}

// Monitor checks the disk and the store.
type Monitor struct {
	dir    string
	limits Limits
	size   func() int64
	log    *slog.Logger

	mu     sync.Mutex
	status Status
	paused atomic.Bool
}

// New returns a monitor for the disk holding dir; size reports the
// store's size in bytes.
func New(dir string, limits Limits, size func() int64, log *slog.Logger) *Monitor {
	return &Monitor{dir: dir, limits: limits, size: size, log: log, status: Status{State: OK}}
}

// Paused reports whether recording should pause.
func (m *Monitor) Paused() bool { return m.paused.Load() }

// Status returns the latest check.
func (m *Monitor) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// Run checks every interval until ctx ends.
func (m *Monitor) Run(ctx context.Context, every time.Duration) {
	for {
		m.Check()
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Check measures, updates the status and logs changes of state.
func (m *Monitor) Check() Status {
	s := Status{StoreBytes: m.size(), Checked: time.Now()}
	if total, free, err := usage(m.dir); err == nil && total > 0 {
		s.DiskTotal, s.DiskFree = total, free
		s.DiskUsedPct = 100 * float64(total-free) / float64(total)
	}
	s.State, s.Reason = decide(m.limits, s, m.paused.Load())
	m.paused.Store(s.State == Paused)

	m.mu.Lock()
	prev := m.status.State
	m.status = s
	m.mu.Unlock()
	if s.State != prev {
		switch s.State {
		case Paused:
			m.log.Error("recording paused", "reason", s.Reason)
		case Warn:
			m.log.Warn("disk filling up", "reason", s.Reason)
		default:
			m.log.Info("disk usage back to normal", "disk_used_pct", round(s.DiskUsedPct), "store_bytes", s.StoreBytes)
		}
	}
	return s
}

// decide picks the state for a measurement. wasPaused adds hysteresis:
// once paused, usage must fall resumeGap points below the limit.
func decide(l Limits, s Status, wasPaused bool) (State, string) {
	stopPct, storeStop := l.StopPct, float64(l.MaxStore)
	if wasPaused {
		stopPct -= resumeGap
		storeStop *= 1 - resumeGap/100.0
	}
	switch {
	case s.DiskTotal > 0 && l.StopPct > 0 && s.DiskUsedPct >= stopPct:
		return Paused, "the disk is " + pct(s.DiskUsedPct) + " full (recording pauses at " + pct(l.StopPct) + ")"
	case l.MaxStore > 0 && float64(s.StoreBytes) >= storeStop:
		return Paused, "the store has reached its size limit (" + bytes(s.StoreBytes) + " of " + bytes(l.MaxStore) + ")"
	case s.DiskTotal > 0 && l.WarnPct > 0 && s.DiskUsedPct >= l.WarnPct:
		return Warn, "the disk is " + pct(s.DiskUsedPct) + " full"
	case l.MaxStore > 0 && s.StoreBytes >= l.MaxStore*9/10:
		return Warn, "the store is at " + bytes(s.StoreBytes) + " of its " + bytes(l.MaxStore) + " limit"
	}
	return OK, ""
}

func round(f float64) float64 { return math.Round(f*10) / 10 }

// pct formats a percentage with at most one decimal: 87%, 87.5%.
func pct(f float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(round(f), 'f', 1, 64), ".0") + "%"
}

// bytes formats a size in binary units: 512 B, 1.5 GiB.
func bytes(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	return strings.TrimSuffix(strconv.FormatFloat(round(f), 'f', 1, 64), ".0") + " " + units[i]
}
