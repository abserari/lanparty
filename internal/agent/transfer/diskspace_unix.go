//go:build !windows

package transfer

import "golang.org/x/sys/unix"

// availableDiskBytes returns the number of free bytes available to the current user
// on the filesystem containing dir.
func availableDiskBytes(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	if st.Bsize <= 0 {
		return 0, nil
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
