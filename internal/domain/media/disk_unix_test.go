//go:build linux || darwin

package media

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAvailableBlockBytes(t *testing.T) {
	for _, c := range []struct {
		blocks uint64
		size   int64
	}{
		{0, 0}, {1, -1}, {math.MaxUint64, 1}, {math.MaxInt64, 2},
	} {
		_, err := availableBlockBytes(c.blocks, c.size)
		require.Error(t, err)
	}
	got, err := availableBlockBytes(1<<22, 4096)
	require.NoError(t, err)
	require.Equal(t, int64(16<<30), got)
}
