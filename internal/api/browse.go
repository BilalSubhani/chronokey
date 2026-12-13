package api

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/BilalSubhani/chronokey/internal/glob"
	"github.com/BilalSubhani/chronokey/internal/store"
)

const (
	maxKeys       = 1000
	keysScanLimit = 100_000 // distinct keys looked at per /keys call
	maxChanges    = 1000
	changesScan   = 200_000 // ops looked at per /changes call
	heatmapScan   = 1_000_000
	maxBuckets    = 500
	maxTop        = 100
)

// KeyJSON is a key with history.
type KeyJSON struct {
	DB           int       `json:"db"`
	Key          string    `json:"key"`
	LastPosition int64     `json:"last_position"`
	LastTime     time.Time `json:"last_time"`
	LastCmd      string    `json:"last_cmd"`
}

// keys lists keys with history matching a pattern. With more set, ask
// again with after=<next>.
func (s *Server) keys(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	db, ok := dbParam(w, q)
	if !ok {
		return
	}
	limit, err := intParam(q.Get("limit"), 100)
	if err != nil || limit < 1 {
		writeError(w, http.StatusBadRequest, "bad limit")
		return
	}
	match := cmp.Or(q.Get("match"), "*")
	ks, scanned, more, err := s.st.Keys(db, match, q.Get("after"), min(limit, maxKeys), keysScanLimit)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]KeyJSON, len(ks))
	for i, k := range ks {
		out[i] = KeyJSON{DB: k.DB, Key: k.Key, LastPosition: k.LastOffset, LastTime: k.LastTime, LastCmd: k.LastCmd}
	}
	next := scanned
	if len(ks) > 0 && len(ks) == min(limit, maxKeys) {
		next = ks[len(ks)-1].Key
	}
	resp := map[string]any{"keys": out, "more": more}
	if more {
		resp["next"] = next
	}
	writeJSON(w, http.StatusOK, resp)
}

// ChangeJSON is one change in the feed.
type ChangeJSON struct {
	Position int64     `json:"position"`
	UnitEnd  int64     `json:"unit_end"`
	Time     time.Time `json:"time"`
	DB       int       `json:"db"`
	Cmd      string    `json:"cmd"`
	Keys     []string  `json:"keys"`
	TxnID    int64     `json:"txn_id,omitempty"`
}

func changeJSON(op store.Op) ChangeJSON {
	return ChangeJSON{Position: op.Offset, UnitEnd: op.UnitEnd, Time: op.Time, DB: op.DB,
		Cmd: op.Cmd, Keys: op.Keys, TxnID: op.TxnID}
}

// opFilter selects ops by db (if given) and key pattern.
type opFilter struct {
	db    int // -1 for every db
	match string
}

func filterParams(w http.ResponseWriter, q url.Values) (opFilter, bool) {
	f := opFilter{db: -1, match: cmp.Or(q.Get("match"), "*")}
	if q.Get("db") != "" {
		db, ok := dbParam(w, q)
		if !ok {
			return f, false
		}
		f.db = db
	}
	return f, true
}

// keysOf returns the op's keys that pass the filter.
func (f opFilter) keysOf(op store.Op) []string {
	if f.db >= 0 && op.DB != f.db {
		return nil
	}
	if f.match == "*" {
		return op.Keys
	}
	var out []string
	for _, k := range op.Keys {
		if glob.Match(f.match, k) {
			out = append(out, k)
		}
	}
	return out
}

// changes lists changes newest first. Page with before=<next>.
func (s *Server) changes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, ok := filterParams(w, q)
	if !ok {
		return
	}
	before, err1 := int64Param(q.Get("before"), 1<<62)
	limit, err2 := intParam(q.Get("limit"), 100)
	since, err3 := timeParam(q.Get("since"))
	if errors.Join(err1, err2, err3) != nil || limit < 1 {
		writeError(w, http.StatusBadRequest, "bad before, since or limit")
		return
	}
	limit = min(limit, maxChanges)

	out := []ChangeJSON{}
	scanned, done := 0, false
	for len(out) < limit && scanned < changesScan {
		ops, err := s.st.OpsBefore(before, since, min(1000, changesScan-scanned))
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, op := range ops {
			before = op.Offset
			if ks := f.keysOf(op); len(ks) > 0 {
				c := changeJSON(op)
				c.Keys = ks
				out = append(out, c)
				if len(out) == limit {
					break
				}
			}
		}
		scanned += len(ops)
		if len(ops) == 0 {
			done = true
			break
		}
	}
	resp := map[string]any{"changes": out}
	if !done {
		resp["next"] = before
	}
	writeJSON(w, http.StatusOK, resp)
}

// HeatKey is one row of the heatmap.
type HeatKey struct {
	DB     int    `json:"db"`
	Key    string `json:"key"`
	Total  int    `json:"total"`
	Counts []int  `json:"counts"`
}

// heatmap counts changes per key in equal time buckets over [from, to] and
// returns the busiest keys, plus totals for all keys.
func (s *Server) heatmap(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, ok := filterParams(w, q)
	if !ok {
		return
	}
	from, err1 := timeParam(q.Get("from"))
	to, err2 := timeParam(q.Get("to"))
	buckets, err3 := intParam(q.Get("buckets"), 60)
	top, err4 := intParam(q.Get("top"), 20)
	if errors.Join(err1, err2, err3, err4) != nil || buckets < 1 || top < 1 {
		writeError(w, http.StatusBadRequest, "bad from, to, buckets or top")
		return
	}
	if to.IsZero() {
		to = time.Now()
	}
	if from.IsZero() {
		from = to.Add(-time.Hour)
	}
	if !from.Before(to) {
		writeError(w, http.StatusBadRequest, "from must be before to")
		return
	}
	buckets, top = min(buckets, maxBuckets), min(top, maxTop)
	width := to.Sub(from) / time.Duration(buckets)
	if width <= 0 {
		width = 1
	}

	type dk struct {
		db  int
		key string
	}
	rows := map[dk]*HeatKey{}
	all := make([]int, buckets)
	before := int64(1 << 62)
	if pos, err := s.st.OffsetAt(to); err == nil {
		before = pos + 1
	} else if errors.Is(err, store.ErrNotFound) {
		before = 0 // nothing at or before to
	} else {
		s.fail(w, err)
		return
	}
	scanned, truncated := 0, false
	for before > 0 {
		if scanned >= heatmapScan {
			truncated = true
			break
		}
		ops, err := s.st.OpsBefore(before, from, 5000)
		if err != nil {
			s.fail(w, err)
			return
		}
		if len(ops) == 0 {
			break
		}
		for _, op := range ops {
			before = op.Offset
			ks := f.keysOf(op)
			if len(ks) == 0 || op.Time.After(to) {
				continue
			}
			b := min(int(op.Time.Sub(from)/width), buckets-1)
			all[b]++
			for _, k := range ks {
				row := rows[dk{op.DB, k}]
				if row == nil {
					row = &HeatKey{DB: op.DB, Key: k, Counts: make([]int, buckets)}
					rows[dk{op.DB, k}] = row
				}
				row.Counts[b]++
				row.Total++
			}
		}
		scanned += len(ops)
	}
	list := make([]*HeatKey, 0, len(rows))
	for _, r := range rows {
		list = append(list, r)
	}
	slices.SortFunc(list, func(a, b *HeatKey) int {
		return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.Key, b.Key), cmp.Compare(a.DB, b.DB))
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"from": from, "to": to, "bucket_ms": width.Milliseconds(), "all": all,
		"keys": list[:min(top, len(list))], "distinct_keys": len(list),
		"scanned": scanned, "truncated": truncated,
	})
}
