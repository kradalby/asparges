package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// update rewrites the file through readHashes and writeHashes: whatever it
// does not own, the yarn hashes the flake reads among them, comes back as it was.
func TestHashesRoundTrip(t *testing.T) {
	const want = `{
  "vendor": {
    "sri": "sha256-fQEry0cHttWhB/+EhDb4BRx3gvAOqSmbc+S5NZFqcSw="
  },
  "yarn": {
    "admin": "sha256-XgTVkC6K5wuZza6+5Pln5/u5YvXzCjuYgOB+Q3AIdG4="
  }
}
`

	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile(hashesFile, []byte(want), 0o600))

	h, err := readHashes()
	require.NoError(t, err)
	require.NoError(t, writeHashes(h))

	got, err := os.ReadFile(hashesFile)
	require.NoError(t, err)
	require.JSONEq(t, want, string(got))
}

// A new import from a module already required changes what is vendored, and
// so the flake's hash, while go.mod and go.sum stay as they were.
func TestCheckSeesANewImport(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")

	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
		require.NoError(t, os.WriteFile(name, []byte(body), 0o600))
	}

	write("dep/go.mod", "module example.com/dep\n\ngo 1.24\n")
	write("dep/a/a.go", "package a\n")
	write("dep/b/b.go", "package b\n")
	write("go.mod", "module example.com/app\n\ngo 1.24\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n")
	write("go.sum", "")
	write("main.go", "package main\n\nimport _ \"example.com/dep/a\"\n\nfunc main() {}\n")

	require.NoError(t, cmdUpdate())
	require.NoError(t, cmdCheck())

	write("main.go", "package main\n\nimport (\n\t_ \"example.com/dep/a\"\n\t_ \"example.com/dep/b\"\n)\n\nfunc main() {}\n")
	require.ErrorIs(t, cmdCheck(), errStale)
}
