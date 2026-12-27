package main

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
)

func TestReleases(t *testing.T) {
	names, _ := fs.Glob(releaseFiles, "releases/*.json")
	for i, r := range releases {
		if !slices.Contains(names, path.Join("releases", r.Version+".json")) {
			t.Errorf("the file of %s has another name", r.Version)
		}
		notes := slices.Concat(r.New, r.Better, r.Fixed)
		if len(notes) == 0 {
			t.Errorf("%s says nothing", r.Version)
		}
		for _, text := range append(notes, r.Title) {
			if strings.TrimSpace(text.Vi) == "" || strings.TrimSpace(text.En) == "" {
				t.Errorf("%s: a text is missing in one language: %+v", r.Version, text)
			}
		}
		if i == len(releases)-1 {
			break
		}
		// Two branches may both take the next number. The one that comes second must take the one after it.
		before := releases[i+1]
		n := versionParts(before.Version)
		if v := versionParts(r.Version); !slices.ContainsFunc([][]int{{n[0], n[1], n[2] + 1}, {n[0], n[1] + 1, 0}, {n[0] + 1, 0, 0}}, func(next []int) bool { return slices.Equal(next, v) }) {
			t.Errorf("%s does not follow %s", r.Version, before.Version)
		}
		if !r.Date.After(before.Date) {
			t.Errorf("%s is not later than %s", r.Version, before.Version)
		}
	}
}
