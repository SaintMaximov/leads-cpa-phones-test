package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParsePhone(t *testing.T) {
	p, err := ParsePhone("70000000001")
	require.NoError(t, err)
	require.Equal(t, Phone("70000000001"), p)
	for _, raw := range []string{"", "7000000000", "700000000001", "80000000001", "7000000000 ", "7７0000000"} {
		_, err := ParsePhone(raw)
		require.ErrorIs(t, err, ErrInvalidPhone, "input %q", raw)
	}
}
