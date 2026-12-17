// Package release reads and orders release tags of the form
// v<major>.<minor>.<patch>[-alpha|-beta|-rc].
package release

import (
	"fmt"
	"regexp"
)

var tag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-(alpha|beta|rc))?$`)

// preRank orders pre-release suffixes. A release without a suffix ranks
// above every pre-release of the same version.
var preRank = map[string]int{"alpha": 0, "beta": 1, "rc": 2, "": 3}

// Version is a parsed release tag.
type Version struct {
	Core [3]int
	Pre  string
}

// Parse reads s as a release tag. It reports false when s lacks the form.
func Parse(s string) (Version, bool) {
	m := tag.FindStringSubmatch(s)
	if m == nil {
		return Version{}, false
	}
	var v Version
	for i := range v.Core {
		_, _ = fmt.Sscan(m[i+1], &v.Core[i])
	}
	v.Pre = m[4]
	return v, true
}

// Before says whether v comes before w.
func (v Version) Before(w Version) bool {
	for i := range v.Core {
		if v.Core[i] != w.Core[i] {
			return v.Core[i] < w.Core[i]
		}
	}
	return preRank[v.Pre] < preRank[w.Pre]
}
