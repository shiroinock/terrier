package xsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/xgone"
	"github.com/shiroinock/terrier/cli/internal/xseen"
)

// PurgeOptions of Purge. It asks nothing of X: it works on files of this Mac only.
type PurgeOptions struct {
	Options
	PostID string // one post (X or its author asked for it to be taken away)
	All    bool   // everything that came from X (the end of the contract)
}

// PurgeItem is one item that is (or would be) cleared.
type PurgeItem struct {
	ItemID, PostID string
	Effects        xgone.Effects
	Changed        bool
	Err            error
}

// PurgeResult of Purge.
type PurgeResult struct {
	Locked     bool
	Items      []PurgeItem
	Unreadable int      // files that could not be read: an item of X may be among them
	Quoting    []string // items that quote or answer the post: their own text is not touched
	Cleared    []string // with All: what was deleted besides the items (the list of taken-in posts, the state, the token, the manifest)
	Done       bool     // nothing was left undone
}

var postIDForm = regexp.MustCompile(`^[0-9]{1,20}$`)

// Purge takes the content of X out of the items of one post (the id), or of all posts. What was typed
// is what it does: it never asks X whether the post is still there. The item keeps the URL, the notes,
// the tags and the collections. The post stays in the list of taken-in posts, so the sync does not
// bring it back. With All, the list, the state of the sync and the token go too, but only when every
// item was cleared and every file could be read.
func Purge(ctx context.Context, po PurgeOptions) (*PurgeResult, error) {
	o := po.Options
	if po.All == (po.PostID != "") {
		return nil, errors.New("投稿の id か --all の、どちらか一方を指す")
	}
	if !po.All && !postIDForm.MatchString(po.PostID) {
		return nil, errors.New("投稿の id は数字(x.com/<名前>/status/ の後ろ)")
	}
	if st, err := os.Stat(o.Root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("置き場 %s が開けない(iCloud がまだ無い・パスの打ち間違い?)。作らずに止める", o.Root)
	}
	res := &PurgeResult{}
	if !o.DryRun {
		unlock, err := lockWait(ctx, o.CacheDir, o.LockWait)
		if errors.Is(err, errLockBusy) {
			res.Locked = true
			return res, nil
		}
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	items, unreadable, err := xgone.Scan(o.Root)
	if err != nil {
		return nil, err
	}
	res.Unreadable = unreadable
	mode := xgone.Purge
	if po.All {
		mode = xgone.Wipe
	}
	var mine []xgone.Item
	for _, it := range items {
		if po.All || it.PostID == po.PostID {
			mine = append(mine, it)
		}
	}
	if !po.All {
		res.Quoting = quotingItems(items, po.PostID)
		if len(mine) == 0 {
			return res, fmt.Errorf("投稿 %s の資料が見つからない", po.PostID)
		}
	}
	now := o.now()
	for _, it := range mine {
		pi := PurgeItem{ItemID: it.ID, PostID: it.PostID}
		if b, rerr := os.ReadFile(it.Path); rerr == nil {
			pi.Effects = xgone.EffectsFromBytes(b, mode)
		}
		if !o.DryRun {
			rr, werr := xgone.ApplyFile(it.Path, it.PostID, mode, now)
			pi.Changed, pi.Err = rr.Changed, werr
		}
		res.Items = append(res.Items, pi)
	}
	sort.Slice(res.Items, func(i, j int) bool { return res.Items[i].ItemID < res.Items[j].ItemID })
	res.Done = unreadable == 0
	for _, pi := range res.Items {
		if pi.Err != nil {
			res.Done = false
		}
	}
	if o.DryRun {
		return res, nil
	}
	changed := 0
	for _, pi := range res.Items {
		if pi.Changed {
			changed++
		}
	}
	if changed > 0 {
		if _, ierr := index.Build(index.Options{Root: o.Root, StateDir: o.StateDir}); ierr != nil {
			o.logf("索引を作れない(次の ingest か同期で作り直される): %v", ierr)
		}
	}
	if po.All && res.Done {
		cleared, cerr := clearAll(o)
		res.Cleared = cleared
		if cerr != nil {
			res.Done = false
			return res, cerr
		}
	}
	return res, nil
}

// quotingItems are the items that quote the post or answer it: the text of the post is in theirs, as a
// quotation. Purge does not edit them; it tells the person.
func quotingItems(items []xgone.Item, postID string) []string {
	var out []string
	for _, it := range items {
		if it.PostID == postID {
			continue
		}
		if b, err := os.ReadFile(it.Path); err == nil {
			if d, perr := doc.Parse(b); perr == nil && (d.Nested("x", "quoted") == postID || d.Nested("x", "reply_to") == postID) {
				out = append(out, it.ID)
			}
		}
	}
	sort.Strings(out)
	return out
}

// clearAll deletes what the sync keeps about X besides the items: the list of taken-in posts, the
// state, the token and the status in the manifest. It does not talk to X (a login is made useless at X
// by `terrier x logout`).
func clearAll(o Options) (cleared []string, err error) {
	var errs []error
	seenFiles, _ := filepath.Glob(filepath.Join(filepath.Dir(xseen.Path(o.Root)), "x-seen*.tsv"))
	removed := 0
	for _, f := range seenFiles {
		if rerr := os.Remove(f); rerr != nil && !os.IsNotExist(rerr) {
			errs = append(errs, rerr)
		} else {
			removed++
		}
	}
	if removed > 0 {
		cleared = append(cleared, "取り込み済みの控え(config/x-seen.tsv)")
	}
	st, serr := loadState(o.StateDir, o.Root)
	if serr != nil {
		// a state that cannot be read is deleted all the same: it holds nothing of the items
		st = State{}
	}
	if st.UserID != "" && o.Store != nil {
		if derr := o.Store.Delete(st.UserID); derr != nil {
			errs = append(errs, fmt.Errorf("%s からトークンを消せない: %w", o.Store.Name(), derr))
		} else {
			cleared = append(cleared, "トークン("+o.Store.Name()+")")
		}
	}
	if rerr := os.Remove(statePath(o.StateDir, o.Root)); rerr == nil {
		cleared = append(cleared, "同期の状態")
	} else if !os.IsNotExist(rerr) {
		errs = append(errs, rerr)
	}
	if merr := index.WriteXStatus(o.Root, ManifestStatus{Connected: false}); merr != nil {
		errs = append(errs, fmt.Errorf("manifest に書けない: %w", merr))
	} else {
		cleared = append(cleared, "manifest の X の欄")
	}
	return cleared, errors.Join(errs...)
}
