//go:build !linux && !darwin

package media

import "errors"

func availableBytes(string) (int64, error) {
	return 0, errors.New("disk reserve requires Linux or macOS")
}
