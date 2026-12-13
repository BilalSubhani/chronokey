package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/restore"
)

// EnableRestore turns on the restore endpoints. Executing a plan needs
// token as well as API access.
func (s *Server) EnableRestore(r *restore.Restorer, token string) {
	s.restorer, s.restoreToken = r, token
}

type previewRequest struct {
	DB    int    `json:"db"`
	Key   string `json:"key"`
	Match string `json:"match"`
	T     string `json:"t"`   // RFC 3339 time, or
	Pos   *int64 `json:"pos"` // a store position
}

// PlanJSON is a previewed restore.
type PlanJSON struct {
	ID       string                 `json:"id"`
	DB       int                    `json:"db"`
	Position int64                  `json:"position"`
	Time     time.Time              `json:"time"`
	Expires  time.Time              `json:"expires"`
	Counts   map[restore.Action]int `json:"counts"`
	Items    []PlanItem             `json:"items"`
}

// PlanItem is one key in a plan. Values carry no DUMP payload.
type PlanItem struct {
	Key     string         `json:"key"`
	Action  restore.Action `json:"action"`
	Reason  string         `json:"reason,omitempty"`
	Current *ValueJSON     `json:"current"`
	Target  *ValueJSON     `json:"target"`
}

func (s *Server) restoreStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": s.restorer != nil})
}

func (s *Server) restorePreview(w http.ResponseWriter, r *http.Request) {
	if !s.restoreOn(w) {
		return
	}
	var req previewRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.DB < 0 {
		writeError(w, http.StatusBadRequest, "bad db")
		return
	}
	var pos int64
	switch {
	case req.Pos != nil:
		pos = *req.Pos
	case req.T != "":
		t, err := time.Parse(time.RFC3339Nano, req.T)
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
	p, err := s.restorer.Preview(r.Context(), restore.Request{DB: req.DB, Key: req.Key, Match: req.Match, Position: pos})
	if err != nil {
		s.restoreFail(w, err)
		return
	}
	out := PlanJSON{ID: p.ID, DB: p.DB, Position: p.Position, Time: p.Time, Expires: p.Expires,
		Counts: p.Counts(), Items: make([]PlanItem, len(p.Items))}
	for i, it := range p.Items {
		out.Items[i] = PlanItem{Key: it.Key, Action: it.Action, Reason: it.Reason,
			Current: noDump(it.Current), Target: noDump(it.Target)}
	}
	writeJSON(w, http.StatusOK, out)
}

func noDump(v *reconstruct.Value) *ValueJSON {
	if v == nil {
		return nil
	}
	j := toJSON(*v)
	j.Dump = nil
	return j
}

func (s *Server) restoreExecute(w http.ResponseWriter, r *http.Request) {
	if !s.restoreOn(w) {
		return
	}
	var req struct {
		Plan         string `json:"plan"`
		RestoreToken string `json:"restore_token"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.RestoreToken), []byte(s.restoreToken)) != 1 {
		s.log.Warn("restore refused: wrong restore token", "remote", r.RemoteAddr)
		writeError(w, http.StatusForbidden, "wrong restore token")
		return
	}
	res, err := s.restorer.Execute(r.Context(), req.Plan)
	if err != nil {
		s.restoreFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"restored": nonNil(res.Restored), "deleted": nonNil(res.Deleted), "failed": res.Failed,
	})
}

func (s *Server) restoreOn(w http.ResponseWriter) bool {
	if s.restorer == nil {
		writeError(w, http.StatusForbidden, "restore is off: start the server with -restore")
		return false
	}
	return true
}

func (s *Server) restoreFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, restore.ErrNoPlan):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, restore.ErrChanged):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, restore.ErrTooMany), errors.Is(err, restore.ErrTooLarge),
		errors.Is(err, restore.ErrNoKeys), errors.Is(err, restore.ErrVersion),
		errors.Is(err, restore.ErrBadRequest):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, restore.ErrPrimary):
		// The admin needs these (wrong password, missing permission).
		s.log.Error("restore failed", "err", err)
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		s.fail(w, err)
	}
}

// readJSON decodes a small JSON body; ok is false (and a 400 sent) if it
// is malformed.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
		return false
	}
	return true
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
