package reconstruct

import (
	"slices"
	"testing"
	"time"
)

func TestAbsoluteExpiry(t *testing.T) {
	at := time.UnixMilli(1_000_000)
	for _, tt := range []struct{ in, want []string }{
		{[]string{"EXPIRE", "k", "5"}, []string{"PEXPIREAT", "k", "1005000"}},
		{[]string{"pexpire", "k", "250"}, []string{"PEXPIREAT", "k", "1000250"}},
		{[]string{"SETEX", "k", "2", "v"}, []string{"SET", "k", "v", "PXAT", "1002000"}},
		{[]string{"PSETEX", "k", "7", "v"}, []string{"SET", "k", "v", "PXAT", "1000007"}},
		{[]string{"SET", "k", "v", "NX", "ex", "3"}, []string{"SET", "k", "v", "NX", "PXAT", "1003000"}},
		{[]string{"SET", "k", "v", "PX", "9", "GET"}, []string{"SET", "k", "v", "PXAT", "1000009", "GET"}},
		{[]string{"GETEX", "k", "EX", "1"}, []string{"GETEX", "k", "PXAT", "1001000"}},
		{[]string{"RESTORE", "k", "40", "payload", "REPLACE"}, []string{"RESTORE", "k", "1000040", "payload", "REPLACE", "ABSTTL"}},
		// Already absolute, or no expiry: unchanged.
		{[]string{"PEXPIREAT", "k", "123"}, []string{"PEXPIREAT", "k", "123"}},
		{[]string{"SET", "k", "v", "PXAT", "5"}, []string{"SET", "k", "v", "PXAT", "5"}},
		{[]string{"SET", "k", "EX"}, []string{"SET", "k", "EX"}}, // the value is "EX"
		{[]string{"RESTORE", "k", "0", "payload"}, []string{"RESTORE", "k", "0", "payload"}},
		{[]string{"RESTORE", "k", "9", "payload", "ABSTTL"}, []string{"RESTORE", "k", "9", "payload", "ABSTTL"}},
		{[]string{"RESTORE", "k", "9"}, []string{"RESTORE", "k", "9"}},
		{[]string{"HSET", "k", "f", "v"}, []string{"HSET", "k", "f", "v"}},
	} {
		if got := absoluteExpiry(tt.in, at); !slices.Equal(got, tt.want) {
			t.Errorf("%q: got %q, want %q", tt.in, got, tt.want)
		}
	}
}
