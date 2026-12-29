package capture

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

// server is a name and version from HELLO.
type server struct {
	name         string // "redis" or "valkey"
	major, minor int
	version      string
}

// hello asks a server its name and version. HELLO needs no permission.
// ok is false if the server didn't say.
func hello(do func(...string) (repl.Value, error)) (s server, ok bool) {
	v, err := do("HELLO", "2")
	if err != nil || v.Kind != repl.Array {
		return server{}, false
	}
	for i := 0; i+1 < len(v.Elems); i += 2 {
		switch string(v.Elems[i].Str) {
		case "server":
			s.name = string(v.Elems[i+1].Str)
		case "version":
			s.version = string(v.Elems[i+1].Str)
		}
	}
	parts := strings.SplitN(s.version, ".", 3)
	if len(parts) < 2 {
		return server{}, false
	}
	var e1, e2 error
	s.major, e1 = strconv.Atoi(parts[0])
	s.minor, e2 = strconv.Atoi(parts[1])
	return s, e1 == nil && e2 == nil && s.name != ""
}

func (s server) atLeast(major, minor int) bool {
	return s.major > major || s.major == major && s.minor >= minor
}

// newFormat is true for servers whose snapshots only the same server, at
// the same version or later, can load: Redis 7.4+ (RDB 12 and up) and
// Valkey 9+ (RDB 80 and up).
func (s server) newFormat() bool {
	return s.name == "redis" && s.atLeast(7, 4) || s.name == "valkey" && s.atLeast(9, 0)
}

// oldRDB is the RDB version of a server without newFormat.
func (s server) oldRDB() int {
	switch {
	case s.name == "valkey" || s.atLeast(7, 2):
		return 11
	case s.atLeast(7, 0):
		return 10
	}
	return 9
}

// shadowCanLoad reports whether shadow can load snapshots from primary.
func shadowCanLoad(primary, shadow server) bool {
	if primary.newFormat() {
		return shadow.name == primary.name && shadow.atLeast(primary.major, primary.minor)
	}
	return shadow.newFormat() || shadow.oldRDB() >= primary.oldRDB()
}

// checkShadow stops early, with a clear message, when the shadow can't
// load the primary's snapshots: it would fail every full sync and
// Chronokey would reconnect forever. If either server doesn't say its
// version, the check passes.
func checkShadow(ctx context.Context, cfg ShadowConfig, rp *repl.Replica) error {
	p, ok := hello(rp.Do)
	if !ok {
		return nil
	}
	c, err := repl.DialClient(ctx, cfg.Addr, cfg.User, cfg.Password)
	if err != nil {
		return fmt.Errorf("%w: %w", errShadowLost, err)
	}
	defer c.Close()
	s, ok := hello(c.Do)
	if !ok || shadowCanLoad(p, s) {
		return nil
	}
	return errStop{fmt.Errorf("the shadow (%s %s) can't load snapshots from the primary (%s %s): run the shadow on the primary's image and version or later",
		s.name, s.version, p.name, p.version)}
}
