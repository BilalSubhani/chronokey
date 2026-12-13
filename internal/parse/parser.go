package parse

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Scope says how much of the dataset a change touches.
type Scope string

const (
	ScopeKeys Scope = ""    // only the listed keys
	ScopeDB   Scope = "db"  // every key in DB (FLUSHDB)
	ScopeAll  Scope = "all" // every key in every database (FLUSHALL, SWAPDB)
)

// Change is one write from the replication stream.
type Change struct {
	Offset int64     `json:"offset"` // replication offset just after this command
	Time   time.Time `json:"time"`   // when Chronokey received it
	DB     int       `json:"db"`
	Cmd    string    `json:"cmd"` // upper case, with subcommand: "XGROUP CREATE"
	Keys   []string  `json:"keys,omitempty"`
	Scope  Scope     `json:"scope,omitempty"`
	// TxnID groups the commands of one MULTI/EXEC block. It is the offset
	// just after MULTI, so it is unique; 0 means no transaction.
	TxnID int64 `json:"txn,omitempty"`
	// Unknown is set when the command isn't in the server's command table
	// (for example a module loaded after startup), so keys are unknown.
	Unknown bool `json:"unknown,omitempty"`

	// UnitEnd is the offset after EXEC for a command in a transaction, and
	// the command's own offset otherwise.
	UnitEnd int64 `json:"-"`
	// Replayable is true when the command touches only its one key (see
	// KeyInfo.SelfContained).
	Replayable bool `json:"-"`
	// Args is the full command. It shares memory with the decoded value,
	// which is not reused.
	Args [][]byte `json:"-"`
}

// Parser turns replicated commands into Changes. It is not safe for
// concurrent use.
type Parser struct {
	table *Table
	db    int

	inTxn   bool
	txnID   int64
	pending []Change

	safe   int64
	safeDB int // database selected at the safe offset
}

// NewParser returns a Parser that starts at replication offset start
// (from PSYNC) in database 0.
func NewParser(t *Table, start int64) *Parser {
	return &Parser{table: t, safe: start}
}

// SafeOffset is the offset after the last command that is not inside an
// open transaction. This is the offset to acknowledge and to resume from:
// resuming in the middle of MULTI/EXEC would replay half a transaction
// without its MULTI. Real replicas follow the same rule.
func (p *Parser) SafeOffset() int64 { return p.safe }

// Feed processes one command that ends at replication offset off and
// returns the Changes that are complete. Commands inside MULTI/EXEC are
// held back and returned together at EXEC.
func (p *Parser) Feed(args [][]byte, off int64, now time.Time) ([]Change, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("empty command at offset %d", off)
	}
	name := strings.ToUpper(string(args[0]))

	switch name {
	case "PING", "REPLCONF":
		// Keepalives and replication control; no data change.
		p.advance(off)
		return nil, nil

	case "SELECT":
		if len(args) != 2 {
			return nil, fmt.Errorf("SELECT with %d arguments at offset %d", len(args)-1, off)
		}
		db, err := strconv.Atoi(string(args[1]))
		if err != nil || db < 0 {
			return nil, fmt.Errorf("SELECT %q at offset %d", args[1], off)
		}
		p.db = db
		p.advance(off)
		return nil, nil

	case "MULTI":
		if p.inTxn {
			return nil, fmt.Errorf("nested MULTI at offset %d", off)
		}
		p.inTxn, p.txnID, p.pending = true, off, p.pending[:0]
		return nil, nil

	case "EXEC":
		if !p.inTxn {
			return nil, fmt.Errorf("EXEC without MULTI at offset %d", off)
		}
		out := append([]Change(nil), p.pending...)
		for i := range out {
			out[i].UnitEnd = off
		}
		p.inTxn, p.txnID, p.pending = false, 0, p.pending[:0]
		p.advance(off)
		return out, nil
	}

	c := Change{Offset: off, Time: now, DB: p.db, TxnID: p.txnID, UnitEnd: off, Args: args}
	switch name {
	case "FLUSHDB":
		c.Cmd, c.Scope = name, ScopeDB
	case "FLUSHALL", "SWAPDB":
		c.Cmd, c.Scope = name, ScopeAll
	default:
		ki, ok := p.table.Keys(args)
		c.Cmd, c.Keys, c.Replayable, c.Unknown = ki.Name, ki.Write, ki.SelfContained, !ok
		if !ok {
			c.Cmd = name
		}
	}

	if p.inTxn {
		p.pending = append(p.pending, c)
		return nil, nil
	}
	p.advance(off)
	return []Change{c}, nil
}

func (p *Parser) advance(off int64) {
	if !p.inTxn {
		p.safe, p.safeDB = off, p.db
	}
}

// Resume prepares the parser for a partial resync from SafeOffset, with
// the command table freshly loaded from the primary. It drops an
// unfinished transaction (the primary will send it again from MULTI) and
// restores the database that was selected at the safe offset.
func (p *Parser) Resume(t *Table) {
	p.table = t
	p.db = p.safeDB
	p.inTxn, p.txnID, p.pending = false, 0, p.pending[:0]
}
