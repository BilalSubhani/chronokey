// Package api serves Chronokey's history over HTTP.
//
//	GET /keys/{key}/history?db=&from=&to=&limit=&values=
//	GET /keys/{key}/at?db=&t=      (t: RFC 3339 time)
//	GET /keys/{key}/at?db=&pos=    (pos: store position)
//
// Every request needs "Authorization: Bearer <token>".
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// Server answers history queries.
type Server struct {
	st    *store.Store
	rb    *reconstruct.Rebuilder
	token string
	log   *slog.Logger
}

// New returns a Server. token must not be empty.
func New(st *store.Store, rb *reconstruct.Rebuilder, token string, log *slog.Logger) *Server {
	return &Server{st: st, rb: rb, token: token, log: log}
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /keys/{key}/history", s.history)
	mux.HandleFunc("GET /keys/{key}/at", s.at)
	return s.auth(mux)
}

func (s *Server) auth(next http.Handler) http.Handler {
	want := []byte("Bearer " + s.token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			writeError(w, http.StatusUnauthorized, "missing or wrong API token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Entry is one change in a key's history.
type Entry struct {
	Position   int64      `json:"position"` // where the change is in the stream
	UnitEnd    int64      `json:"unit_end"` // position of the value after it
	Time       time.Time  `json:"time"`
	Cmd        string     `json:"cmd"`
	Replayable bool       `json:"replayable"`
	Value      *ValueJSON `json:"value,omitempty"`
	ValueError string     `json:"value_error,omitempty"`
}

// ValueJSON is a rebuilt value. Data is a readable form; binary strings in
// it may lose bytes in JSON, so Dump holds the exact DUMP payload (base64).
type ValueJSON struct {
	Position int64     `json:"position"`
	Time     time.Time `json:"time"`
	Exists   bool      `json:"exists"`
	Type     string    `json:"type,omitempty"`
	ExpireAt *int64    `json:"expire_at,omitempty"` // Unix ms
	Data     any       `json:"data,omitempty"`
	Dump     []byte    `json:"dump,omitempty"`
	Replayed int       `json:"replayed"`
}

const maxHistory = 1000

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	q := r.URL.Query()
	db, err := intParam(q.Get("db"), 0)
	if err != nil || db < 0 {
		writeError(w, http.StatusBadRequest, "bad db")
		return
	}
	from, err1 := int64Param(q.Get("from"), 0)
	to, err2 := int64Param(q.Get("to"), 1<<62)
	limit, err3 := intParam(q.Get("limit"), 100)
	if err := errors.Join(err1, err2, err3); err != nil || limit < 1 {
		writeError(w, http.StatusBadRequest, "bad from, to or limit")
		return
	}
	limit = min(limit, maxHistory)

	entries, err := s.st.History(db, key, from, to, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]Entry, len(entries))
	for i, e := range entries {
		out[i] = Entry{Position: e.Offset, UnitEnd: e.UnitEnd, Time: e.Time, Cmd: e.Cmd, Replayable: e.Replayable}
		if q.Get("values") == "1" {
			v, err := s.rb.At(r.Context(), db, key, e.UnitEnd)
			if err != nil {
				out[i].ValueError = err.Error()
			} else {
				out[i].Value = toJSON(v)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"db": db, "key": key, "changes": out})
}

func (s *Server) at(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	q := r.URL.Query()
	db, err := intParam(q.Get("db"), 0)
	if err != nil || db < 0 {
		writeError(w, http.StatusBadRequest, "bad db")
		return
	}
	var pos int64
	switch {
	case q.Get("pos") != "":
		if pos, err = strconv.ParseInt(q.Get("pos"), 10, 64); err != nil {
			writeError(w, http.StatusBadRequest, "bad pos")
			return
		}
	case q.Get("t") != "":
		t, err := time.Parse(time.RFC3339Nano, q.Get("t"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad t: want an RFC 3339 time")
			return
		}
		if pos, err = s.rb.PositionAt(t); err != nil {
			s.fail(w, err)
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "give t (time) or pos (position)")
		return
	}
	v, err := s.rb.At(r.Context(), db, key, pos)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"db": db, "key": key, "value": toJSON(v)})
}

func toJSON(v reconstruct.Value) *ValueJSON {
	j := &ValueJSON{Position: v.Position, Time: v.Time, Exists: v.Exists, Type: v.Type,
		Data: v.Data, Dump: v.Dump, Replayed: v.Replayed}
	if v.ExpireAt >= 0 {
		e := v.ExpireAt
		j.ExpireAt = &e
	}
	return j
}

// fail maps known errors to client errors and hides internal ones.
func (s *Server) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, reconstruct.ErrNoHistory):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, reconstruct.ErrInterrupted):
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.log.Error("request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error (see server log)")
	}
}

func intParam(s string, def int) (int, error) {
	if s == "" {
		return def, nil
	}
	return strconv.Atoi(s)
}

func int64Param(s string, def int64) (int64, error) {
	if s == "" {
		return def, nil
	}
	return strconv.ParseInt(s, 10, 64)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
