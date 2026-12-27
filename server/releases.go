package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"time"
)

// Every version has a file in releases, named after its number, with its notes in both languages. The newest one is the
// version of this program. CLAUDE.md says when to add one.

//go:embed releases
var releaseFiles embed.FS

type bilingual struct{ Vi, En string }

type release struct {
	Version string
	Date    time.Time
	Title   bilingual
	New     []bilingual
	Better  []bilingual
	Fixed   []bilingual
}

// releaseNotes is a release in the reader's language.
type releaseNotes struct {
	Version string   `json:"version"`
	Date    int64    `json:"date"`
	Title   string   `json:"title"`
	New     []string `json:"new"`
	Better  []string `json:"better"`
	Fixed   []string `json:"fixed"`
}

var releases = func() (list []release) {
	names, err := fs.Glob(releaseFiles, "releases/*.json")
	if err != nil || len(names) == 0 {
		panic("no releases")
	}
	for _, name := range names {
		raw, err := releaseFiles.Open(name)
		if err != nil {
			panic(err)
		}
		got, err := readReleases(raw)
		if err != nil {
			panic(name + ": " + err.Error())
		}
		list = append(list, got...)
	}
	return newestFirst(list)
}()

var appVersion = releases[0].Version

// readReleases reads files that were put one after the other, as updater.sh does with those of a newer version.
func readReleases(r io.Reader) (list []release, err error) {
	for d := json.NewDecoder(r); ; {
		var one release
		if err := d.Decode(&one); err == io.EOF {
			return list, nil
		} else if err != nil {
			return nil, err
		}
		list = append(list, one)
	}
}

func versionParts(v string) []int {
	n := make([]int, 3)
	fmt.Sscanf(v, "%d.%d.%d", &n[0], &n[1], &n[2])
	return n
}

func compareVersions(a, b string) int { return slices.Compare(versionParts(a), versionParts(b)) }

func newestFirst(list []release) []release {
	slices.SortFunc(list, func(a, b release) int { return compareVersions(b.Version, a.Version) })
	return list
}

func notesIn(w http.ResponseWriter, list []release) []releaseNotes {
	rec, ok := w.(*statusRecorder)
	say := func(t bilingual) string {
		if ok && rec.language == "en" {
			return t.En
		}
		return t.Vi
	}
	all := func(from []bilingual) []string {
		texts := []string{}
		for _, t := range from {
			texts = append(texts, say(t))
		}
		return texts
	}
	notes := []releaseNotes{}
	for _, r := range list {
		notes = append(notes, releaseNotes{r.Version, r.Date.Unix(), say(r.Title), all(r.New), all(r.Better), all(r.Fixed)})
	}
	return notes
}
