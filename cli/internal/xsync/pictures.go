package xsync

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/shiroinock/terrier/cli/internal/ulid"
)

// The Mac app keeps small copies of the pictures of a post, in a folder named after the item (outside
// the library, on this Mac only). What takes the content of a post out takes the copies too. The app
// may be closed, so it is not left to the app; the app of another Mac does it when it sees the index.

// dropPictures deletes the copies of one item. It is called before the item is changed: when it fails,
// the item is still as it was and the next run comes back to it.
//
// An open app can write a copy again as long as it reads the old index, so it is called once more
// after the index is made again. had says whether there was anything.
func dropPictures(dir, itemID string) (had bool, err error) {
	if dir == "" || !ulid.Valid(itemID) { // the id comes from a file: it must not lead out of the folder
		return false, nil
	}
	p := filepath.Join(dir, itemID)
	if _, serr := os.Lstat(p); os.IsNotExist(serr) {
		return false, nil
	}
	if err := os.RemoveAll(p); err != nil {
		return true, fmt.Errorf("手元の画像の写しを消せない: %w", err)
	}
	return true, nil
}
