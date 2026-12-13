package glob

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		pattern, key string
		want         bool
	}{
		{"*", "", true},
		{"*", "anything", true},
		{"session:*", "session:42", true},
		{"session:*", "sessions:42", false},
		{"*:cart", "user:1:cart", true},
		{"*:cart", "user:1:carts", false},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "aXXbYY", false},
		{"h?llo", "hello", true},
		{"h?llo", "hllo", false},
		{"h[ae]llo", "hallo", true},
		{"h[ae]llo", "hillo", false},
		{"h[^e]llo", "hallo", true},
		{"h[^e]llo", "hello", false},
		{"h[a-c]llo", "hbllo", true},
		{"h[a-c]llo", "hdllo", false},
		{"h[c-a]llo", "hbllo", true}, // Redis accepts reversed ranges
		{`h\*llo`, "h*llo", true},
		{`h\*llo`, "hello", false},
		{"h[\\]]llo", "h]llo", true},
		{"h[", "h[", true}, // unterminated class is a literal [
		{"k\x00*", "k\x00\xffbin", true},
		{"**a", "xa", true},
	}
	for _, c := range cases {
		if got := Match(c.pattern, c.key); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pattern, c.key, got, c.want)
		}
	}
}

func TestPrefix(t *testing.T) {
	for p, want := range map[string]string{
		"session:*": "session:", "a?b": "a", "[ab]": "", `x\*`: "x", "plain": "plain",
	} {
		if got := Prefix(p); got != want {
			t.Errorf("Prefix(%q) = %q, want %q", p, got, want)
		}
	}
}

// FuzzMatch checks that matching never panics and that a literal pattern
// matches exactly itself.
func FuzzMatch(f *testing.F) {
	f.Add("a*b[c-d]?\\", "abcd")
	f.Fuzz(func(t *testing.T, pattern, key string) {
		Match(pattern, key)
		if IsLiteral(pattern) && Match(pattern, key) != (pattern == key) {
			t.Fatalf("literal %q vs %q", pattern, key)
		}
	})
}
