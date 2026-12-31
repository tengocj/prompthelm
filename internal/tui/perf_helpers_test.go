package tui

import (
	"path/filepath"
	"testing"

	"github.com/prompthelm/prompthelm/internal/storage"
)

func storagePathsForBench(b *testing.B) storage.Paths {
	b.Helper()
	dir := b.TempDir()
	return storage.Paths{ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}
}
