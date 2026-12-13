package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

const (
	streamBatch     = 500
	streamHeartbeat = 15 * time.Second
	streamWriteWait = 30 * time.Second
)

// stream sends new changes as server-sent events ("event: change", id =
// position). It starts after the position in Last-Event-ID (browsers send
// it when they reconnect) or ?after=, or else at the newest change, so a
// reconnecting client misses nothing.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, ok := filterParams(w, q)
	if !ok {
		return
	}
	var last int64
	var err error
	switch {
	case r.Header.Get("Last-Event-ID") != "":
		last, err = strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	case q.Get("after") != "":
		last, err = strconv.ParseInt(q.Get("after"), 10, 64)
	default:
		last, err = s.st.LastPosition()
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad after or Last-Event-ID")
		return
	}

	if s.streams != nil {
		select {
		case s.streams <- struct{}{}:
			defer func() { <-s.streams }()
		default:
			writeError(w, http.StatusServiceUnavailable, "too many live viewers right now; try again soon")
			return
		}
	}

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // don't let proxies buffer
	w.WriteHeader(http.StatusOK)
	write := func(format string, args ...any) bool {
		rc.SetWriteDeadline(time.Now().Add(streamWriteWait))
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !write("retry: 2000\n: following after %d\n\n", last) {
		return
	}

	heartbeat := time.NewTicker(streamHeartbeat)
	defer heartbeat.Stop()
	for {
		changed := s.st.Changed() // before reading, so no commit is missed
		ops, err := s.st.OpsAfter(last, streamBatch)
		if err != nil {
			s.log.Error("stream read failed", "err", err)
			return
		}
		for _, op := range ops {
			last = op.Offset
			ks := f.keysOf(op)
			if len(ks) == 0 {
				continue
			}
			c := changeJSON(op)
			c.Keys = ks
			data, _ := json.Marshal(c)
			if !write("id: %d\nevent: change\ndata: %s\n\n", op.Offset, data) {
				return
			}
		}
		if len(ops) == streamBatch {
			continue // more is waiting
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-heartbeat.C:
			// Keeps proxies from closing an idle connection, and tells the
			// client where we are when its filter matched nothing.
			if !write(": at %d\n\n", last) {
				return
			}
		}
	}
}
