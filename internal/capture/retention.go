package capture

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/BilalSubhani/chronokey/internal/glob"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// Retention says how long history is kept. See
// docs/decisions/0021-retention.md.
type Retention struct {
	Keep  time.Duration   // for keys no rule matches; 0 keeps them forever
	Rules []RetentionRule // the first matching rule wins
	Every time.Duration   // time between sweeps; 0 means an hour
	Now   func() time.Time
}

// RetentionRule keeps keys matching Pattern for Keep (0: forever).
type RetentionRule struct {
	Pattern string
	Keep    time.Duration
}

func (r *Retention) keepFor(key string) time.Duration {
	for _, rule := range r.Rules {
		if glob.Match(rule.Pattern, key) {
			return rule.Keep
		}
	}
	return r.Keep
}

// SweepStats summarises one sweep.
type SweepStats struct {
	Keys        int // keys looked at
	DeletedKeys int // keys whose whole history was removed
	Removed     int // changes removed
}

// sweepChunk is how many keys one locked step of a sweep handles: small
// enough that recording only waits a few milliseconds.
const sweepChunk = 500

// sweeper runs sweeps until ctx ends.
func sweeper(ctx context.Context, st *store.Store, rec *recorder, ret *Retention, log *slog.Logger) {
	every := ret.Every
	if every <= 0 {
		every = time.Hour
	}
	for {
		start := time.Now()
		stats, err := sweep(ctx, st, rec, ret)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Error("retention sweep failed", "err", err)
		case stats.Removed > 0 || stats.DeletedKeys > 0:
			log.Info("retention sweep", "keys", stats.Keys, "deleted_keys", stats.DeletedKeys,
				"removed_changes", stats.Removed, "took", time.Since(start).Round(time.Millisecond))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// sweep removes history older than each key's retention.
func sweep(ctx context.Context, st *store.Store, rec *recorder, ret *Retention) (SweepStats, error) {
	now := time.Now()
	if ret.Now != nil {
		now = ret.Now()
	}
	// The position each retention period starts at; 0 if nothing is older.
	cutoffs := map[time.Duration]int64{}
	cutoff := func(keep time.Duration) (int64, error) {
		if keep <= 0 {
			return 0, nil
		}
		if c, ok := cutoffs[keep]; ok {
			return c, nil
		}
		off, err := st.OffsetAt(now.Add(-keep))
		if errors.Is(err, store.ErrNotFound) {
			off, err = -1, nil
		}
		cutoffs[keep] = off + 1
		return off + 1, err
	}
	var maxCut int64
	for _, keep := range append([]time.Duration{ret.Keep}, rulesKeep(ret.Rules)...) {
		c, err := cutoff(keep)
		if err != nil {
			return SweepStats{}, err
		}
		maxCut = max(maxCut, c)
	}
	if maxCut == 0 {
		return SweepStats{}, nil // nothing old enough yet
	}
	// Before anything is deleted, so rebuilds stop assuming a key was
	// unchanged across that range.
	if err := st.SetTrimmed(maxCut); err != nil {
		return SweepStats{}, err
	}

	var stats SweepStats
	minKept := int64(1 << 62)
	for cursor := ""; ; {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		keys, next, err := st.NextKeys(cursor, sweepChunk)
		if err != nil {
			return stats, err
		}
		rec.mu.Lock()
		b := st.NewTrimBatch()
		for _, k := range keys {
			c, _ := cutoff(ret.keepFor(k.Key)) // computed above: no error
			res, terr := st.TrimKey(b, k.DB, k.Key, c)
			if terr != nil {
				err = terr
				break
			}
			stats.Keys++
			stats.Removed += res.Removed
			if res.Deleted {
				stats.DeletedKeys++
				rec.forget(k)
			}
			if res.FirstKept >= 0 {
				minKept = min(minKept, res.FirstKept)
			}
		}
		if err == nil {
			err = b.Commit(false)
		}
		rec.mu.Unlock()
		if err != nil {
			return stats, err
		}
		if next == "" {
			break
		}
		cursor = next
	}
	// Ops, barriers and time entries no kept history reaches. Barriers from
	// maxCut on stay: rebuilds may still look across them.
	return stats, st.TrimBelow(min(minKept, maxCut))
}

func rulesKeep(rules []RetentionRule) []time.Duration {
	out := make([]time.Duration, len(rules))
	for i, r := range rules {
		out[i] = r.Keep
	}
	return out
}
