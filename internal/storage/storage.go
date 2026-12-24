// Package storage persists validated preferences and bounded run journals
// atomically with restrictive permissions.
package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/state"
)

// Paths resolves configuration and data directories. Environment overrides
// (PROMPTHELM_CONFIG_DIR, PROMPTHELM_DATA_DIR, XDG_*) make tests hermetic.
type Paths struct {
	ConfigDir string
	DataDir   string
}

// ResolvePaths computes app directories from the environment.
func ResolvePaths() Paths {
	home, _ := os.UserHomeDir()
	cfg := os.Getenv("PROMPTHELM_CONFIG_DIR")
	if cfg == "" {
		if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
			cfg = filepath.Join(x, "prompthelm")
		} else {
			cfg = filepath.Join(home, ".config", "prompthelm")
		}
	}
	data := os.Getenv("PROMPTHELM_DATA_DIR")
	if data == "" {
		if x := os.Getenv("XDG_DATA_HOME"); x != "" {
			data = filepath.Join(x, "prompthelm")
		} else {
			data = filepath.Join(home, ".local", "share", "prompthelm")
		}
	}
	return Paths{ConfigDir: cfg, DataDir: data}
}

// AtomicWriteFile writes data to a temporary file in the same directory with
// the requested mode, fsyncs, and renames it into place.
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Retention bounds persisted run history and disk growth.
type Retention struct {
	MaxRuns   int
	MaxEvents int
	MaxDiskMB int
	KeepID    string
}

// Store manages run journals under DataDir.
type Store struct {
	DataDir string
}

// NewStore creates a store rooted at dataDir.
func NewStore(dataDir string) *Store { return &Store{DataDir: dataDir} }

func (s *Store) runsDir() string        { return filepath.Join(s.DataDir, "runs") }
func (s *Store) transcriptsDir() string { return filepath.Join(s.DataDir, "transcripts") }

// NewRunID returns a sortable, unique run identifier.
func NewRunID(now time.Time) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return fmt.Sprintf("r-%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(b))
}

// SaveRun writes a run journal atomically with 0600 permissions, bounded to
// maxEvents stored events. If transcript is non-nil it is persisted separately
// (transcript persistence is opt-in).
func (s *Store) SaveRun(r *state.Run, maxEvents int, transcript []byte) error {
	if r == nil || r.ID == "" {
		return errors.New("run has no id")
	}
	if maxEvents > 0 && len(r.Events) > maxEvents {
		r.Events = append([]event.Event(nil), r.Events[len(r.Events)-maxEvents:]...)
	}
	cp := *r
	cp.Seen = nil
	data, err := json.MarshalIndent(&cp, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.runsDir(), 0o700); err != nil {
		return err
	}
	if err := AtomicWriteFile(filepath.Join(s.runsDir(), r.ID+".json"), append(data, '\n'), 0o600); err != nil {
		return err
	}
	if transcript != nil {
		if err := os.MkdirAll(s.transcriptsDir(), 0o700); err != nil {
			return err
		}
		if err := AtomicWriteFile(filepath.Join(s.transcriptsDir(), r.ID+".json"), transcript, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// LoadRun reads and validates a run journal.
func (s *Store) LoadRun(id string) (*state.Run, error) {
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return nil, errors.New("invalid run id")
	}
	data, err := os.ReadFile(filepath.Join(s.runsDir(), id+".json"))
	if err != nil {
		return nil, err
	}
	var r state.Run
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if r.ID == "" {
		r.ID = id
	}
	r.PrepareLoaded()
	return &r, nil
}

// ListRuns returns runs newest first, tolerating corrupt older journals.
func (s *Store) ListRuns() ([]*state.Run, error) {
	entries, err := os.ReadDir(s.runsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var runs []*state.Run
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(ent.Name(), ".json")
		r, err := s.LoadRun(id)
		if err != nil {
			continue
		}
		runs = append(runs, r)
	}
	sort.SliceStable(runs, func(i, j int) bool {
		if !runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].CreatedAt.After(runs[j].CreatedAt)
		}
		return runs[i].ID > runs[j].ID
	})
	return runs, nil
}

// Prune removes oldest run journals (and transcripts) beyond MaxRuns and
// trims the oldest further while total run-journal bytes exceed MaxDiskMB.
// KeepID is never removed.
func (s *Store) Prune(ret Retention) error {
	if ret.MaxRuns <= 0 {
		ret.MaxRuns = 50
	}
	if ret.MaxDiskMB <= 0 {
		ret.MaxDiskMB = 8
	}
	runs, err := s.ListRuns()
	if err != nil {
		return err
	}
	remove := map[string]bool{}
	for i := ret.MaxRuns; i < len(runs); i++ {
		if runs[i].ID != ret.KeepID {
			remove[runs[i].ID] = true
		}
	}
	// KeepID may have occupied a removable slot; trim one more oldest run.
	if len(runs)-len(remove) > ret.MaxRuns {
		for i := len(runs) - 1; i >= 0; i-- {
			if len(runs)-len(remove) <= ret.MaxRuns {
				break
			}
			if runs[i].ID != ret.KeepID && !remove[runs[i].ID] {
				remove[runs[i].ID] = true
			}
		}
	}
	total := func() int64 {
		var sum int64
		for _, r := range runs {
			if remove[r.ID] {
				continue
			}
			if fi, err := os.Stat(filepath.Join(s.runsDir(), r.ID+".json")); err == nil {
				sum += fi.Size()
			}
		}
		return sum
	}
	limit := int64(ret.MaxDiskMB) * 1024 * 1024
	for i := len(runs) - 1; i >= 0 && total() > limit; i-- {
		if runs[i].ID != ret.KeepID {
			remove[runs[i].ID] = true
		}
	}
	for id := range remove {
		_ = os.Remove(filepath.Join(s.runsDir(), id+".json"))
		_ = os.Remove(filepath.Join(s.transcriptsDir(), id+".json"))
	}
	return nil
}

// LoadTranscript returns a saved transcript if present.
func (s *Store) LoadTranscript(id string) ([]byte, error) {
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return nil, errors.New("invalid run id")
	}
	return os.ReadFile(filepath.Join(s.transcriptsDir(), id+".json"))
}
