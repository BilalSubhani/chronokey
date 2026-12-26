package main

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"
)

// product is one item in the fake shop's catalogue.
type product struct {
	sku   string
	name  string
	price int // cents
}

var catalogue = []product{
	{"kb-75", "75% mechanical keyboard", 12900},
	{"kb-tkl", "Tenkeyless keyboard", 9900},
	{"sw-brown", "Tactile switches (90)", 3400},
	{"sw-red", "Linear switches (90)", 3200},
	{"cap-pbt", "PBT keycap set", 5900},
	{"cable-coil", "Coiled USB-C cable", 2900},
	{"mouse-light", "Lightweight mouse", 6900},
	{"pad-xl", "XL desk mat", 2400},
	{"stand-alu", "Aluminium laptop stand", 4900},
	{"hub-7", "7-port USB hub", 3900},
	{"mic-usb", "USB microphone", 8900},
	{"cam-1080", "1080p webcam", 5900},
	{"lamp-bar", "Monitor light bar", 4500},
	{"head-oe", "Open-back headphones", 14900},
	{"dac-mini", "Mini USB DAC", 6900},
	{"arm-mon", "Monitor arm", 11900},
	{"chair-mesh", "Mesh office chair", 32900},
	{"rest-wood", "Walnut wrist rest", 3900},
	{"tool-puller", "Keycap and switch puller", 900},
	{"lube-kit", "Switch lube kit", 1900},
}

var pages = []string{"/", "/search", "/cart", "/checkout", "/account", "/product", "/product", "/product"}

// shop turns random shopper activity into Valkey commands. It keeps a
// little state (who has what in their cart) so the history looks like a
// real store: carts fill up, then empty at checkout as stock goes down.
type shop struct {
	rng      *rand.Rand
	now      func() time.Time
	shoppers int
	carts    map[int]map[string]int // shopper -> sku -> quantity
	orders   int
	ready    bool // the catalogue has been written
}

func newShop(seed uint64, shoppers int, now func() time.Time) *shop {
	return &shop{
		rng:      rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		now:      now,
		shoppers: shoppers,
		carts:    map[int]map[string]int{},
	}
}

// setup returns the commands that create the catalogue and stock.
func (s *shop) setup() [][]string {
	var cmds [][]string
	for _, p := range catalogue {
		cmds = append(cmds,
			[]string{"HSET", "product:" + p.sku, "name", p.name, "price", strconv.Itoa(p.price)},
			[]string{"SET", "stock:" + p.sku, strconv.Itoa(40 + s.rng.IntN(60))},
		)
	}
	cmds = append(cmds, []string{"SET", "config:checkout", `{"new_flow":false,"free_shipping_over":5000}`})
	return cmds
}

// action is one weighted kind of shopper activity.
type action struct {
	weight int
	run    func(s *shop) [][]string
}

var actions = []action{
	{30, (*shop).browse},
	{18, (*shop).rateLimit},
	{16, (*shop).addToCart},
	{6, (*shop).removeFromCart},
	{6, (*shop).wishlist},
	{5, (*shop).checkout},
	{1, (*shop).restock},
	{1, (*shop).changePrice},
}

var totalWeight = func() int {
	n := 0
	for _, a := range actions {
		n += a.weight
	}
	return n
}()

// next returns the commands for one random action.
func (s *shop) next() [][]string {
	n := s.rng.IntN(totalWeight)
	for _, a := range actions {
		if n < a.weight {
			return a.run(s)
		}
		n -= a.weight
	}
	panic("unreachable")
}

func (s *shop) shopper() int            { return s.rng.IntN(s.shoppers) }
func (s *shop) product() product        { return catalogue[s.rng.IntN(len(catalogue))] }
func (s *shop) day() string             { return s.now().UTC().Format("2006-01-02") }
func (s *shop) unix() string            { return strconv.FormatInt(s.now().Unix(), 10) }
func user(n int) string                 { return "u" + strconv.Itoa(n) }
func ip(n int) string                   { return fmt.Sprintf("10.%d.%d.%d", n/65536%256, n/256%256, n%256) }
func session(n int) string              { return "session:" + user(n) }
func cartKey(n int) string              { return "cart:" + user(n) }
func cents(c int) string                { return fmt.Sprintf("%d.%02d", c/100, c%100) }
func itoa(n int) string                 { return strconv.Itoa(n) }
func (s *shop) pick(xs []string) string { return xs[s.rng.IntN(len(xs))] }

// browse: a page view refreshes the session and counts the view.
func (s *shop) browse() [][]string {
	u := s.shopper()
	p := s.product()
	page := s.pick(pages)
	cmds := [][]string{
		{"HSET", session(u), "user", user(u), "page", page, "last_seen", s.unix()},
		{"EXPIRE", session(u), "1800"},
		{"PFADD", "visitors:" + s.day(), user(u)},
		{"EXPIRE", "visitors:" + s.day(), dayKeyTTL, "NX"},
	}
	if page == "/product" {
		cmds = append(cmds, []string{"INCR", "views:" + p.sku})
	}
	return cmds
}

// rateLimit: the API gateway counts requests per client per minute.
func (s *shop) rateLimit() [][]string {
	key := "ratelimit:" + ip(s.shopper()) + ":" + strconv.FormatInt(s.now().Unix()/60, 10)
	return [][]string{{"INCR", key}, {"EXPIRE", key, "120"}}
}

func (s *shop) addToCart() [][]string {
	u, p := s.shopper(), s.product()
	cart := s.carts[u]
	if cart == nil {
		cart = map[string]int{}
		s.carts[u] = cart
	}
	cart[p.sku]++
	return [][]string{
		{"HINCRBY", cartKey(u), p.sku, "1"},
		{"EXPIRE", cartKey(u), "86400"},
	}
}

func (s *shop) removeFromCart() [][]string {
	u, sku, ok := s.someCart()
	if !ok {
		return s.addToCart()
	}
	cart := s.carts[u]
	if cart[sku]--; cart[sku] > 0 {
		return [][]string{{"HINCRBY", cartKey(u), sku, "-1"}}
	}
	delete(cart, sku)
	if len(cart) == 0 {
		delete(s.carts, u)
	}
	return [][]string{{"HDEL", cartKey(u), sku}}
}

// someCart picks a shopper with a non-empty cart and an item in it.
func (s *shop) someCart() (int, string, bool) {
	for u, cart := range s.carts { // map order is random enough here
		for sku := range cart {
			return u, sku, true
		}
	}
	return 0, "", false
}

func (s *shop) wishlist() [][]string {
	u, p := s.shopper(), s.product()
	if s.rng.IntN(4) == 0 {
		return [][]string{{"SREM", "wishlist:" + user(u), p.sku}}
	}
	return [][]string{{"SADD", "wishlist:" + user(u), p.sku}}
}

// checkout empties a cart in one transaction: stock goes down, the order
// is stored and listed, revenue and best sellers go up.
func (s *shop) checkout() [][]string {
	u, _, ok := s.someCart()
	if !ok {
		return s.addToCart()
	}
	cart := s.carts[u]
	delete(s.carts, u)
	s.orders++
	id := fmt.Sprintf("%s-%d", s.now().UTC().Format("0102"), s.orders)
	total, items := 0, 0
	cmds := [][]string{{"MULTI"}}
	for _, p := range catalogue {
		q := cart[p.sku]
		if q == 0 {
			continue
		}
		total += q * p.price
		items += q
		cmds = append(cmds,
			[]string{"DECRBY", "stock:" + p.sku, itoa(q)},
			[]string{"ZINCRBY", "bestsellers", itoa(q), p.sku},
		)
	}
	cmds = append(cmds,
		[]string{"HSET", "order:" + id, "user", user(u), "items", itoa(items), "total", cents(total), "status", "paid"},
		// Orders expire, or a demo that runs for weeks fills its memory.
		[]string{"EXPIRE", "order:" + id, "86400"},
		[]string{"LPUSH", "orders:recent", id},
		[]string{"LTRIM", "orders:recent", "0", "49"},
		[]string{"INCRBYFLOAT", "revenue:" + s.day(), cents(total)},
		[]string{"EXPIRE", "revenue:" + s.day(), dayKeyTTL, "NX"},
		[]string{"DEL", cartKey(u)},
		[]string{"EXEC"},
	)
	return cmds
}

// dayKeyTTL keeps a week of daily counters. They are set with NX: only the
// first call on a key takes effect, and Valkey doesn't replicate one that
// changed nothing, so repeating it adds nothing to the recorded history.
const dayKeyTTL = "691200"

func (s *shop) restock() [][]string {
	return [][]string{{"INCRBY", "stock:" + s.product().sku, itoa(20 + s.rng.IntN(40))}}
}

// changePrice moves a price up or down by up to 10%, or flips a checkout
// setting: rare changes that are interesting to find in the history.
func (s *shop) changePrice() [][]string {
	if s.rng.IntN(3) == 0 {
		cfg := fmt.Sprintf(`{"new_flow":%t,"free_shipping_over":%d}`, s.rng.IntN(2) == 0, 4000+1000*s.rng.IntN(3))
		return [][]string{{"SET", "config:checkout", cfg}}
	}
	p := s.product()
	price := p.price * (90 + s.rng.IntN(21)) / 100
	return [][]string{{"HSET", "product:" + p.sku, "price", itoa(price)}}
}
