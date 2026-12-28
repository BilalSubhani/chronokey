package reconstruct

import (
	"strconv"
	"strings"
	"time"
)

// absoluteExpiry rewrites a command that sets a relative expiry ("in 5
// seconds") to the absolute time it meant, counted from at, when the
// command was received.
//
// Since Redis 7.0 primaries replicate expiries as absolute times
// (PEXPIREAT, SET ... PXAT), so this changes nothing for them. Older
// primaries send the command as the client wrote it; replayed later on
// the scratch, its clock would start at the replay instead.
func absoluteExpiry(args []string, at time.Time) []string {
	if len(args) < 3 {
		return args
	}
	base := at.UnixMilli()
	abs := func(n string, unit int64) (string, bool) {
		v, err := strconv.ParseInt(n, 10, 64)
		if err != nil {
			return "", false
		}
		return strconv.FormatInt(base+v*unit, 10), true
	}
	out := append([]string(nil), args...)
	switch strings.ToUpper(args[0]) {
	case "EXPIRE", "PEXPIRE":
		unit := int64(1000)
		if strings.EqualFold(args[0], "PEXPIRE") {
			unit = 1
		}
		if t, ok := abs(args[2], unit); ok {
			out[0], out[2] = "PEXPIREAT", t
		}
	case "SETEX", "PSETEX":
		// SETEX key seconds value
		if len(args) != 4 {
			return args
		}
		unit := int64(1000)
		if strings.EqualFold(args[0], "PSETEX") {
			unit = 1
		}
		if t, ok := abs(args[2], unit); ok {
			out = []string{"SET", args[1], args[3], "PXAT", t}
		}
	case "SET", "GETEX":
		// SET key value [... EX s | PX ms ...]; GETEX key [EX s | PX ms]
		from := 3
		if strings.EqualFold(args[0], "GETEX") {
			from = 2
		}
		for i := from; i+1 < len(out); i++ {
			unit := int64(0)
			switch strings.ToUpper(out[i]) {
			case "EX":
				unit = 1000
			case "PX":
				unit = 1
			}
			if unit == 0 {
				continue
			}
			if t, ok := abs(out[i+1], unit); ok {
				out[i], out[i+1] = "PXAT", t
			}
			break
		}
	case "RESTORE":
		// RESTORE key ttl payload [REPLACE] [ABSTTL] ...: a ttl of 0 means
		// no expiry.
		if len(args) < 4 || args[2] == "0" {
			return args
		}
		for _, a := range args[4:] {
			if strings.EqualFold(a, "ABSTTL") {
				return args
			}
		}
		if t, ok := abs(args[2], 1); ok {
			out[2] = t
			out = append(out, "ABSTTL")
		}
	}
	return out
}
