// Package api serves Chronokey's history over HTTP.
//
//	GET    /api/keys?db=&match=&after=&limit=
//	GET    /api/keys/{key}/history?db=&from=&to=&limit=&values=&latest=1&around=
//	GET    /api/keys/{key}/at?db=&t=      (t: RFC 3339 time)
//	GET    /api/keys/{key}/at?db=&pos=    (pos: store position)
//	GET    /api/changes?db=&match=&before=&since=&limit=
//	GET    /api/heatmap?db=&match=&from=&to=&buckets=&top=
//	GET    /api/stream?db=&match=&after=  (server-sent events)
//	GET    /api/status                    (disk usage, whether restore is on)
//	GET    /api/health                    (no auth; 200 once synced, else 503)
//	GET    /api/restore                   ({"enabled": bool})
//	POST   /api/restore/preview           ({"db", "key" or "match", "t" or "pos"})
//	POST   /api/restore                   ({"plan", "restore_token"})
//	POST   /api/session                   (log in: {"token": "..."})
//	GET    /api/session
//	DELETE /api/session
//
// In public mode (SetPublic) GET requests need no auth.
//
// Requests need "Authorization: Bearer <token>" or the session cookie that
// POST /api/session sets (browsers can't add headers to an EventSource).
// Times are RFC 3339; positions are store positions.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/BilalSubhani/chronokey/internal/disk"
	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/restore"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// Server answers history queries.
type Server struct {
	st       *store.Store
	rb       *reconstruct.Rebuilder
	token    string
	log      *slog.Logger
	sessions *sessions

	restorer     *restore.Restorer // nil: restore is off
	restoreToken string

	disk *disk.Monitor // nil: not watched

	synced atomic.Bool // the first sync with the primary has finished

	public  bool          // reads need no login (public demo)
	streams chan struct{} // nil: no limit on live streams
}

// SetPublic lets anyone read without logging in, for a public demo: GET
// requests need no token or session. Anything else still does, and
// restore must stay off. At most maxStreams live streams run at once
// (0: no limit), so idle tabs can't hold every connection.
func (s *Server) SetPublic(maxStreams int) {
	s.public = true
	if maxStreams > 0 {
		s.streams = make(chan struct{}, maxStreams)
	}
}

// WatchDisk adds the disk monitor's status to GET /api/status.
func (s *Server) WatchDisk(m *disk.Monitor) { s.disk = m }

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"restore": s.restorer != nil}
	if s.disk != nil {
		out["disk"] = s.disk.Status()
	}
	writeJSON(w, http.StatusOK, out)
}

// Synced marks the first sync with the primary as done: GET /api/health
// then answers 200.
func (s *Server) Synced() { s.synced.Store(true) }

// health is for load balancers and container health checks. It needs no
// auth and says nothing beyond whether recording has started.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if !s.synced.Load() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "starting"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// New returns a Server. token must not be empty.
func New(st *store.Store, rb *reconstruct.Rebuilder, token string, log *slog.Logger) *Server {
	return &Server{st: st, rb: rb, token: token, log: log, sessions: newSessions()}
}

// Handler returns the HTTP handler for /api/.
func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/keys", s.keys)
	api.HandleFunc("GET /api/keys/{key}/history", s.history)
	api.HandleFunc("GET /api/keys/{key}/at", s.at)
	api.HandleFunc("GET /api/changes", s.changes)
	// Many viewers ask for the same heatmap; it scans every change in its
	// window, so share each answer for a few seconds.
	heatmaps := newShortCache(5*time.Second, 64)
	heatmaps.keys = roundTimes(5 * time.Second)
	api.HandleFunc("GET /api/heatmap", heatmaps.wrap(s.heatmap))
	api.HandleFunc("GET /api/stream", s.stream)
	api.HandleFunc("GET /api/status", s.status)
	api.HandleFunc("GET /api/restore", s.restoreStatus)
	api.HandleFunc("POST /api/restore/preview", s.restorePreview)
	api.HandleFunc("POST /api/restore", s.restoreExecute)
	api.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true, "public": s.public})
	})
	api.HandleFunc("DELETE /api/session", s.logout)
	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint")
	})

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/session", s.login) // these two need no auth
	mux.HandleFunc("GET /api/health", s.health)
	mux.Handle("/api/", s.auth(api))
	return mux
}

// auth accepts the bearer token or a session cookie. Cookie requests that
// change state must come from our own origin (defence against cross-site
// requests in addition to SameSite=Strict).
func (s *Server) auth(next http.Handler) http.Handler {
	want := []byte("Bearer " + s.token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.public && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		if h := r.Header.Get("Authorization"); h != "" {
			if subtle.ConstantTimeCompare([]byte(h), want) != 1 {
				writeError(w, http.StatusUnauthorized, "wrong API token")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if !s.sessions.valid(r) {
			writeError(w, http.StatusUnauthorized, "log in or send an API token")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "cross-origin request refused")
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

	var entries []store.IndexEntry
	switch {
	case q.Get("around") != "":
		// Half the window before the position, the rest from it on.
		pos, err := strconv.ParseInt(q.Get("around"), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad around")
			return
		}
		if entries, err = s.st.HistoryBefore(db, key, pos-1, limit/2); err == nil {
			var after []store.IndexEntry
			after, err = s.st.History(db, key, pos, to, limit-len(entries))
			entries = append(entries, after...)
		}
	case q.Get("latest") == "1":
		entries, err = s.st.HistoryBefore(db, key, to, limit)
	default:
		entries, err = s.st.History(db, key, from, to, limit)
	}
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
	case errors.Is(err, reconstruct.ErrTooLarge):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		s.log.Error("request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error (see server log)")
	}
}

// dbParam reads db; ok is false (and a 400 sent) if it's malformed.
func dbParam(w http.ResponseWriter, q url.Values) (int, bool) {
	db, err := intParam(q.Get("db"), 0)
	if err != nil || db < 0 {
		writeError(w, http.StatusBadRequest, "bad db")
		return 0, false
	}
	return db, true
}

// timeParam reads an RFC 3339 time; empty gives the zero time.
func timeParam(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, s)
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
