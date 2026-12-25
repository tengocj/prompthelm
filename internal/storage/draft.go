package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// MaxDraftBytes bounds the persisted home-composer draft. Drafts are kept
// separate from settings so a crash or restart never loses an in-progress
// rough request, while saved runs, briefs, and preferences stay untouched.
const MaxDraftBytes = 64 * 1024

func (p Paths) draftPath() string {
	return filepath.Join(p.DataDir, "draft.txt")
}

// LoadDraft reads the persisted home-composer draft. Missing or unreadable
// drafts are normal and return an empty string. Content is bounded and
// sanitized by the composer when displayed.
func LoadDraft(p Paths) string {
	if strings.TrimSpace(p.DataDir) == "" {
		return ""
	}
	data, err := os.ReadFile(p.draftPath())
	if err != nil {
		return ""
	}
	if len(data) > MaxDraftBytes {
		data = data[len(data)-MaxDraftBytes:]
		// Keep the tail but never start inside a multi-byte rune.
		for len(data) > 0 && !utf8.RuneStart(data[0]) {
			data = data[1:]
		}
	}
	return string(data)
}

// SaveDraft atomically persists the home-composer draft with restrictive
// permissions. An empty draft removes the file so no stale text reappears.
func SaveDraft(p Paths, text string) error {
	if strings.TrimSpace(p.DataDir) == "" {
		return nil
	}
	path := p.draftPath()
	if text == "" {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(text) > MaxDraftBytes {
		text = truncateUTF8(text, MaxDraftBytes)
	}
	return AtomicWriteFile(path, []byte(text), 0o600)
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
