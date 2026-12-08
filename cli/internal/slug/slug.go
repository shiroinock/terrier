// Package slug turns titles into file name parts (design §1.3).
package slug

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Max is the longest slug in runes.
const Max = 40

// Make normalises s to NFC, replaces characters that are unsafe in file names
// with "-", collapses runs and cuts to Max runes. It returns "" for an empty
// result.
func Make(s string) string {
	s = norm.NFC.String(s)
	var b strings.Builder
	lastDash := false
	n := 0
	for _, r := range s {
		bad := unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune(`/:\?*"<>|`, r)
		if bad {
			if !lastDash && b.Len() > 0 {
				b.WriteRune('-')
				lastDash = true
				n++
			}
		} else {
			b.WriteRune(r)
			lastDash = false
			n++
		}
		if n >= Max {
			break
		}
	}
	out := strings.Trim(b.String(), "-.")
	return out
}

// FileName returns "<id>-<slug>.md" or "<id>.md" when there is no slug.
func FileName(id, title string) string {
	if s := Make(title); s != "" {
		return id + "-" + s + ".md"
	}
	return id + ".md"
}
