// Package check looks for problems in a library folder (design §5.3, §6):
// duplicate ids (iCloud conflict copies), broken frontmatter, and files that
// iCloud has not downloaded.
package check

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shiroinock/terrier/cli/internal/doc"
)

// Report of Run.
type Report struct {
	Files         int
	Duplicates    [][]string // groups of paths that share an id
	Broken        []string   // frontmatter that does not parse
	NotDownloaded []string   // .icloud placeholders
	Dataless      []string   // evicted by macOS storage optimisation (SF_DATALESS)
	Unreadable    []string
}

// Problems is the number of problems found.
func (r *Report) Problems() int {
	return len(r.Duplicates) + len(r.Broken) + len(r.NotDownloaded) + len(r.Dataless) + len(r.Unreadable)
}

// Run walks items/ and collections/.
func Run(root string) (*Report, error) {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("置き場が開けない: %s", root)
	}
	rep := &Report{}
	byID := map[string][]string{}
	for _, sub := range []string{"items", "collections"} {
		base := filepath.Join(root, sub)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		_ = filepath.WalkDir(base, func(p string, de fs.DirEntry, err error) error {
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if err != nil {
				rep.Unreadable = append(rep.Unreadable, rel)
				if de != nil && de.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if de.IsDir() {
				return nil
			}
			name := de.Name()
			if strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".md.icloud") {
				rep.NotDownloaded = append(rep.NotDownloaded, rel)
				return nil
			}
			if !strings.HasSuffix(name, ".md") {
				return nil
			}
			rep.Files++
			if info, err := de.Info(); err == nil && isDataless(info) {
				rep.Dataless = append(rep.Dataless, rel)
				return nil // reading it would download it
			}
			d, err := doc.ReadHead(p)
			if err != nil {
				rep.Broken = append(rep.Broken, rel)
				return nil
			}
			id := d.String("id")
			if id == "" {
				rep.Broken = append(rep.Broken, rel)
				return nil
			}
			byID[id] = append(byID[id], rel)
			return nil
		})
	}
	for _, ps := range byID {
		if len(ps) > 1 {
			sort.Strings(ps)
			rep.Duplicates = append(rep.Duplicates, ps)
		}
	}
	sort.Slice(rep.Duplicates, func(i, j int) bool { return rep.Duplicates[i][0] < rep.Duplicates[j][0] })
	sort.Strings(rep.Broken)
	sort.Strings(rep.NotDownloaded)
	sort.Strings(rep.Dataless)
	sort.Strings(rep.Unreadable)
	return rep, nil
}

// Summary is the text `terrier check` prints.
func (r *Report) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "ファイル %d 件\n", r.Files)
	list := func(title string, items []string) {
		fmt.Fprintf(&b, "%s: %d 件\n", title, len(items))
		for _, s := range items {
			fmt.Fprintf(&b, "  %s\n", s)
		}
	}
	fmt.Fprintf(&b, "同じ id のファイル(衝突コピー): %d 組\n", len(r.Duplicates))
	for _, g := range r.Duplicates {
		fmt.Fprintf(&b, "  %s\n", strings.Join(g, "  "))
	}
	list("frontmatter が読めない", r.Broken)
	list("iCloud から落ちていない(プレースホルダ)", r.NotDownloaded)
	list("Mac の最適化で落とされた(SF_DATALESS)", r.Dataless)
	list("読めない", r.Unreadable)
	return b.String()
}
