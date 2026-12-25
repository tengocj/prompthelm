// Package settings defines validated global preferences, trusted project
// overrides, and atomic restrictive-permission persistence.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/prompthelm/prompthelm/internal/storage"
)

// Available planner names.
const (
	PlannerCodex  = "codex"
	PlannerClaude = "claude"
	PlannerDemo   = "demo"
)

// Permission modes.
const (
	PermissionsStandard = "standard"
	PermissionsAuto     = "auto"
)

// Git commit policies. Off keeps changes in the working tree, end commits
// once after a completed run, and step commits at observed step boundaries.
const (
	GitPolicyOff  = "off"
	GitPolicyEnd  = "end"
	GitPolicyStep = "step"
)

// AgentAuto asks PromptHelm to choose an executor agent from discovered
// OpenCode capabilities instead of using a fixed agent name. An empty value
// remains the legacy manual "OpenCode default primary" choice.
const AgentAuto = "auto"

// Privacy controls local persistence and redaction. Telemetry is off by
// default and reserved (no network telemetry is implemented).
type Privacy struct {
	Transcripts bool `json:"transcripts"`
	Telemetry   bool `json:"telemetry"`
}

// Display controls theme and density.
type Display struct {
	Theme   string `json:"theme"`
	Compact bool   `json:"compact"`
}

// Keys holds remappable key bindings.
type Keys struct {
	Palette string `json:"palette"`
	Help    string `json:"help"`
}

// Retention bounds local run journals.
type Retention struct {
	MaxRuns   int `json:"max_runs"`
	MaxEvents int `json:"max_events"`
	MaxDiskMB int `json:"max_disk_mb"`
}

// Settings is the validated global preference document.
type Settings struct {
	Version       int    `json:"version"`
	Planner       string `json:"planner"`
	PlannerModel  string `json:"planner_model,omitempty"`
	ExecutorModel string `json:"executor_model,omitempty"`
	// No omitempty: explicit "" is the manual default primary and must round-trip
	// distinctly from the legacy omitted field (which loads as Auto).
	ExecutorAgent string          `json:"executor_agent"`
	Permissions   string          `json:"permissions"`
	Workspace     string          `json:"workspace,omitempty"`
	AutoCommit    bool            `json:"auto_commit"`
	GitPolicy     string          `json:"git_policy,omitempty"`
	HandsFree     bool            `json:"hands_free,omitempty"`
	Concurrency   int             `json:"concurrency"`
	LogLevel      string          `json:"log_level"`
	Privacy       Privacy         `json:"privacy"`
	Display       Display         `json:"display"`
	Keys          Keys            `json:"keys"`
	Retention     Retention       `json:"retention"`
	Favorites     []string        `json:"favorites,omitempty"`
	TrustedRepos  map[string]bool `json:"trusted_repos,omitempty"`
}

// Defaults returns the shipped defaults. Offline demo, auto-commit off,
// transcripts off, telemetry off, permissions standard.
func Defaults() Settings {
	return Settings{
		Version:       1,
		Planner:       "",
		ExecutorAgent: AgentAuto,
		Permissions:   PermissionsStandard,
		AutoCommit:    false,
		GitPolicy:     GitPolicyOff,
		Concurrency:   0,
		LogLevel:      "info",
		Privacy:       Privacy{Transcripts: false, Telemetry: false},
		Display:       Display{Theme: "harbor", Compact: false},
		Keys:          Keys{Palette: "ctrl+k", Help: "?"},
		Retention:     Retention{MaxRuns: 50, MaxEvents: 2000, MaxDiskMB: 8},
		Favorites:     []string{},
		TrustedRepos:  map[string]bool{},
	}
}

var (
	reKeyBinding = regexp.MustCompile(`^(ctrl\+[a-z]|alt\+[a-z]|[a-zA-Z0-9?/.:_\-])$`)
	reModelID    = regexp.MustCompile(`^[^\s\x00-\x1f\x7f-\x9f]+$`)
)

// Themes lists valid display themes.
func Themes() []string { return []string{"harbor", "contrast", "mono"} }

// ValidTheme reports whether name is a known theme.
func ValidTheme(name string) bool {
	for _, t := range Themes() {
		if t == name {
			return true
		}
	}
	return false
}

// LogLevels lists valid log levels.
func LogLevels() []string { return []string{"debug", "info", "warn", "error"} }

// Validate checks all settings fields and returns an actionable error.
func (s Settings) Validate() error {
	switch s.Planner {
	case "", PlannerCodex, PlannerClaude, PlannerDemo:
	default:
		return fmt.Errorf("planner must be codex, claude, demo, or empty (got %q)", s.Planner)
	}
	switch s.Permissions {
	case PermissionsStandard, PermissionsAuto:
	default:
		return fmt.Errorf("permissions must be standard or auto (got %q)", s.Permissions)
	}
	switch s.GitPolicy {
	case GitPolicyOff, GitPolicyEnd, GitPolicyStep:
	default:
		return fmt.Errorf("git_policy must be off, end, or step (got %q)", s.GitPolicy)
	}
	if s.Concurrency < 0 || s.Concurrency > 16 {
		return fmt.Errorf("concurrency must be between 0 and 16 (got %d)", s.Concurrency)
	}
	if !ValidTheme(s.Display.Theme) {
		return fmt.Errorf("theme must be one of %s (got %q)", strings.Join(Themes(), ", "), s.Display.Theme)
	}
	validLevel := false
	for _, l := range LogLevels() {
		if s.LogLevel == l {
			validLevel = true
			break
		}
	}
	if !validLevel {
		return fmt.Errorf("log level must be one of %s (got %q)", strings.Join(LogLevels(), ", "), s.LogLevel)
	}
	if s.Retention.MaxRuns < 1 || s.Retention.MaxRuns > 10000 {
		return fmt.Errorf("retention.max_runs must be 1..10000 (got %d)", s.Retention.MaxRuns)
	}
	if s.Retention.MaxEvents < 50 || s.Retention.MaxEvents > 200000 {
		return fmt.Errorf("retention.max_events must be 50..200000 (got %d)", s.Retention.MaxEvents)
	}
	if s.Retention.MaxDiskMB < 1 || s.Retention.MaxDiskMB > 1024 {
		return fmt.Errorf("retention.max_disk_mb must be 1..1024 (got %d)", s.Retention.MaxDiskMB)
	}
	if !reKeyBinding.MatchString(s.Keys.Palette) {
		return fmt.Errorf("keys.palette %q is not a valid binding (try ctrl+k or alt+p)", s.Keys.Palette)
	}
	if !reKeyBinding.MatchString(s.Keys.Help) {
		return fmt.Errorf("keys.help %q is not a valid binding (try ? or ctrl+h)", s.Keys.Help)
	}
	if s.Keys.Palette == s.Keys.Help {
		return errors.New("keys.palette and keys.help must differ")
	}
	if s.ExecutorModel != "" && !validModelID(s.ExecutorModel) {
		return fmt.Errorf("executor model ID %q contains whitespace or control characters", s.ExecutorModel)
	}
	if strings.HasPrefix(s.ExecutorModel, "-") {
		return fmt.Errorf("executor model ID %q must not start with '-'", s.ExecutorModel)
	}
	if s.PlannerModel != "" && !validModelID(s.PlannerModel) {
		return fmt.Errorf("planner model %q contains whitespace or control characters", s.PlannerModel)
	}
	if hasControl(s.ExecutorAgent) {
		return errors.New("executor agent name contains control characters")
	}
	if strings.HasPrefix(s.ExecutorAgent, "-") {
		return errors.New("executor agent name must not start with '-'")
	}
	if hasControl(s.Workspace) {
		return errors.New("workspace path contains control characters")
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

func validModelID(s string) bool {
	if !reModelID.MatchString(s) {
		return false
	}
	if strings.Count(s, "#") > 1 {
		return false
	}
	return true
}

// Normalize fills zero values that Load from older files might lack.
func (s *Settings) Normalize() {
	d := Defaults()
	if s.Version == 0 {
		s.Version = 1
	}
	if s.Permissions == "" {
		s.Permissions = d.Permissions
	}
	// Older settings documents predating capability-based routing omit the
	// agent field: LoadGlobal unmarshals into Defaults(), so the omitted field
	// keeps Auto. An explicit empty string remains the manual OpenCode default
	// primary choice (no --agent override).
	if s.GitPolicy == "" {
		if s.AutoCommit {
			s.GitPolicy = GitPolicyEnd
		} else {
			s.GitPolicy = GitPolicyOff
		}
	}
	// Legacy/direct callers may only set auto_commit=true on a struct whose
	// policy is still the default off: upgrade that to the end-of-run policy.
	if s.GitPolicy == GitPolicyOff && s.AutoCommit {
		s.GitPolicy = GitPolicyEnd
	}
	// Keep the legacy auto_commit boolean synchronized with the policy so old
	// settings files, project overrides, and CLI callers stay compatible.
	s.AutoCommit = s.GitPolicy != GitPolicyOff
	if s.LogLevel == "" {
		s.LogLevel = d.LogLevel
	}
	if s.Display.Theme == "" {
		s.Display.Theme = d.Display.Theme
	}
	if s.Keys.Palette == "" {
		s.Keys.Palette = d.Keys.Palette
	}
	if s.Keys.Help == "" {
		s.Keys.Help = d.Keys.Help
	}
	if s.Retention.MaxRuns == 0 {
		s.Retention.MaxRuns = d.Retention.MaxRuns
	}
	if s.Retention.MaxEvents == 0 {
		s.Retention.MaxEvents = d.Retention.MaxEvents
	}
	if s.Retention.MaxDiskMB == 0 {
		s.Retention.MaxDiskMB = d.Retention.MaxDiskMB
	}
	if s.Favorites == nil {
		s.Favorites = []string{}
	}
	if s.TrustedRepos == nil {
		s.TrustedRepos = map[string]bool{}
	}
}

// GlobalPath returns the global settings file path.
func GlobalPath(configDir string) string { return filepath.Join(configDir, "config.json") }

// ProjectPath returns the repository settings path for a workspace.
func ProjectPath(workspace string) string {
	return filepath.Join(workspace, ".prompthelm", "config.json")
}

// LoadGlobal loads and validates global settings, returning defaults when no
// file exists. Malformed files return an error plus defaults so callers can
// recover safely.
func LoadGlobal(configDir string) (Settings, error) {
	s := Defaults()
	path := GlobalPath(configDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		d := Defaults()
		return d, fmt.Errorf("invalid settings file %s: %w", path, err)
	}
	s.Normalize()
	if err := s.Validate(); err != nil {
		d := Defaults()
		return d, fmt.Errorf("invalid settings file %s: %w", path, err)
	}
	return s, nil
}

// SaveGlobal validates and atomically persists global settings with 0600.
func SaveGlobal(configDir string, s Settings) error {
	s.Normalize()
	if err := s.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return storage.AtomicWriteFile(GlobalPath(configDir), append(data, '\n'), 0o600)
}

// Project holds optional per-repository overrides. Pointer fields distinguish
// "unset" from zero values. Repository settings are only applied after trust.
type Project struct {
	Version       int     `json:"version"`
	Planner       *string `json:"planner,omitempty"`
	ExecutorModel *string `json:"executor_model,omitempty"`
	ExecutorAgent *string `json:"executor_agent,omitempty"`
	Permissions   *string `json:"permissions,omitempty"`
	AutoCommit    *bool   `json:"auto_commit,omitempty"`
	GitPolicy     *string `json:"git_policy,omitempty"`
	HandsFree     *bool   `json:"hands_free,omitempty"`
	Concurrency   *int    `json:"concurrency,omitempty"`
}

// LoadProject reads repository settings if present.
func LoadProject(workspace string) (Project, bool, error) {
	var p Project
	path := ProjectPath(workspace)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return p, false, nil
		}
		return p, false, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, true, fmt.Errorf("invalid repository settings: %w", err)
	}
	return p, true, nil
}

// ApplyProject overlays validated repository settings on a copy of base.
func ApplyProject(base Settings, p Project) (Settings, error) {
	out := base
	if p.Planner != nil {
		out.Planner = *p.Planner
	}
	if p.ExecutorModel != nil {
		out.ExecutorModel = *p.ExecutorModel
	}
	if p.ExecutorAgent != nil {
		out.ExecutorAgent = *p.ExecutorAgent
	}
	if p.Permissions != nil {
		out.Permissions = *p.Permissions
	}
	if p.AutoCommit != nil {
		out.AutoCommit = *p.AutoCommit
		if p.GitPolicy == nil {
			if *p.AutoCommit {
				out.GitPolicy = GitPolicyEnd
			} else {
				out.GitPolicy = GitPolicyOff
			}
		}
	}
	if p.GitPolicy != nil {
		out.GitPolicy = *p.GitPolicy
		out.AutoCommit = *p.GitPolicy != GitPolicyOff
	}
	if p.HandsFree != nil {
		out.HandsFree = *p.HandsFree
	}
	if p.Concurrency != nil {
		out.Concurrency = *p.Concurrency
	}
	out.Normalize()
	if err := out.Validate(); err != nil {
		return base, fmt.Errorf("repository settings rejected: %w", err)
	}
	return out, nil
}

// SaveProject validates a repository override (against base) and writes it
// atomically to .prompthelm/config.json with 0600 permissions.
func SaveProject(workspace string, base Settings, p Project) error {
	if workspace == "" {
		return errors.New("no workspace")
	}
	if _, err := ApplyProject(base, p); err != nil {
		return err
	}
	p.Version = 1
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return storage.AtomicWriteFile(ProjectPath(workspace), append(data, '\n'), 0o600)
}

// IsTrusted reports whether repository settings at workspace are trusted.
func (s Settings) IsTrusted(workspace string) bool {
	return s.TrustedRepos[workspace]
}

// Trust records trust for a workspace path (canonicalized by caller).
func (s *Settings) Trust(workspace string) {
	if s.TrustedRepos == nil {
		s.TrustedRepos = map[string]bool{}
	}
	s.TrustedRepos[workspace] = true
}

// ToggleFavorite adds or removes a model ID from favorites.
func (s *Settings) ToggleFavorite(modelID string) bool {
	for i, f := range s.Favorites {
		if f == modelID {
			s.Favorites = append(s.Favorites[:i], s.Favorites[i+1:]...)
			return false
		}
	}
	s.Favorites = append(s.Favorites, modelID)
	return true
}

// IsFavorite reports whether a model ID is favorited.
func (s Settings) IsFavorite(modelID string) bool {
	for _, f := range s.Favorites {
		if f == modelID {
			return true
		}
	}
	return false
}

// DefaultWorkspace returns the configured workspace default or the current
// directory when blank.
func (s Settings) DefaultWorkspace(cwd string) string {
	if strings.TrimSpace(s.Workspace) != "" {
		return s.Workspace
	}
	return cwd
}

// TrustedList returns trusted repository paths sorted for settings display.
func (s Settings) TrustedList() []string {
	out := make([]string, 0, len(s.TrustedRepos))
	for k, v := range s.TrustedRepos {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// GitPolicies lists valid commit policies.
func GitPolicies() []string { return []string{GitPolicyOff, GitPolicyEnd, GitPolicyStep} }

// ValidGitPolicy reports whether policy is known.
func ValidGitPolicy(policy string) bool {
	for _, p := range GitPolicies() {
		if p == policy {
			return true
		}
	}
	return false
}
