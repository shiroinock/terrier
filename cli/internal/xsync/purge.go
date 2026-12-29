package xsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"

	"github.com/shiroinock/terrier/cli/internal/doc"
	"github.com/shiroinock/terrier/cli/internal/index"
	"github.com/shiroinock/terrier/cli/internal/xgone"
	"github.com/shiroinock/terrier/cli/internal/xseen"
	"github.com/shiroinock/terrier/cli/internal/xtoken"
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
	Copy           bool // a copy in conflicts/ (the other version of an item that could not be merged)
	Effects        xgone.Effects
	Changed        bool
	Pictures       bool // copies of its pictures on this Mac were deleted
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

// UnreadableItem is an item whose post X said it may not be read (it is protected, or its owner is suspended).
// The rescan only marked it; nothing was taken out.
type UnreadableItem struct {
	ItemID, PostID, Title, URL string
	Checked                    string // when X said so
}

// ListUnreadable lists the items that carry the mark "unreadable", oldest mark first. It reads files of this Mac
// only. unreadable counts the files that could not be read (an item may be among them).
func ListUnreadable(root string) (list []UnreadableItem, unreadable int, err error) {
	if st, serr := os.Stat(root); serr != nil || !st.IsDir() {
		return nil, 0, fmt.Errorf("置き場 %s が開けない(iCloud がまだ無い・パスの打ち間違い?)", root)
	}
	items, unreadable, err := xgone.Scan(root)
	if err != nil {
		return nil, 0, err
	}
	for _, it := range items {
		if it.State == xgone.StateUnreadable {
			list = append(list, UnreadableItem{ItemID: it.ID, PostID: it.PostID, Title: it.Title, URL: it.URL, Checked: it.Checked})
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Checked != list[j].Checked {
			return list[i].Checked < list[j].Checked
		}
		return list[i].ItemID < list[j].ItemID
	})
	return list, unreadable, nil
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
	copies, cbad, err := xgone.ScanCopies(o.Root)
	if err != nil {
		return nil, err
	}
	unreadable += cbad
	res.Unreadable = unreadable
	mode := xgone.Purge
	if po.All {
		mode = xgone.Wipe
	}
	var mine, mineCopies []xgone.Item
	for _, it := range items {
		if po.All || it.PostID == po.PostID {
			mine = append(mine, it)
		}
	}
	for _, it := range copies {
		if po.All || it.PostID == po.PostID {
			mineCopies = append(mineCopies, it)
		}
	}
	if !po.All {
		res.Quoting = quotingItems(append(append([]xgone.Item(nil), items...), copies...), po.PostID)
		if len(mine)+len(mineCopies) == 0 {
			return res, fmt.Errorf("投稿 %s の資料が見つからない", po.PostID)
		}
	}
	now := o.now()
	for i, it := range append(append([]xgone.Item(nil), mine...), mineCopies...) {
		pi := PurgeItem{ItemID: it.ID, PostID: it.PostID, Copy: i >= len(mine)}
		if b, rerr := os.ReadFile(it.Path); rerr == nil {
			pi.Effects = xgone.EffectsFromBytes(b, mode)
		}
		if !o.DryRun {
			// every time, also for an item that was cleared before: the copies may have come back
			if pi.Pictures, pi.Err = dropPictures(o.PicturesDir, it.ID); pi.Err == nil {
				rr, werr := xgone.ApplyFile(it.Path, it.PostID, mode, now)
				pi.Changed, pi.Err = rr.Changed, werr
			}
		}
		res.Items = append(res.Items, pi)
	}
	sort.SliceStable(res.Items, func(i, j int) bool { return res.Items[i].ItemID < res.Items[j].ItemID })
	// a file that cannot be read may hold any post when everything is to go; for one post it is only told
	res.Done = !po.All || unreadable == 0
	for _, pi := range res.Items {
		if pi.Err != nil {
			res.Done = false
		}
	}
	if o.DryRun {
		return res, nil
	}
	// the index holds the text too: it is made again every time (an earlier run may have changed the files and failed at this)
	if _, ierr := index.Build(index.Options{Root: o.Root, StateDir: o.StateDir}); ierr != nil {
		res.Done = false
		return res, fmt.Errorf("資料は書き換えたが、索引を作り直せなかった(全文の索引に中身が残っている)。原因を直して、同じコマンドをもう一度流す: %w", ierr)
	}
	for i := range res.Items {
		pi := &res.Items[i]
		if pi.Err != nil {
			continue
		}
		had, perr := dropPictures(o.PicturesDir, pi.ItemID)
		pi.Pictures = pi.Pictures || had
		if perr != nil {
			pi.Err, res.Done = perr, false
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
	return slices.Compact(out)
}

// clearAll deletes what the sync keeps about X besides the items: the token, the status in the
// manifest, the list of taken-in posts, and the state. It does not talk to X (a login is made useless at
// X by `terrier x logout`). The token goes first and the state last: when the token cannot be deleted
// the state stays, and the same command can be run again.
func clearAll(o Options) (cleared []string, err error) {
	st, serr := loadState(o.StateDir, o.Root)
	if o.Store != nil {
		tokenErr := func(derr error) error {
			return fmt.Errorf("%s からトークンを消せない(ほかは消していない。直して、もう一度流す): %w", o.Store.Name(), derr)
		}
		if purger, ok := o.Store.(xtoken.Purger); ok {
			if derr := purger.DeleteAll(); derr != nil { // every account: the state may be unreadable, and then nothing says whose it is
				return cleared, tokenErr(derr)
			}
		} else if serr != nil {
			return cleared, fmt.Errorf("同期の状態が読めないので、どのトークンを消すか分からない(ほかは消していない): %w", serr)
		}
		if serr == nil && st.UserID != "" {
			if derr := o.Store.Delete(st.UserID); derr != nil {
				return cleared, tokenErr(derr)
			}
		}
		cleared = append(cleared, "トークン("+o.Store.Name()+")")
	}
	// what is left of items that are deleted. The folder itself stays: it may hold pictures of another library
	if seen, xerr := xseen.Load(o.Root); xerr == nil {
		for _, e := range seen.Entries() {
			if _, perr := dropPictures(o.PicturesDir, e.ItemID); perr != nil {
				return cleared, perr
			}
		}
	}
	if merr := index.RemoveXStatus(o.Root); merr != nil {
		return cleared, fmt.Errorf("manifest から X の欄を消せない: %w", merr)
	}
	cleared = append(cleared, "manifest の X の欄")
	seenFiles, _ := filepath.Glob(filepath.Join(filepath.Dir(xseen.Path(o.Root)), "x-seen*.tsv"))
	removed := 0
	for _, f := range seenFiles {
		if rerr := os.Remove(f); rerr != nil && !os.IsNotExist(rerr) {
			return cleared, fmt.Errorf("取り込み済みの控えを消せない: %w", rerr)
		} else if rerr == nil {
			removed++
		}
	}
	if removed > 0 {
		cleared = append(cleared, "取り込み済みの控え(config/x-seen.tsv)")
	}
	if rerr := os.Remove(statePath(o.StateDir, o.Root)); rerr == nil {
		cleared = append(cleared, "同期の状態")
	} else if !os.IsNotExist(rerr) {
		return cleared, fmt.Errorf("同期の状態を消せない: %w", rerr)
	}
	return cleared, nil
}
