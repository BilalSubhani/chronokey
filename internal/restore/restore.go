// Package restore puts keys on the primary back to their value at an
// earlier moment, in two steps: Preview builds a plan showing what would
// change, and Execute applies it in one transaction, only if none of the
// keys changed since the preview. See docs/decisions/0018-restore.md.
package restore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/BilalSubhani/chronokey/internal/dumpfmt"
	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

const (
	// MaxKeys is the most keys one plan may cover.
	MaxKeys = 1000
	// MaxBytes caps the total size of the values one plan writes.
	MaxBytes = 64 << 20
	// PlanTTL is how long a preview can be executed.
	PlanTTL = 10 * time.Minute
	// maxPlans is how many open previews are kept; the oldest goes first.
	maxPlans = 20
)

var (
	ErrNoPlan   = errors.New("no such preview (it expired, was used, or the server restarted): preview again")
	ErrChanged  = errors.New("keys changed since the preview: preview again")
	ErrTooMany  = fmt.Errorf("more than %d keys match: narrow the pattern", MaxKeys)
	ErrTooLarge = fmt.Errorf("the values to restore are larger than %d MB", MaxBytes>>20)
	ErrNoKeys   = errors.New("no recorded keys match")
	ErrVersion  = errors.New("the primary can't load these values")
	// ErrBadRequest wraps a malformed request.
	ErrBadRequest = errors.New("bad request")
	// ErrPrimary wraps errors from the primary: unreachable, wrong restore
	// password, missing ACL permissions.
	ErrPrimary = errors.New("primary")
)

// Config says how to reach the primary for writing.
type Config struct {
	Addr, User, Password string
}

// Restorer previews and executes restores. It is safe for concurrent use.
type Restorer struct {
	cfg Config
	st  *store.Store
	rb  *reconstruct.Rebuilder
	log *slog.Logger
	now func() time.Time

	mu    sync.Mutex
	plans map[string]*Plan
	// run serialises Execute: one restore at a time.
	run sync.Mutex
}

// New returns a Restorer.
func New(cfg Config, st *store.Store, rb *reconstruct.Rebuilder, log *slog.Logger) *Restorer {
	return &Restorer{cfg: cfg, st: st, rb: rb, log: log, now: time.Now, plans: map[string]*Plan{}}
}

// Request asks for a preview: one key, or every recorded key in DB whose
// name matches Match, at store position Position.
type Request struct {
	DB       int
	Key      string
	Match    string
	Position int64
}

// Action is what a plan does to one key.
type Action string

const (
	Restore Action = "restore" // write the old value
	Delete  Action = "delete"  // the key didn't exist then (or has expired since)
	None    Action = "none"    // it already has that value
	Skip    Action = "skip"    // its value then isn't known
)

// Item is one key in a plan.
type Item struct {
	Key     string
	Action  Action
	Reason  string             // why, for None, Skip and some Deletes
	Current *reconstruct.Value // nil if the key doesn't exist now
	Target  *reconstruct.Value // the value at the moment; nil for Skip

	seen    fingerprint // the current value, checked again before writing
	payload []byte      // Target.Dump in the primary's RDB version
}

// Plan is a previewed restore.
type Plan struct {
	ID       string
	DB       int
	Position int64
	Time     time.Time // when Position was received
	Expires  time.Time
	Items    []Item
}

// Counts returns how many items have each action.
func (p *Plan) Counts() map[Action]int {
	c := map[Action]int{}
	for _, it := range p.Items {
		c[it.Action]++
	}
	return c
}

// Preview builds a plan. Nothing is written.
func (r *Restorer) Preview(ctx context.Context, req Request) (*Plan, error) {
	keys, err := r.keys(req)
	if err != nil {
		return nil, err
	}
	p := &Plan{DB: req.DB, Position: req.Position, Items: make([]Item, len(keys))}
	for i, k := range keys {
		p.Items[i].Key = k
	}

	// The value at the moment, from history.
	for i := range p.Items {
		it := &p.Items[i]
		v, err := r.rb.At(ctx, req.DB, it.Key, req.Position)
		if errors.Is(err, reconstruct.ErrNoHistory) || errors.Is(err, reconstruct.ErrInterrupted) ||
			errors.Is(err, reconstruct.ErrTooLarge) {
			it.Action, it.Reason = Skip, err.Error()
			continue
		}
		if err != nil {
			return nil, err
		}
		it.Target = &v
		p.Time = v.Time
	}

	// The value now, from the primary.
	c, prim, err := r.dial(ctx, req.DB)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	cur, err := readCurrent(c, keys, prim)
	if err != nil {
		return nil, err
	}
	primaryVersion := prim.rdb
	if primaryVersion < 0 { // HELLO didn't say: go by the values there now
		for _, d := range cur {
			if d.dump != nil {
				primaryVersion = max(primaryVersion, dumpfmt.Version(d.dump))
			}
		}
	}

	now := r.now().UnixMilli()
	size := 0
	for i := range p.Items {
		it := &p.Items[i]
		it.seen = cur[i].fingerprint()
		if cur[i].dump != nil {
			v, err := r.rb.Render(ctx, it.Key, cur[i].dump, cur[i].expireAt)
			if err != nil {
				return nil, fmt.Errorf("reading the current value of %q: %w", it.Key, err)
			}
			it.Current = &v
		}
		if it.Action == Skip {
			continue
		}
		decide(it, now, prim.expirySlack())
		if it.Action == Restore {
			// Values come from the shadow (Valkey 8.1); an older primary
			// gets them rewritten in its own RDB version.
			it.payload = it.Target.Dump
			if v := dumpfmt.Version(it.payload); primaryVersion >= 0 && v > primaryVersion {
				if it.payload, err = dumpfmt.Downgrade(it.payload, primaryVersion); err != nil {
					return nil, fmt.Errorf("%w: %q is in RDB format %d and the primary reads up to %d: %w", ErrVersion, it.Key, v, primaryVersion, err)
				}
			}
			size += len(it.payload)
		}
	}
	if size > MaxBytes {
		return nil, ErrTooLarge
	}

	id := make([]byte, 16)
	rand.Read(id)
	p.ID = hex.EncodeToString(id)
	p.Expires = r.now().Add(PlanTTL)
	r.keep(p)
	return p, nil
}

// decide sets the action for an item whose target value is known. now is
// Unix ms.
// slack is how far apart the current and target expiry may be and still
// count as the same (see primary.expirySlack).
func decide(it *Item, now, slack int64) {
	t, c := it.Target, it.Current
	switch {
	case !t.Exists && c == nil:
		it.Action, it.Reason = None, "already absent"
	case !t.Exists:
		it.Action = Delete
	case t.ExpireAt >= 0 && t.ExpireAt <= now:
		// RESTORE would create nothing: the key has expired since.
		if c == nil {
			it.Action, it.Reason = None, "its expiry time has passed since"
		} else {
			it.Action, it.Reason = Delete, "its expiry time has passed since"
		}
	case c != nil && c.Type == t.Type && sameExpiry(c.ExpireAt, t.ExpireAt, slack) && reflect.DeepEqual(c.Data, t.Data) && t.Data != nil:
		it.Action, it.Reason = None, "already has that value"
	default:
		it.Action = Restore
	}
}

// keys lists the keys a request covers.
func (r *Restorer) keys(req Request) ([]string, error) {
	switch {
	case req.Key != "" && req.Match != "":
		return nil, fmt.Errorf("%w: give a key or a pattern, not both", ErrBadRequest)
	case req.Key != "":
		return []string{req.Key}, nil
	case req.Match == "":
		return nil, fmt.Errorf("%w: give a key or a pattern", ErrBadRequest)
	}
	var keys []string
	after := ""
	for {
		ks, scanned, more, err := r.st.Keys(req.DB, req.Match, after, 500, 100_000)
		if err != nil {
			return nil, err
		}
		for _, k := range ks {
			keys = append(keys, k.Key)
		}
		if len(keys) > MaxKeys {
			return nil, ErrTooMany
		}
		if !more {
			break
		}
		if after = scanned; len(ks) > 0 {
			after = ks[len(ks)-1].Key
		}
	}
	if len(keys) == 0 {
		return nil, ErrNoKeys
	}
	return keys, nil
}

// Result says what Execute did.
type Result struct {
	Restored []string
	Deleted  []string
	// Failed lists keys the primary refused inside the transaction (the
	// others in it were still written; see the ADR).
	Failed map[string]string
}

// Execute applies a plan once. It writes nothing if any key in the plan
// changed since the preview.
func (r *Restorer) Execute(ctx context.Context, id string) (Result, error) {
	r.run.Lock()
	defer r.run.Unlock()
	p := r.take(id)
	if p == nil {
		return Result{}, ErrNoPlan
	}

	var watched []int
	for i, it := range p.Items {
		if it.Action != Skip {
			watched = append(watched, i)
		}
	}
	var res Result
	if len(watched) == 0 {
		return res, nil
	}
	c, prim, err := r.dial(ctx, p.DB)
	if err != nil {
		return res, err
	}
	defer c.Close()

	keys := make([]string, len(watched))
	for i, j := range watched {
		keys[i] = p.Items[j].Key
	}
	if _, err := c.Do(append([]string{"WATCH"}, keys...)...); err != nil {
		return res, fmt.Errorf("%w: %w", ErrPrimary, err)
	}
	cur, err := readCurrent(c, keys, prim)
	if err != nil {
		return res, err
	}
	var changed []string
	for i, j := range watched {
		if !cur[i].fingerprint().same(p.Items[j].seen, prim.expirySlack()) {
			changed = append(changed, keys[i])
		}
	}
	if len(changed) > 0 {
		c.Do("UNWATCH")
		return res, fmt.Errorf("%w (%s)", ErrChanged, list(changed))
	}

	cmds := [][]string{{"MULTI"}}
	var written []int
	for _, j := range watched {
		it := p.Items[j]
		switch it.Action {
		case Restore:
			ttl, abs := "0", []string{"REPLACE"}
			if it.Target.ExpireAt >= 0 {
				ttl, abs = strconv.FormatInt(it.Target.ExpireAt, 10), []string{"REPLACE", "ABSTTL"}
			}
			cmds = append(cmds, append([]string{"RESTORE", it.Key, ttl, string(it.payload)}, abs...))
		case Delete:
			cmds = append(cmds, []string{"DEL", it.Key})
		default:
			continue
		}
		written = append(written, j)
	}
	if len(written) == 0 {
		c.Do("UNWATCH")
		return res, nil
	}
	cmds = append(cmds, []string{"EXEC"})
	replies, err := c.Pipeline(cmds)
	if err != nil {
		return res, fmt.Errorf("%w: %w", ErrPrimary, err)
	}
	exec := replies[len(replies)-1]
	switch {
	case exec.Kind == repl.Error:
		// A command was refused while queueing (an ACL rule, say): the
		// server discarded the whole transaction.
		for _, v := range replies[1 : len(replies)-1] {
			if v.Kind == repl.Error {
				return res, fmt.Errorf("%w refused the restore, nothing was written: %s", ErrPrimary, v.Str)
			}
		}
		return res, fmt.Errorf("%w refused the restore, nothing was written: %s", ErrPrimary, exec.Str)
	case exec.Null:
		return res, ErrChanged // a watched key changed after the check
	}
	for i, j := range written {
		it := p.Items[j]
		if v := exec.Elems[i]; v.Kind == repl.Error {
			if res.Failed == nil {
				res.Failed = map[string]string{}
			}
			res.Failed[it.Key] = string(v.Str)
			continue
		}
		if it.Action == Restore {
			res.Restored = append(res.Restored, it.Key)
		} else {
			res.Deleted = append(res.Deleted, it.Key)
		}
	}
	r.log.Warn("restore executed", "plan", p.ID, "db", p.DB, "position", p.Position, "time", p.Time,
		"restored", len(res.Restored), "deleted", len(res.Deleted), "failed", len(res.Failed))
	return res, nil
}

func (r *Restorer) dial(ctx context.Context, db int) (*repl.Client, primary, error) {
	c, err := repl.DialClient(ctx, r.cfg.Addr, r.cfg.User, r.cfg.Password)
	if err != nil {
		return nil, primary{}, fmt.Errorf("%w (restore user): %w", ErrPrimary, err)
	}
	if db != 0 {
		if _, err := c.Do("SELECT", strconv.Itoa(db)); err != nil {
			c.Close()
			return nil, primary{}, fmt.Errorf("%w: %w", ErrPrimary, err)
		}
	}
	return c, helloPrimary(c), nil
}

// current is a key's value on the primary: its DUMP payload (nil if it
// doesn't exist) and expiry (absolute Unix ms, -1 for none).
type current struct {
	dump     []byte
	expireAt int64
}

// sameExpiry compares two expiry times (-1: none), allowing slack ms.
func sameExpiry(a, b, slack int64) bool {
	d := a - b
	return (a < 0) == (b < 0) && d <= slack && -d <= slack
}

// fingerprint identifies a current value, to notice it changing between
// the preview and the restore.
type fingerprint struct {
	exists   bool
	dump     [32]byte
	expireAt int64
}

func (c current) fingerprint() fingerprint {
	if c.dump == nil {
		return fingerprint{expireAt: -1}
	}
	return fingerprint{exists: true, dump: sha256.Sum256(c.dump), expireAt: c.expireAt}
}

// same compares two fingerprints, letting expiry times differ by up to
// slack milliseconds.
func (f fingerprint) same(g fingerprint, slack int64) bool {
	return f.exists == g.exists && f.dump == g.dump && sameExpiry(f.expireAt, g.expireAt, slack)
}

func readCurrent(c *repl.Client, keys []string, prim primary) ([]current, error) {
	expiry := "PEXPIRETIME"
	if prim.noExpireTime {
		expiry = "PTTL"
	}
	now := time.Now().UnixMilli()
	cmds := make([][]string, 0, 2*len(keys))
	for _, k := range keys {
		cmds = append(cmds, []string{"DUMP", k}, []string{expiry, k})
	}
	replies, err := c.Pipeline(cmds)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPrimary, err)
	}
	out := make([]current, len(keys))
	for i := range keys {
		d, e := replies[2*i], replies[2*i+1]
		for _, v := range []repl.Value{d, e} {
			if v.Kind == repl.Error {
				return nil, fmt.Errorf("%w: %s", ErrPrimary, v.Str)
			}
		}
		out[i] = current{expireAt: -1}
		if !d.Null {
			out[i].dump = d.Str
			switch {
			case e.Int < 0:
			case prim.noExpireTime: // PTTL: milliseconds left
				out[i].expireAt = now + e.Int
			default:
				out[i].expireAt = e.Int
			}
		}
	}
	return out, nil
}

func (r *Restorer) keep(p *Plan) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var oldest *Plan
	for id, q := range r.plans {
		if now.After(q.Expires) {
			delete(r.plans, id)
		} else if oldest == nil || q.Expires.Before(oldest.Expires) {
			oldest = q
		}
	}
	if len(r.plans) >= maxPlans && oldest != nil {
		delete(r.plans, oldest.ID)
	}
	r.plans[p.ID] = p
}

// take removes and returns a live plan, or nil.
func (r *Restorer) take(id string) *Plan {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.plans[id]
	delete(r.plans, id)
	if p == nil || r.now().After(p.Expires) {
		return nil
	}
	return p
}

func list(keys []string) string {
	const show = 5
	s := ""
	for i, k := range keys {
		if i == show {
			return s + fmt.Sprintf(" and %d more", len(keys)-show)
		}
		if i > 0 {
			s += ", "
		}
		s += strconv.Quote(k)
	}
	return s
}
