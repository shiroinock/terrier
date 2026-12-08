// Package initroot prepares a library folder: AGENTS.md and CLAUDE.md.
package initroot

import (
	_ "embed"
	"os"
	"path/filepath"

	"github.com/shiroinock/terrier/cli/internal/doc"
)

//go:embed AGENTS.md
var agents []byte

// Ensure writes AGENTS.md (always, it belongs to the CLI) and CLAUDE.md (only
// when missing) under root, and makes the top-level folders.
func Ensure(root string) error {
	for _, d := range []string{"items", "collections", "inbox", "index", "config", "nou-export"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return err
		}
	}
	if err := doc.WriteFileAtomic(filepath.Join(root, "AGENTS.md"), agents); err != nil {
		return err
	}
	claude := filepath.Join(root, "CLAUDE.md")
	if _, err := os.Stat(claude); os.IsNotExist(err) {
		return doc.WriteFileAtomic(claude, []byte("@AGENTS.md\n"))
	}
	return nil
}

// AgentsMD returns the embedded AGENTS.md.
func AgentsMD() []byte { return agents }
