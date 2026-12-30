//go:build linux || darwin

package media

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

func availableBytes(path string) (int64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return 0, err
	}
	return availableBlockBytes(fs.Bavail, int64(fs.Bsize))
}

func availableBlockBytes(blocks uint64, size int64) (int64, error) {
	if size <= 0 || blocks > math.MaxInt64 || int64(blocks) > math.MaxInt64/size {
		return 0, errors.New("invalid filesystem capacity")
	}
	return int64(blocks) * size, nil
}
