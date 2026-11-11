package podexec

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLimitedBuffer(t *testing.T) {
	b := &LimitedBuffer{Limit: 4}

	n, err := b.Write([]byte("ab"))
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.False(t, b.Overflowed())

	n, err = b.Write([]byte("cdef"))
	require.NoError(t, err)
	require.Equal(t, 4, n, "overflow must not fail the stream")
	require.True(t, b.Overflowed())
	require.Equal(t, "abcd", string(b.Bytes()))
	require.Equal(t, 4, b.Len())

	_, err = b.Write([]byte("g"))
	require.NoError(t, err)
	require.Equal(t, "abcd", string(b.Bytes()))
}
