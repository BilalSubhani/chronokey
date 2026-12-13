// Package glob matches keys against Redis-style patterns, as KEYS and SCAN
// MATCH do: * (any run), ? (one byte), [abc], [^abc], [a-z] and \ to escape.
package glob

// Match reports whether key matches pattern. Matching is by byte, like
// Redis, so binary keys work.
func Match(pattern, key string) bool {
	// Iterative matching with one backtrack point for the last *, which is
	// linear in practice and never recurses.
	p, k := 0, 0
	starP, starK := -1, 0
	for k < len(key) {
		if p < len(pattern) {
			switch c := pattern[p]; c {
			case '*':
				starP, starK = p, k
				p++
				continue
			case '?':
				p++
				k++
				continue
			case '[':
				if end, ok := class(pattern, p, key[k]); end > 0 {
					if ok {
						p, k = end, k+1
						continue
					}
				} else if key[k] == '[' { // unterminated: literal [
					p, k = p+1, k+1
					continue
				}
			case '\\':
				if p+1 < len(pattern) && pattern[p+1] == key[k] {
					p, k = p+2, k+1
					continue
				}
			default:
				if c == key[k] {
					p, k = p+1, k+1
					continue
				}
			}
		}
		if starP < 0 {
			return false
		}
		// Let the last * take one more byte and retry.
		starK++
		p, k = starP+1, starK
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// class matches b against the class starting at pattern[p] == '['. It
// returns the index after the closing ] (0 if there is none) and whether b
// is in the class.
func class(pattern string, p int, b byte) (end int, ok bool) {
	i := p + 1
	neg := i < len(pattern) && pattern[i] == '^'
	if neg {
		i++
	}
	for first := true; i < len(pattern); first = false {
		c := pattern[i]
		if c == ']' && !first {
			return i + 1, ok != neg
		}
		if c == '\\' && i+1 < len(pattern) {
			i++
			c = pattern[i]
		}
		if i+2 < len(pattern) && pattern[i+1] == '-' && pattern[i+2] != ']' {
			lo, hi := c, pattern[i+2]
			if lo > hi {
				lo, hi = hi, lo
			}
			if b >= lo && b <= hi {
				ok = true
			}
			i += 3
			continue
		}
		if b == c {
			ok = true
		}
		i++
	}
	return 0, false
}

// Prefix returns the literal start of pattern, which every matching key
// begins with. Store scans start there instead of at the first key.
func Prefix(pattern string) string {
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*', '?', '[', '\\':
			return pattern[:i]
		}
	}
	return pattern
}

// IsLiteral reports whether pattern matches exactly one key (itself).
func IsLiteral(pattern string) bool { return Prefix(pattern) == pattern }
