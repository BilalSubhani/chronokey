//go:build unix

package disk

import "syscall"

// usage returns the size of the filesystem holding dir and the space
// available to us on it, in bytes. Like df, blocks reserved for root count
// as neither, so "used" matches what df shows.
func usage(dir string) (total, free int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	bs := int64(st.Bsize)
	used := (int64(st.Blocks) - int64(st.Bfree)) * bs
	free = int64(st.Bavail) * bs
	return used + free, free, nil
}
