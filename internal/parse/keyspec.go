package parse

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

// Table knows, for every command the server has, which arguments are keys
// the command writes. It is built from the server's own COMMAND INFO reply,
// so it is exact for that server version and any loaded modules.
type Table struct {
	cmds map[string]*command
}

type command struct {
	name  string
	specs []keySpec
	subs  map[string]*command // e.g. "create" for XGROUP CREATE
}

// keySpec follows the server's key-spec model: begin_search finds where
// the keys start, find_keys says how many there are.
type keySpec struct {
	write   bool // flags include OW, RW or RM: the key may change
	notKey  bool // flagged not_key: a channel or similar, not a key
	unknown bool // the server can't locate these keys from the spec

	// begin_search: either a fixed index or the argument after a keyword.
	index     int
	keyword   string
	startFrom int

	// find_keys: either a range or a count read from an argument.
	keynum    bool
	lastKey   int // range
	limit     int // range
	keynumIdx int // keynum
	firstKey  int // keynum
	keyStep   int // both
}

// ErrNoKeySpecs is returned by NewTable for servers before Redis 7.0:
// COMMAND INFO with no arguments lists nothing there, and entries have
// no key specs.
var ErrNoKeySpecs = errors.New("the server doesn't publish key specs (Redis before 7.0)")

// NewTable builds a Table from the reply to COMMAND INFO (no arguments).
func NewTable(reply repl.Value) (*Table, error) {
	if reply.Kind != repl.Array {
		return nil, fmt.Errorf("COMMAND INFO: expected array, got %q", reply.Kind)
	}
	if len(reply.Elems) == 0 {
		return nil, ErrNoKeySpecs
	}
	t := &Table{cmds: make(map[string]*command, len(reply.Elems))}
	for _, e := range reply.Elems {
		if e.Null { // unknown names in COMMAND INFO come back as nulls
			continue
		}
		c, err := parseCommand(e)
		if err != nil {
			return nil, err
		}
		t.cmds[c.name] = c
	}
	return t, nil
}

// Each command entry is:
// name, arity, flags, first key, last key, step, ACL categories, tips,
// key specs, subcommands.
func parseCommand(v repl.Value) (*command, error) {
	if v.Kind == repl.Array && len(v.Elems) >= 6 && len(v.Elems) < 10 {
		return nil, ErrNoKeySpecs
	}
	if v.Kind != repl.Array || len(v.Elems) < 10 {
		return nil, fmt.Errorf("COMMAND INFO: malformed entry %+v", v)
	}
	name := strings.ToLower(string(v.Elems[0].Str))
	c := &command{name: name}
	for _, s := range v.Elems[8].Elems {
		ks, err := parseKeySpec(s)
		if err != nil {
			return nil, fmt.Errorf("COMMAND INFO %s: %w", name, err)
		}
		c.specs = append(c.specs, ks)
	}
	for _, sv := range v.Elems[9].Elems {
		sub, err := parseCommand(sv)
		if err != nil {
			return nil, err
		}
		if c.subs == nil {
			c.subs = make(map[string]*command)
		}
		// Subcommand names come as "xgroup|create".
		_, short, _ := strings.Cut(sub.name, "|")
		c.subs[short] = sub
	}
	return c, nil
}

func parseKeySpec(v repl.Value) (keySpec, error) {
	var ks keySpec
	m := pairs(v)
	for _, f := range m["flags"].Elems {
		switch strings.ToUpper(string(f.Str)) {
		case "OW", "RW", "RM":
			ks.write = true
		case "NOT_KEY":
			ks.notKey = true
		}
	}

	bs := pairs(m["begin_search"])
	bsSpec := pairs(bs["spec"])
	switch string(bs["type"].Str) {
	case "index":
		ks.index = int(bsSpec["index"].Int)
	case "keyword":
		ks.keyword = strings.ToLower(string(bsSpec["keyword"].Str))
		ks.startFrom = int(bsSpec["startfrom"].Int)
	default:
		// "unknown": the server itself can't find these keys from key specs.
		ks.write, ks.unknown = false, true
		return ks, nil
	}

	fk := pairs(m["find_keys"])
	fkSpec := pairs(fk["spec"])
	switch string(fk["type"].Str) {
	case "range":
		ks.lastKey = int(fkSpec["lastkey"].Int)
		ks.keyStep = int(fkSpec["keystep"].Int)
		ks.limit = int(fkSpec["limit"].Int)
	case "keynum":
		ks.keynum = true
		ks.keynumIdx = int(fkSpec["keynumidx"].Int)
		ks.firstKey = int(fkSpec["firstkey"].Int)
		ks.keyStep = int(fkSpec["keystep"].Int)
	default:
		ks.write, ks.unknown = false, true
		return ks, nil
	}
	if ks.keyStep < 1 {
		return ks, fmt.Errorf("key step %d", ks.keyStep)
	}
	return ks, nil
}

// pairs turns a flat [name, value, name, value, ...] array into a map.
func pairs(v repl.Value) map[string]repl.Value {
	m := make(map[string]repl.Value, len(v.Elems)/2)
	for i := 0; i+1 < len(v.Elems); i += 2 {
		m[string(v.Elems[i].Str)] = v.Elems[i+1]
	}
	return m
}

// Lookup returns the command for args, descending into a subcommand
// (XGROUP CREATE) when the command has them. ok is false for unknown commands.
func (t *Table) lookup(args [][]byte) (c *command, name string, ok bool) {
	if len(args) == 0 {
		return nil, "", false
	}
	c, ok = t.cmds[strings.ToLower(string(args[0]))]
	if !ok {
		return nil, "", false
	}
	name = strings.ToUpper(c.name)
	if c.subs != nil && len(args) > 1 {
		if sub, ok := c.subs[strings.ToLower(string(args[1]))]; ok {
			return sub, name + " " + strings.ToUpper(string(args[1])), true
		}
	}
	return c, name, true
}

// WriteKeys returns the keys args may change, following the same
// algorithm the server uses to find keys from key specs.
func (t *Table) WriteKeys(args [][]byte) (keys []string, name string, ok bool) {
	ki, ok := t.Keys(args)
	return ki.Write, ki.Name, ok
}

// KeyInfo describes the keys of one command.
type KeyInfo struct {
	Name  string   // upper case, with subcommand
	Write []string // keys the command may change
	// SelfContained is true when the command names exactly one key, which
	// it may change, and nothing else: replaying it alone on that key
	// gives the same result. SINTERSTORE dst a b is not (it reads a and b).
	SelfContained bool
}

// Keys returns the key information for args. ok is false for commands
// the server didn't list.
func (t *Table) Keys(args [][]byte) (KeyInfo, bool) {
	c, name, ok := t.lookup(args)
	if !ok {
		return KeyInfo{}, false
	}
	ki := KeyInfo{Name: name}
	argc := len(args)
	all := map[string]bool{}
	unknown := false
	for _, ks := range c.specs {
		if ks.notKey {
			continue
		}
		if ks.unknown {
			unknown = true
			continue
		}
		first, last, step, found := ks.bounds(args)
		if !found {
			continue
		}
		for i := first; i <= last && i < argc; i += step {
			k := string(args[i])
			all[k] = true
			if ks.write {
				ki.Write = append(ki.Write, k)
			}
		}
	}
	ki.SelfContained = !unknown && len(all) == 1 && len(ki.Write) >= 1
	return ki, true
}

// bounds returns the index of the first and last key and the step.
// found is false if the keyword isn't present or the arguments don't fit.
func (ks keySpec) bounds(args [][]byte) (first, last, step int, found bool) {
	argc := len(args)

	if ks.keyword == "" {
		first = ks.index
	} else {
		kw := []byte(ks.keyword)
		i, end, dir := ks.startFrom, argc, 1
		if ks.startFrom < 0 {
			i, end, dir = argc+ks.startFrom, 0, -1
		}
		for ; i != end && i > 0 && i < argc; i += dir {
			if bytes.EqualFold(args[i], kw) {
				first = i + 1
				break
			}
		}
		if first == 0 {
			return 0, 0, 0, false
		}
	}
	if first <= 0 || first >= argc {
		return 0, 0, 0, false
	}

	if ks.keynum {
		idx := first + ks.keynumIdx
		if idx >= argc {
			return 0, 0, 0, false
		}
		n, err := strconv.Atoi(string(args[idx]))
		if err != nil || n < 0 {
			return 0, 0, 0, false
		}
		first += ks.firstKey
		return first, first + (n-1)*ks.keyStep, ks.keyStep, n > 0
	}

	switch {
	case ks.lastKey >= 0:
		last = first + ks.lastKey
	case ks.limit <= 1:
		last = argc + ks.lastKey // -1 means the last argument
	default:
		last = first + (argc-first)/ks.limit + ks.lastKey
	}
	return first, last, ks.keyStep, true
}
