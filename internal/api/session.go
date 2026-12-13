package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	sessionCookie = "chronokey_session"
	sessionTTL    = 7 * 24 * time.Hour
	maxSessions   = 1000
)

// sessions holds browser logins in memory: a restart logs everyone out,
// which is acceptable for a self-hosted tool and needs no storage.
type sessions struct {
	mu sync.Mutex
	m  map[string]time.Time // id -> expiry
}

func newSessions() *sessions { return &sessions{m: map[string]time.Time{}} }

func (ss *sessions) create() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails (crypto/rand panics instead)
	id := hex.EncodeToString(b)
	now := time.Now()
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for k, exp := range ss.m {
		if now.After(exp) {
			delete(ss.m, k)
		}
	}
	if len(ss.m) >= maxSessions { // drop the one closest to expiry
		var oldest string
		for k, exp := range ss.m {
			if oldest == "" || exp.Before(ss.m[oldest]) {
				oldest = k
			}
		}
		delete(ss.m, oldest)
	}
	ss.m[id] = now.Add(sessionTTL)
	return id
}

func (ss *sessions) valid(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	exp, ok := ss.m[c.Value]
	return ok && time.Now().Before(exp)
}

func (ss *sessions) remove(r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		ss.mu.Lock()
		delete(ss.m, c.Value)
		ss.mu.Unlock()
	}
}

// login exchanges the API token for a session cookie.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeError(w, http.StatusForbidden, "cross-origin request refused")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, `send {"token": "..."}`)
		return
	}
	if subtle.ConstantTimeCompare([]byte(body.Token), []byte(s.token)) != 1 {
		s.log.Warn("failed login", "remote", r.RemoteAddr)
		writeError(w, http.StatusUnauthorized, "wrong token")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: s.sessions.create(), Path: "/api/",
		MaxAge: int(sessionTTL / time.Second), HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: secure(r),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.sessions.remove(r)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/api/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secure(r)})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

// secure reports whether the browser reached us over HTTPS, directly or
// through a reverse proxy such as Caddy. The header only decides the
// cookie's Secure flag, so a forged one can't grant access.
func secure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// sameOrigin reports whether a browser request came from a page we
// served. Browsers always send Origin on POST and DELETE; non-browser
// clients that send none are allowed (they carry no ambient cookies).
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return r.Header.Get("Sec-Fetch-Site") == "" || r.Header.Get("Sec-Fetch-Site") == "same-origin"
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}
