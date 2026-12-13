//go:build !unix

package disk

import "errors"

// usage isn't implemented here; only the store size limit applies.
func usage(string) (int64, int64, error) {
	return 0, 0, errors.New("disk usage not supported on this system")
}
