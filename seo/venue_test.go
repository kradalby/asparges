package seo

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVenue(t *testing.T) {
	require.Equal(t, "Østbyveien 75, 3280 Tjodalyng", Venue.AddressLine())
}
