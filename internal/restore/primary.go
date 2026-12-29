package restore

import (
	"strconv"
	"strings"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

// primary is what restore needs to know about the primary's version.
type primary struct {
	rdb          int  // RDB version it writes and reads up to; -1 if unknown
	noExpireTime bool // no PEXPIRETIME (before Redis 7.0): use PTTL
}

// expirySlack is how far apart two readings of the same expiry may be.
// PTTL gives the time left, turned into a time here, so it moves by
// the round trip; PEXPIRETIME is exact.
func (p primary) expirySlack() int64 {
	if p.noExpireTime {
		return 1000
	}
	return 0
}

// helloPrimary asks the primary its name and version. HELLO needs no
// permission, so the restore user can always run it. On any failure the
// version is unknown and restore behaves as before.
func helloPrimary(c *repl.Client) primary {
	v, err := c.Do("HELLO", "2")
	if err != nil || v.Kind != repl.Array {
		return primary{rdb: -1}
	}
	var server, version string
	for i := 0; i+1 < len(v.Elems); i += 2 {
		switch string(v.Elems[i].Str) {
		case "server":
			server = string(v.Elems[i+1].Str)
		case "version":
			version = string(v.Elems[i+1].Str)
		}
	}
	return primaryFor(server, version)
}

// primaryFor maps a server name and version to its RDB version.
func primaryFor(server, version string) primary {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return primary{rdb: -1}
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return primary{rdb: -1}
	}
	at := func(ma, mi int) bool { return major > ma || major == ma && minor >= mi }
	// Only versions up to 7.2 / Valkey 8.x are mapped: they are the ones a
	// value may need rewriting for, and their formats are fixed. Newer
	// ones keep changing (Redis 8.12 writes RDB 17), and their shadow runs
	// on the primary's own version, so their values already fit.
	p := primary{rdb: -1, noExpireTime: !at(7, 0)}
	switch {
	case server == "valkey" && at(9, 0), server == "redis" && at(7, 4):
	case server == "valkey" || server == "redis" && at(7, 2):
		p.rdb = 11
	case server == "redis" && at(7, 0):
		p.rdb = 10
	case server == "redis":
		p.rdb = 9
	}
	return p
}
