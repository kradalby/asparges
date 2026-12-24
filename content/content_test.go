package content

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	got, err := parse("---\ntitle: Om gården\ncredit_url: https://x.no\n---\n\n# Vertskapet\n\n---\n\nTekst\n")
	require.NoError(t, err)
	require.Equal(t, File{Title: "Om gården", CreditURL: "https://x.no", Text: "# Vertskapet\n\n---\n\nTekst"}, got)

	for name, src := range map[string]string{
		"no front matter": "# Vertskapet\n",
		"never closed":    "---\ntitle: x\n\nTekst\n",
		"unknown field":   "---\ntitel: x\n---\n",
		"not YAML":        "---\ntitle: Lokaler: låven\n---\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parse(src)
			require.Error(t, err)
		})
	}
}

func TestMustRead(t *testing.T) {
	require.NotEmpty(t, MustReadDir("lokaler"))
	require.Panics(t, func() { MustRead("finnes-ikke.md") })
}
