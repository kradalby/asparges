// Package content holds the site's words: a Markdown file for each of its
// own pages, and one in lokaler/ for each room, shown in the order of their
// names. The YAML front matter at the top of a file is what stands outside
// the text (the fields of File).
package content

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed *.md lokaler/*.md
var files embed.FS

// File is one file. Which fields it needs is up to the page that shows it.
type File struct {
	// Title and Description are the page's in search results and link
	// previews; Heading is the one on the page.
	Title, Heading, Description string
	// Photo names a file in static/photos-src, without its extension.
	Photo string
	// Alt describes the photo for those who cannot see it.
	Alt string
	// Credit is the photographer.
	Credit    string
	CreditURL string `yaml:"credit_url"`
	// Text is the Markdown below the front matter.
	Text string `yaml:"-"`
}

// MustRead is the file called name. It panics when the file is missing or
// malformed, so read into a package variable: a mistake then stops the tests
// and the start, never a visitor's request.
func MustRead(name string) File {
	src, err := files.ReadFile(name)
	if err != nil {
		panic("content: " + err.Error())
	}

	f, err := parse(string(src))
	if err != nil {
		panic("content: " + name + ": " + err.Error())
	}

	return f
}

// MustReadDir is MustRead of every file in dir, by name.
func MustReadDir(dir string) []File {
	names, err := fs.Glob(files, dir+"/*")
	if err != nil {
		panic("content: " + err.Error())
	}

	out := make([]File, len(names))
	for i, name := range names {
		out[i] = MustRead(name)
	}

	return out
}

func parse(src string) (File, error) {
	var f File

	src, opened := strings.CutPrefix(src, "---\n")

	front, body, closed := strings.Cut(src, "\n---\n")
	if !opened || !closed {
		return f, errors.New("no front matter between two --- lines")
	}

	dec := yaml.NewDecoder(strings.NewReader(front))
	dec.KnownFields(true)

	if err := dec.Decode(&f); err != nil {
		return f, fmt.Errorf("front matter: %w", err)
	}

	f.Text = strings.TrimSpace(body)

	return f, nil
}
