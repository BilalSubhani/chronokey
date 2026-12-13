package reconstruct

import (
	"fmt"
	"sort"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

// ZMember is one sorted-set member.
type ZMember struct {
	Member string `json:"member"`
	Score  string `json:"score"`
}

// StreamEntry is one stream entry.
type StreamEntry struct {
	ID     string            `json:"id"`
	Fields map[string]string `json:"fields"`
}

// render reads the key from the scratch instance in a readable form.
//
//	string -> string
//	list   -> []string (in order)
//	set    -> []string (sorted)
//	hash   -> map[string]string
//	zset   -> []ZMember (by score)
//	stream -> []StreamEntry
func render(c *repl.Client, key, typ string) (any, error) {
	var cmd []string
	switch typ {
	case "string":
		cmd = []string{"GET", key}
	case "list":
		cmd = []string{"LRANGE", key, "0", "-1"}
	case "set":
		cmd = []string{"SMEMBERS", key}
	case "hash":
		cmd = []string{"HGETALL", key}
	case "zset":
		cmd = []string{"ZRANGE", key, "0", "-1", "WITHSCORES"}
	case "stream":
		cmd = []string{"XRANGE", key, "-", "+"}
	default:
		return nil, nil // module types: DUMP payload only
	}
	v, err := c.Do(cmd...)
	if err != nil {
		return nil, fmt.Errorf("reading %s value: %w", typ, err)
	}
	switch typ {
	case "string":
		return string(v.Str), nil
	case "list":
		return strs(v), nil
	case "set":
		s := strs(v)
		sort.Strings(s)
		return s, nil
	case "hash":
		return pairs(strs(v)), nil
	case "zset":
		s := strs(v)
		out := make([]ZMember, 0, len(s)/2)
		for i := 0; i+1 < len(s); i += 2 {
			out = append(out, ZMember{Member: s[i], Score: s[i+1]})
		}
		return out, nil
	default: // stream
		out := make([]StreamEntry, 0, len(v.Elems))
		for _, e := range v.Elems {
			if len(e.Elems) != 2 {
				continue
			}
			out = append(out, StreamEntry{ID: string(e.Elems[0].Str), Fields: pairs(strs(e.Elems[1]))})
		}
		return out, nil
	}
}

func strs(v repl.Value) []string {
	out := make([]string, len(v.Elems))
	for i, e := range v.Elems {
		out[i] = string(e.Str)
	}
	return out
}

func pairs(s []string) map[string]string {
	m := make(map[string]string, len(s)/2)
	for i := 0; i+1 < len(s); i += 2 {
		m[s[i]] = s[i+1]
	}
	return m
}
