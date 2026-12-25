package summarize

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/shiroinock/terrier/cli/internal/testutil"
)

// 見本の下書きの hash が、この実装の数え方と合っていること(見本を直したら hash も直す)。
func TestExampleDraftHashMatches(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(testutil.SchemaDir(), "examples", "x-post-summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	d := parse(t, string(b))
	if !IsDraft(d) {
		t.Errorf("見本の hash が合わない。正しい値: %s", Hash(sectionOf(t, d)))
	}
	if err := testutil.ValidateFrontmatter(testutil.Schemas(t), b); err != nil {
		t.Error(err)
	}
}
