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
	"strconv"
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
	KeepAwake     bool            `json:"keep_awake,omitempty"`
	Delegation    bool            `json:"delegation"`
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
		Delegation:    true,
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

// Numeric bounds shared by validation, the TUI, and CLI help/options.
const (
	ConcurrencyMin = 0
	ConcurrencyMax = 16

	RetentionMaxRunsMin   = 1
	RetentionMaxRunsMax   = 10000
	RetentionMaxEventsMin = 50
	RetentionMaxEventsMax = 200000
	RetentionMaxDiskMBMin = 1
	RetentionMaxDiskMBMax = 1024
)

// Setting field kinds exposed by option discovery.
const (
	FieldChoice = "choice"
	FieldBool   = "bool"
	FieldInt    = "int"
	FieldText   = "text"
)

// FieldSpec is the authoritative, user-facing description of one setting:
// accepted finite choices, numeric bounds, default, and format guidance. The
// TUI and CLI derive their option discovery from this list so displayed choices
// cannot drift from validation.
type FieldSpec struct {
	Key            string
	Label          string
	Kind           string
	Choices        []string
	DynamicChoices bool // true when additional discovered values are accepted
	DefaultValue   string
	Min            int
	Max            int
	HasRange       bool
	Format         string
	Hint           string
}

// PlannerChoices lists accepted planner values, including the empty automatic
// choice that resolves to demo.
func PlannerChoices() []string { return []string{PlannerCodex, PlannerClaude, PlannerDemo, ""} }

// ValidPlanner reports whether value is an accepted planner setting.
func ValidPlanner(value string) bool { return containsString(PlannerChoices(), value) }

// PermissionsChoices lists accepted permission modes.
func PermissionsChoices() []string {
	return []string{PermissionsStandard, PermissionsAuto}
}

// ValidPermissions reports whether value is an accepted permission mode.
func ValidPermissions(value string) bool {
	return containsString(PermissionsChoices(), value)
}

// Themes lists valid display themes.
func Themes() []string { return []string{"harbor", "contrast", "mono"} }

// ValidTheme reports whether name is a known theme.
func ValidTheme(name string) bool {
	return containsString(Themes(), name)
}

// LogLevels lists valid log levels.
func LogLevels() []string { return []string{"debug", "info", "warn", "error"} }

// ValidLogLevel reports whether level is a known log level.
func ValidLogLevel(level string) bool { return containsString(LogLevels(), level) }

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// FieldSpecs returns every user-facing setting definition in stable order.
// Legacy/reserved compatibility keys are included so the CLI can explain them,
// even where the TUI only shows canonical rows.
func FieldSpecs() []FieldSpec {
	return []FieldSpec{
		{
			Key: "planner", Label: "Planner", Kind: FieldChoice,
			Choices: PlannerChoices(), DefaultValue: "",
			Hint: "Planning adapter; empty auto-selects demo. Only one planner is required.",
		},
		{
			Key: "planner_model", Label: "Planner model", Kind: FieldText,
			DefaultValue: "", Format: "Free-form planner model ID; no whitespace or control characters; optional single #variant.",
			Hint: "Optional model passed to the planner CLI; empty uses its default.",
		},
		{
			Key: "executor_model", Label: "Destination model", Kind: FieldText,
			DefaultValue: "", Format: "provider/model (extra slashes preserved), optional #variant; no whitespace/control characters; must not start with '-'.",
			Hint: "OpenCode provider/model; press enter to browse discovered models.",
		},
		{
			Key: "executor_agent", Label: "Executor agent", Kind: FieldChoice,
			Choices: []string{AgentAuto, ""}, DynamicChoices: true, DefaultValue: AgentAuto,
			Format: "auto, empty (default primary), or any discovered OpenCode agent name; no control characters; must not start with '-'.",
			Hint:   "auto routes from discovered OpenCode capabilities; empty uses the default primary; press enter to browse agents.",
		},
		{
			Key: "permissions", Label: "Permissions", Kind: FieldChoice,
			Choices: PermissionsChoices(), DefaultValue: PermissionsStandard,
			Hint: "standard omits --auto (non-interactive asks auto-reject); auto passes --auto.",
		},
		{
			Key: "git_policy", Label: "Git commit policy", Kind: FieldChoice,
			Choices: GitPolicies(), DefaultValue: GitPolicyOff,
			Hint: "off keeps changes uncommitted; end commits changed paths after a completed run; step commits at observed step boundaries.",
		},
		{
			Key: "workspace", Label: "Default workspace", Kind: FieldText,
			DefaultValue: "", Format: "Directory path; no control characters. Empty uses the launch working directory.",
			Hint: "Directory used as the default working directory; empty uses launch cwd.",
		},
		{
			Key: "auto_commit", Label: "Auto-commit (legacy)", Kind: FieldBool,
			Choices: []string{"false", "true"}, DefaultValue: "false",
			Hint: "Legacy compatibility boolean kept synchronized with git_policy.",
		},
		{
			Key: "hands_free", Label: "Setup mode (hands-free)", Kind: FieldBool,
			Choices: []string{"false", "true"}, DefaultValue: "false",
			Hint: "Opt-in: auto-plan, resolve questions with assumptions, auto-approve, and execute. Toggle per session with /hands-free or h on approval.",
		},
		{
			Key: "keep_awake", Label: "Keep-awake (macOS)", Kind: FieldBool,
			Choices: []string{"false", "true"}, DefaultValue: "false",
			Hint: "Opt-in macOS idle-sleep prevention while workloads run (off by default). Uses caffeinate -i; display may sleep and screen lock still works. Closed lid requires macOS closed-display mode: power, external display, and external keyboard/mouse. Uses more battery and generates heat; keep vents clear. Does not override lid-close sleep, low battery, or thermal sleep.",
		},
		{
			Key: "delegation", Label: "Delegation", Kind: FieldBool,
			Choices: []string{"false", "true"}, DefaultValue: "true",
			Hint: "Route matching work to capability-matched specialist subagents; false keeps execution primary-only with no subagents.",
		},
		{
			Key: "concurrency", Label: "Concurrency", Kind: FieldInt,
			DefaultValue: "0", Min: ConcurrencyMin, Max: ConcurrencyMax, HasRange: true,
			Hint: "Maximum concurrent delegated subagents; 0 uses the OpenCode default.",
		},
		{
			Key: "log_level", Label: "Log level", Kind: FieldChoice,
			Choices: LogLevels(), DefaultValue: "info",
			Hint: "Reserved compatibility field; local output is not filtered by level yet.",
		},
		{
			Key: "theme", Label: "Theme", Kind: FieldChoice,
			Choices: Themes(), DefaultValue: "harbor",
			Hint: "harbor is the default, contrast increases contrast, mono uses no color.",
		},
		{
			Key: "compact", Label: "Compact layout", Kind: FieldBool,
			Choices: []string{"false", "true"}, DefaultValue: "false",
			Hint: "Reserved compatibility flag; dense layout is chosen from terminal size.",
		},
		{
			Key: "transcripts", Label: "Transcripts", Kind: FieldBool,
			Choices: []string{"false", "true"}, DefaultValue: "false",
			Hint: "Opt-in redacted local transcript persistence (off by default).",
		},
		{
			Key: "telemetry", Label: "Telemetry (reserved)", Kind: FieldBool,
			Choices: []string{"false", "true"}, DefaultValue: "false",
			Hint: "Reserved compatibility field; no telemetry is sent.",
		},
		{
			Key: "key_palette", Label: "Palette key", Kind: FieldText,
			DefaultValue: "ctrl+k", Format: "ctrl+k, alt+p, or a single character (A-Z, a-z, 0-9, ? / . : _ -); must differ from the Help key.",
			Hint: "Binding for the command palette, e.g. ctrl+k or alt+p.",
		},
		{
			Key: "key_help", Label: "Help key", Kind: FieldText,
			DefaultValue: "?", Format: "ctrl+h, ?, or a single character (A-Z, a-z, 0-9, ? / . : _ -); must differ from the Palette key.",
			Hint: "Binding for help, e.g. ? or ctrl+h. Must differ from palette key.",
		},
		{
			Key: "retention_max_runs", Label: "Retention: max runs", Kind: FieldInt,
			DefaultValue: "50", Min: RetentionMaxRunsMin, Max: RetentionMaxRunsMax, HasRange: true,
			Hint: "Oldest run journals are pruned beyond this count.",
		},
		{
			Key: "retention_max_events", Label: "Retention: max events", Kind: FieldInt,
			DefaultValue: "2000", Min: RetentionMaxEventsMin, Max: RetentionMaxEventsMax, HasRange: true,
			Hint: "Per-run event history bound stored in journals.",
		},
		{
			Key: "retention_max_disk_mb", Label: "Retention: max disk MB", Kind: FieldInt,
			DefaultValue: "8", Min: RetentionMaxDiskMBMin, Max: RetentionMaxDiskMBMax, HasRange: true,
			Hint: "Total run-journal disk budget.",
		},
		{
			Key: "favorites", Label: "Favorite models", Kind: FieldText,
			DefaultValue: "", Format: "Comma-separated model IDs (provider/model or provider/team/model#variant).",
			Hint: "Comma-separated model IDs marked with ★ in the model picker.",
		},
	}
}

// FieldSpecFor returns the authoritative spec for key.
func FieldSpecFor(key string) (FieldSpec, bool) {
	for _, f := range FieldSpecs() {
		if f.Key == key {
			return f, true
		}
	}
	return FieldSpec{}, false
}

// ParseSettingInt parses a bounded integer setting using its FieldSpec range
// so CLI and TUI validation share the same limits and error wording.
func ParseSettingInt(key, value string) (int, error) {
	spec, ok := FieldSpecFor(key)
	if !ok {
		return 0, fmt.Errorf("unknown setting %q", key)
	}
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		if spec.HasRange {
			return 0, fmt.Errorf("%s must be an integer %d..%d", key, spec.Min, spec.Max)
		}
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	if spec.HasRange && (n < spec.Min || n > spec.Max) {
		return 0, fmt.Errorf("%s must be between %d and %d (got %d)", key, spec.Min, spec.Max, n)
	}
	return n, nil
}

// DefaultValue returns the shipped default for key as a parseable string.
func DefaultValue(key string) (string, bool) {
	f, ok := FieldSpecFor(key)
	if !ok {
		return "", false
	}
	return f.DefaultValue, true
}

// Validate checks all settings fields and returns an actionable error.
func (s Settings) Validate() error {
	if !ValidPlanner(s.Planner) {
		return fmt.Errorf("planner must be codex, claude, demo, or empty (got %q)", s.Planner)
	}
	if !ValidPermissions(s.Permissions) {
		return fmt.Errorf("permissions must be standard or auto (got %q)", s.Permissions)
	}
	if !ValidGitPolicy(s.GitPolicy) {
		return fmt.Errorf("git_policy must be off, end, or step (got %q)", s.GitPolicy)
	}
	if s.Concurrency < ConcurrencyMin || s.Concurrency > ConcurrencyMax {
		return fmt.Errorf("concurrency must be between %d and %d (got %d)", ConcurrencyMin, ConcurrencyMax, s.Concurrency)
	}
	if !ValidTheme(s.Display.Theme) {
		return fmt.Errorf("theme must be one of %s (got %q)", strings.Join(Themes(), ", "), s.Display.Theme)
	}
	if !ValidLogLevel(s.LogLevel) {
		return fmt.Errorf("log level must be one of %s (got %q)", strings.Join(LogLevels(), ", "), s.LogLevel)
	}
	if s.Retention.MaxRuns < RetentionMaxRunsMin || s.Retention.MaxRuns > RetentionMaxRunsMax {
		return fmt.Errorf("retention.max_runs must be %d..%d (got %d)", RetentionMaxRunsMin, RetentionMaxRunsMax, s.Retention.MaxRuns)
	}
	if s.Retention.MaxEvents < RetentionMaxEventsMin || s.Retention.MaxEvents > RetentionMaxEventsMax {
		return fmt.Errorf("retention.max_events must be %d..%d (got %d)", RetentionMaxEventsMin, RetentionMaxEventsMax, s.Retention.MaxEvents)
	}
	if s.Retention.MaxDiskMB < RetentionMaxDiskMBMin || s.Retention.MaxDiskMB > RetentionMaxDiskMBMax {
		return fmt.Errorf("retention.max_disk_mb must be %d..%d (got %d)", RetentionMaxDiskMBMin, RetentionMaxDiskMBMax, s.Retention.MaxDiskMB)
	}
	if !reKeyBinding.MatchString(s.Keys.Palette) {
		return fmt.Errorf("keys.palette %q is not a valid binding — use ctrl+k, alt+p, or one character (got %q)", s.Keys.Palette, s.Keys.Palette)
	}
	if !reKeyBinding.MatchString(s.Keys.Help) {
		return fmt.Errorf("keys.help %q is not a valid binding — use ?, ctrl+h, or one character (got %q)", s.Keys.Help, s.Keys.Help)
	}
	if s.Keys.Palette == s.Keys.Help {
		return fmt.Errorf("keys.palette and keys.help must differ — both are %q; choose another value for one", s.Keys.Palette)
	}
	if s.ExecutorModel != "" && !validModelID(s.ExecutorModel) {
		return fmt.Errorf("executor model ID %q contains whitespace or control characters; use provider/model with optional single #variant (got %q)", s.ExecutorModel, s.ExecutorModel)
	}
	if strings.HasPrefix(s.ExecutorModel, "-") {
		return fmt.Errorf("executor model ID %q must not start with '-'; use provider/model (got %q)", s.ExecutorModel, s.ExecutorModel)
	}
	if s.PlannerModel != "" && !validModelID(s.PlannerModel) {
		return fmt.Errorf("planner model %q contains whitespace or control characters; use a model ID without spaces (got %q)", s.PlannerModel, s.PlannerModel)
	}
	if hasControl(s.ExecutorAgent) {
		return errors.New("executor agent name contains control characters; use auto, empty, or a discovered agent name")
	}
	if strings.HasPrefix(s.ExecutorAgent, "-") {
		return errors.New("executor agent name must not start with '-' — use auto, empty, or a discovered agent name")
	}
	if hasControl(s.Workspace) {
		return errors.New("workspace path contains control characters; use a plain directory path or empty for launch cwd")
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
	//
	// Delegation likewise defaults to enabled: LoadGlobal unmarshals into
	// Defaults(), so legacy files that omit the field keep true while an
	// explicit false round-trips distinctly. Normalize therefore does not
	// force Delegation true on a bare zero-value Settings struct.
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
	Delegation    *bool   `json:"delegation,omitempty"`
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
	if p.Delegation != nil {
		out.Delegation = *p.Delegation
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
