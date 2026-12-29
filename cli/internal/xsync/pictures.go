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
func dropPictures(dir, itemID string) error {
	if dir == "" || !ulid.Valid(itemID) { // the id comes from a file: it must not lead out of the folder
		return nil
	}
	if err := os.RemoveAll(filepath.Join(dir, itemID)); err != nil {
		return fmt.Errorf("手元の画像の写しを消せない: %w", err)
	}
	return nil
}
