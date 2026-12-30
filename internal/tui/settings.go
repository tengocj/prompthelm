package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
)

// globalSettingDefs defines the TUI settings rows. Legacy and reserved keys
// (auto_commit, concurrency, log_level, compact, telemetry) remain accepted by
// the CLI and config files for compatibility without cluttering this list.
func globalSettingDefs() []settingDef {
	return []settingDef{
		{Key: "planner", Label: "Planner", Kind: "cycle", Cycle: settings.PlannerChoices(), Hint: "Planning adapter (empty auto-selects demo). Only one planner is required."},
		{Key: "planner_model", Label: "Planner model", Kind: "text", Hint: "Optional model passed to the planner CLI; empty uses its default."},
		{Key: "executor_model", Label: "Destination model", Kind: "model", Hint: "OpenCode provider/model (IDs with multiple slashes are kept verbatim; #variant supported)."},
		{Key: "executor_agent", Label: "Executor agent", Kind: "agent", Hint: "auto routes from discovered OpenCode capabilities; pick an agent to override; empty uses its default primary."},
		{Key: "permissions", Label: "Permissions", Kind: "cycle", Cycle: settings.PermissionsChoices(), Hint: "standard omits --auto (non-interactive runs auto-reject asks); auto passes --auto."},
		{Key: "git_policy", Label: "Git commit policy", Kind: "cycle", Cycle: settings.GitPolicies(), Hint: "off keeps changes uncommitted; end commits changed paths after a completed run; step commits at observed step boundaries."},
		{Key: "workspace", Label: "Default workspace", Kind: "text", Hint: "Directory used as default working directory; empty uses the launch cwd."},
		{Key: "hands_free", Label: "Setup mode (hands-free)", Kind: "bool", Hint: "Opt-in: auto-plan, auto-resolve questions with assumptions, auto-approve, and execute. Toggle per session with /hands-free or h on approval."},
		{Key: "delegation", Label: "Delegation", Kind: "bool", Hint: "Route matching work to capability-matched specialist subagents; off keeps execution primary-only with no subagents."},
		{Key: "theme", Label: "Theme", Kind: "cycle", Cycle: ThemeNames(), Hint: "harbor, contrast, or mono (mono uses no color)."},
		{Key: "keep_awake", Label: "Keep-awake (macOS)", Kind: "bool", Hint: "Opt-in macOS idle-sleep prevention while workloads run (off by default): caffeinate -i lets the display sleep and preserves screen locking. Closed lid needs macOS closed-display mode (power + external display + external keyboard/mouse); uses more battery/heat and never overrides forced sleep."},
		{Key: "transcripts", Label: "Transcripts", Kind: "bool", Hint: "Opt-in redacted local transcript persistence (off by default)."},
		{Key: "favorites", Label: "Favorite models", Kind: "text", Hint: "Comma-separated model IDs marked with ★ in the model picker."},
		{Key: "key_palette", Label: "Palette key", Kind: "text", Hint: "Binding for the command palette, e.g. ctrl+k or alt+p."},
		{Key: "key_help", Label: "Help key", Kind: "text", Hint: "Binding for help, e.g. ? or ctrl+h. Must differ from palette key."},
		{Key: "retention_max_runs", Label: "Retention: max runs", Kind: "int", Hint: "Oldest run journals are pruned beyond this count."},
		{Key: "retention_max_events", Label: "Retention: max events", Kind: "int", Hint: "Per-run event history bound stored in journals."},
		{Key: "retention_max_disk_mb", Label: "Retention: max disk MB", Kind: "int", Hint: "Total run-journal disk budget."},
	}
}

func repoSettingDefs() []settingDef {
	return []settingDef{
		{Key: "planner", Label: "Planner", Kind: "cycle", Cycle: settings.PlannerChoices(), Hint: "Repository override for the planning adapter."},
		{Key: "executor_model", Label: "Destination model", Kind: "model", Hint: "Repository override for the OpenCode model."},
		{Key: "executor_agent", Label: "Executor agent", Kind: "agent", Hint: "Repository override for the OpenCode agent."},
		{Key: "permissions", Label: "Permissions", Kind: "cycle", Cycle: settings.PermissionsChoices(), Hint: "Repository override for permissions."},
		{Key: "git_policy", Label: "Git commit policy", Kind: "cycle", Cycle: settings.GitPolicies(), Hint: "Repository override for the commit policy (off, end, or step)."},
		{Key: "hands_free", Label: "Setup mode (hands-free)", Kind: "bool", Hint: "Repository override for hands-free setup mode."},
		{Key: "delegation", Label: "Delegation", Kind: "bool", Hint: "Repository override for capability-based subagent delegation."},
	}
}

func (m *Model) settingDefs() []settingDef {
	if m.setScope == "repo" {
		return repoSettingDefs()
	}
	return globalSettingDefs()
}

// settingChoice is one selectable value in the settings choice chooser.
type settingChoice struct {
	Value  string
	Label  string
	Detail string
}

// displaySettingValue renders a parseable setting value for people without
// changing the persisted representation.
func displaySettingValue(key, raw string) string {
	switch key {
	case "planner":
		if raw == "" {
			return "(auto → demo)"
		}
	case "planner_model":
		if raw == "" {
			return "(auto)"
		}
	case "executor_model":
		if raw == "" {
			return "(none)"
		}
	case "executor_agent":
		if raw == settings.AgentAuto {
			return "auto (capability routing)"
		}
		if raw == "" {
			return "(default primary)"
		}
	case "workspace":
		if raw == "" {
			return "(launch cwd)"
		}
	case "favorites":
		if raw == "" {
			return "(none)"
		}
	case "auto_commit", "hands_free", "keep_awake", "delegation", "compact", "transcripts", "telemetry":
		b, err := strconv.ParseBool(raw)
		if err == nil {
			return onOff(b)
		}
	case "concurrency":
		if raw == "0" {
			return "0 (OpenCode default)"
		}
	}
	return raw
}

func settingDefByKey(defs []settingDef, key string) (settingDef, bool) {
	for _, d := range defs {
		if d.Key == key {
			return d, true
		}
	}
	return settingDef{}, false
}

func settingDefaultDisplay(key string) string {
	spec, ok := settings.FieldSpecFor(key)
	if !ok {
		return ""
	}
	return displaySettingValue(key, spec.DefaultValue)
}

func settingChoiceText(key, value string) (label, detail string) {
	switch key {
	case "planner":
		switch value {
		case settings.PlannerCodex:
			return "codex", "OpenAI via Codex (read-only sandbox)"
		case settings.PlannerClaude:
			return "claude", "Anthropic via Claude (read-only plan mode)"
		case settings.PlannerDemo:
			return "demo", "Built-in deterministic offline planner"
		default:
			return "(auto → demo)", "No planner pin; resolves to the offline demo planner"
		}
	case "permissions":
		if value == settings.PermissionsAuto {
			return value, "Pass --auto; non-interactive permission asks are approved"
		}
		return value, "Omit --auto; non-interactive permission asks are auto-rejected"
	case "git_policy":
		switch value {
		case settings.GitPolicyEnd:
			return value, "Commit changed paths once after a completed run"
		case settings.GitPolicyStep:
			return value, "Commit at observed step boundaries plus trailing changes"
		default:
			return value, "Observe only; keep changes uncommitted"
		}
	case "theme":
		switch value {
		case "contrast":
			return value, "High-contrast palette"
		case "mono":
			return value, "No color; text labels remain"
		default:
			return value, "Default adaptive palette"
		}
	case "log_level":
		return value, "Reserved compatibility field; local output is not filtered yet"
	case "delegation":
		if value == "true" {
			return "on (true)", "Delegate matching work to specialist subagents; skip delegation for simple tasks"
		}
		return "off (false)", "Primary agent only; do not spawn subagents"
	case "keep_awake":
		if value == "true" {
			return "on (true)", "Prevent macOS idle sleep while workloads run; display may sleep and screen lock still works; closed lid needs macOS closed-display mode"
		}
		return "off (false)", "No idle-sleep assertion; normal macOS sleep behavior"
	case "hands_free", "auto_commit", "compact", "transcripts", "telemetry":
		if value == "true" {
			return "on (true)", "Enabled"
		}
		return "off (false)", "Disabled"
	case "executor_agent":
		if value == settings.AgentAuto {
			return "auto (capability routing)", "Choose from freshly discovered OpenCode capabilities"
		}
		return "(default primary)", "Manual: pass no --agent override"
	}
	return value, ""
}

// settingChoicesFor returns the finite selectable values for a row. Bool rows
// expose both true and false explicitly instead of toggling invisibly.
func settingChoicesFor(def settingDef) []settingChoice {
	values := def.Cycle
	if def.Kind == "bool" {
		if spec, ok := settings.FieldSpecFor(def.Key); ok && len(spec.Choices) > 0 {
			values = spec.Choices
		} else {
			values = []string{"false", "true"}
		}
	}
	out := make([]settingChoice, 0, len(values))
	for _, v := range values {
		label, detail := settingChoiceText(def.Key, v)
		out = append(out, settingChoice{Value: v, Label: label, Detail: detail})
	}
	return out
}

func (m *Model) openSettingChoice(def settingDef) {
	m.setChoiceKey = def.Key
	m.setChoiceOpts = settingChoicesFor(def)
	m.setChoiceOpen = true
	m.setChoiceOffset = 0
	m.errMsg = ""
	cur := m.currentRawValue(def.Key)
	m.setChoiceIdx = 0
	for i, c := range m.setChoiceOpts {
		if c.Value == cur {
			m.setChoiceIdx = i
			break
		}
	}
}

func (m *Model) closeSettingChoice() {
	m.setChoiceOpen = false
	m.setChoiceKey = ""
	m.setChoiceOpts = nil
	m.setChoiceIdx = 0
	m.setChoiceOffset = 0
	m.settingsZones = nil
}

func (m *Model) updateSettingChoice(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	opts := m.setChoiceOpts
	if len(opts) == 0 {
		m.closeSettingChoice()
		return m, nil
	}
	if m.setChoiceIdx < 0 {
		m.setChoiceIdx = 0
	}
	if m.setChoiceIdx >= len(opts) {
		m.setChoiceIdx = len(opts) - 1
	}
	switch key {
	case "esc", "q":
		m.closeSettingChoice()
		return m, nil
	case "up", "k", "left", "h":
		if m.setChoiceIdx > 0 {
			m.setChoiceIdx--
		}
		return m, nil
	case "down", "j", "right", "l":
		if m.setChoiceIdx < len(opts)-1 {
			m.setChoiceIdx++
		}
		return m, nil
	case "home":
		m.setChoiceIdx = 0
		return m, nil
	case "end":
		m.setChoiceIdx = len(opts) - 1
		return m, nil
	case "pgup":
		m.setChoiceIdx = max(0, m.setChoiceIdx-6)
		return m, nil
	case "pgdown":
		m.setChoiceIdx = min(len(opts)-1, m.setChoiceIdx+6)
		return m, nil
	case "enter", " ":
		return m.applySettingChoice(m.setChoiceIdx)
	}
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		idx := int(key[0] - '1')
		if idx >= 0 && idx < len(opts) {
			m.setChoiceIdx = idx
		}
	}
	return m, nil
}

func (m *Model) applySettingChoice(idx int) (tea.Model, tea.Cmd) {
	opts := m.setChoiceOpts
	if idx < 0 || idx >= len(opts) {
		return m, nil
	}
	key := m.setChoiceKey
	defs := m.settingDefs()
	def, ok := settingDefByKey(defs, key)
	if !ok {
		m.closeSettingChoice()
		return m, nil
	}
	chosen := opts[idx]
	if err := m.applySetting(key, chosen.Value); err != nil {
		m.setChoiceIdx = idx
		return m, m.setError(err.Error())
	}
	m.closeSettingChoice()
	return m, m.setStatus("Saved " + def.Label + " = " + m.settingValue(key))
}

func (m *Model) applySettingZone(z clickZone) (tea.Model, tea.Cmd) {
	if m.setChoiceOpen {
		return m.applySettingChoice(z.Index)
	}
	if z.Index < 0 || z.Index >= len(m.settingDefs()) {
		return m, nil
	}
	m.setIdx = z.Index
	return m.activateSetting()
}

// settingHelpLines explains a row's accepted values or format, default, and
// current selection. Finite values list every accepted option; free-form rows
// show format guidance without implying an exhaustive list.
func (m *Model) settingHelpLines(def settingDef, width int) []string {
	width = max(16, width)
	var plain []string
	add := func(text string) {
		plain = append(plain, wrapPlain(text, width)...)
	}
	add("  " + def.Hint)
	spec, hasSpec := settings.FieldSpecFor(def.Key)
	switch def.Kind {
	case "cycle":
		labels := make([]string, 0, len(def.Cycle))
		for _, v := range def.Cycle {
			l, _ := settingChoiceText(def.Key, v)
			labels = append(labels, l)
		}
		add("  Choices: " + strings.Join(labels, " · "))
	case "bool":
		add("  Choices: off (false) · on (true)")
	case "int":
		if hasSpec && spec.HasRange {
			add(fmt.Sprintf("  Range: %d..%d (integer) · Default: %s", spec.Min, spec.Max, settingDefaultDisplay(def.Key)))
		} else {
			add("  Format: integer")
		}
	case "model":
		if hasSpec && spec.Format != "" {
			add("  Format: " + spec.Format)
		}
		add("  Choices: discovered OpenCode models (press enter to browse; empty is unfiltered default)")
	case "agent":
		if hasSpec && spec.Format != "" {
			add("  Format: " + spec.Format)
		}
		add("  Choices: auto · (default primary) · discovered OpenCode agents (press enter to browse)")
	default:
		if hasSpec && spec.Format != "" {
			add("  Format: " + spec.Format)
		}
	}
	if hasSpec && def.Kind != "int" {
		add("  Default: " + settingDefaultDisplay(def.Key))
	} else if hasSpec && def.Kind == "int" && !spec.HasRange {
		add("  Default: " + settingDefaultDisplay(def.Key))
	}
	if def.Key == "key_palette" {
		add("  Restriction: must differ from Help key (currently " + m.svc.Settings.Keys.Help + ")")
	}
	if def.Key == "key_help" {
		add("  Restriction: must differ from Palette key (currently " + m.svc.Settings.Keys.Palette + ")")
	}
	if m.setScope == "repo" {
		switch def.Key {
		case "planner", "executor_model", "executor_agent", "permissions", "git_policy", "hands_free", "delegation":
			add("  Repository: choose a value to override; press u to clear the override and inherit global")
		}
	}
	lines := make([]string, 0, len(plain))
	for _, l := range plain {
		lines = append(lines, clipANSI(m.st.Subtle.Render(clipPlain(l, width)), width))
	}
	return lines
}

func (m *Model) settingDefaultMarker(def settingDef) string {
	raw := m.currentRawValue(def.Key)
	spec, ok := settings.FieldSpecFor(def.Key)
	if !ok {
		return ""
	}
	if raw == spec.DefaultValue {
		return " · default"
	}
	if m.setScope != "repo" {
		return " · custom"
	}
	return ""
}

func (m *Model) globalSettingValue(key string) (raw string, display string) {
	g := m.svc.Global
	switch key {
	case "planner":
		if g.Planner == "" {
			return "", "(auto → demo)"
		}
		return g.Planner, g.Planner
	case "planner_model":
		if g.PlannerModel == "" {
			return "", "(auto)"
		}
		return g.PlannerModel, g.PlannerModel
	case "executor_model":
		if g.ExecutorModel == "" {
			return "", "(none)"
		}
		return g.ExecutorModel, g.ExecutorModel
	case "executor_agent":
		if g.ExecutorAgent == settings.AgentAuto {
			return settings.AgentAuto, "auto (capability routing)"
		}
		if g.ExecutorAgent == "" {
			return "", "(default primary)"
		}
		return g.ExecutorAgent, g.ExecutorAgent
	case "permissions":
		return g.Permissions, g.Permissions
	case "workspace":
		if g.Workspace == "" {
			return "", "(launch cwd)"
		}
		return g.Workspace, g.Workspace
	case "auto_commit":
		return strconv.FormatBool(g.AutoCommit), onOff(g.AutoCommit)
	case "concurrency":
		if g.Concurrency == 0 {
			return "0", "0 (OpenCode default)"
		}
		return strconv.Itoa(g.Concurrency), strconv.Itoa(g.Concurrency)
	case "log_level":
		return g.LogLevel, g.LogLevel
	case "theme":
		return g.Display.Theme, g.Display.Theme
	case "compact":
		return strconv.FormatBool(g.Display.Compact), onOff(g.Display.Compact)
	case "transcripts":
		return strconv.FormatBool(g.Privacy.Transcripts), onOff(g.Privacy.Transcripts)
	case "telemetry":
		return strconv.FormatBool(g.Privacy.Telemetry), onOff(g.Privacy.Telemetry) + " (reserved)"
	case "key_palette":
		return g.Keys.Palette, g.Keys.Palette
	case "key_help":
		return g.Keys.Help, g.Keys.Help
	case "retention_max_runs":
		return strconv.Itoa(g.Retention.MaxRuns), strconv.Itoa(g.Retention.MaxRuns)
	case "retention_max_events":
		return strconv.Itoa(g.Retention.MaxEvents), strconv.Itoa(g.Retention.MaxEvents)
	case "retention_max_disk_mb":
		return strconv.Itoa(g.Retention.MaxDiskMB), strconv.Itoa(g.Retention.MaxDiskMB)
	case "favorites":
		raw = strings.Join(g.Favorites, ", ")
		display = raw
		if display == "" {
			display = "(none)"
		}
		return raw, display
	case "git_policy":
		p := g.GitPolicy
		if p == "" {
			if g.AutoCommit {
				p = settings.GitPolicyEnd
			} else {
				p = settings.GitPolicyOff
			}
		}
		return p, p
	case "hands_free":
		return strconv.FormatBool(g.HandsFree), onOff(g.HandsFree)
	case "keep_awake":
		return strconv.FormatBool(g.KeepAwake), onOff(g.KeepAwake) + " · " + m.keepAwakeStatusLine()
	case "delegation":
		return strconv.FormatBool(g.Delegation), onOff(g.Delegation)
	}
	return "", ""
}

func (m *Model) repoSettingValue(key string) (isOverride bool, display string) {
	p := m.setProject
	eff := m.svc.Settings
	switch key {
	case "planner":
		if p.Planner != nil {
			return true, *p.Planner
		}
		return false, "(inherit: " + effOr(eff.Planner, "auto → demo") + ")"
	case "executor_model":
		if p.ExecutorModel != nil {
			return true, *p.ExecutorModel
		}
		return false, "(inherit: " + effOr(eff.ExecutorModel, "none") + ")"
	case "executor_agent":
		if p.ExecutorAgent != nil {
			if *p.ExecutorAgent == settings.AgentAuto {
				return true, "auto (capability routing)"
			}
			if *p.ExecutorAgent == "" {
				return true, "(default primary)"
			}
			return true, *p.ExecutorAgent
		}
		return false, "(inherit: " + effOr(eff.ExecutorAgent, "default primary") + ")"
	case "permissions":
		if p.Permissions != nil {
			return true, *p.Permissions
		}
		return false, "(inherit: " + eff.Permissions + ")"
	case "auto_commit":
		if p.AutoCommit != nil {
			return true, onOff(*p.AutoCommit)
		}
		return false, "(inherit: " + onOff(eff.AutoCommit) + ")"
	case "concurrency":
		if p.Concurrency != nil {
			return true, strconv.Itoa(*p.Concurrency)
		}
		return false, fmt.Sprintf("(inherit: %d)", eff.Concurrency)
	case "git_policy":
		if p.GitPolicy != nil {
			return true, *p.GitPolicy
		}
		if p.AutoCommit != nil {
			if *p.AutoCommit {
				return true, settings.GitPolicyEnd
			}
			return true, settings.GitPolicyOff
		}
		return false, "(inherit: " + effOr(eff.GitPolicy, settings.GitPolicyOff) + ")"
	case "hands_free":
		if p.HandsFree != nil {
			return true, onOff(*p.HandsFree)
		}
		return false, "(inherit: " + onOff(eff.HandsFree) + ")"
	case "delegation":
		if p.Delegation != nil {
			return true, onOff(*p.Delegation)
		}
		return false, "(inherit: " + onOff(eff.Delegation) + ")"
	}
	return false, ""
}

func effOr(s, fb string) string {
	if s == "" {
		return fb
	}
	return s
}

func (m *Model) settingValue(key string) string {
	if m.setScope == "repo" {
		_, d := m.repoSettingValue(key)
		return d
	}
	_, d := m.globalSettingValue(key)
	return d
}

func (m *Model) updateSettings(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.setChoiceOpen {
		return m.updateSettingChoice(msg)
	}
	defs := m.settingDefs()
	switch msg.String() {
	case "esc", "q":
		ret := m.settingsReturn
		if ret == "" || ret == ModeSettings {
			ret = ModeHome
		}
		m.settingsReturn = ModeHome
		m.mode = ret
		m.closeSettingChoice()
		if ret == ModeHome {
			m.composer.Focus(true)
		}
	case "p":
		if m.setScope == "repo" {
			m.setScope = "global"
		} else {
			m.setScope = "repo"
			m.setProject, m.setHasProj, _ = settings.LoadProject(m.workspace)
			if m.setProject.Version == 0 {
				m.setProject.Version = 1
			}
		}
		m.setIdx = 0
		m.closeSettingChoice()
		m.errMsg = ""
	case "t":
		return m.openTrust(ModeSettings)
	case "up", "k":
		if m.setIdx > 0 {
			m.setIdx--
		}
	case "down", "j":
		if m.setIdx < len(defs)-1 {
			m.setIdx++
		}
	case "home":
		m.setIdx = 0
	case "end":
		m.setIdx = len(defs) - 1
	case "pgup":
		m.setIdx -= 6
		if m.setIdx < 0 {
			m.setIdx = 0
		}
	case "pgdown":
		m.setIdx += 6
		if m.setIdx >= len(defs) {
			m.setIdx = len(defs) - 1
		}
	case "u":
		if m.setScope != "repo" {
			return m, m.setStatus("Only repository overrides can be cleared — press p for Repository scope")
		}
		if m.setIdx >= len(defs) {
			m.setIdx = len(defs) - 1
		}
		if m.setIdx < 0 {
			return m, nil
		}
		def := defs[m.setIdx]
		if err := m.clearRepoOverride(def.Key); err != nil {
			return m, m.setError(err.Error())
		}
		return m, m.setStatus("Cleared repository override for " + def.Label + " — inherits global")
	case "enter", " ":
		return m.activateSetting()
	}
	return m, nil
}

// activateSetting applies the selected settings row (cycle/bool toggle opens
// picker/editor) and is shared by keyboard and mouse activation.
func (m *Model) activateSetting() (tea.Model, tea.Cmd) {
	defs := m.settingDefs()
	if len(defs) == 0 {
		return m, nil
	}
	if m.setIdx >= len(defs) {
		m.setIdx = len(defs) - 1
	}
	if m.setIdx < 0 {
		m.setIdx = 0
	}
	def := defs[m.setIdx]
	if m.setScope == "repo" && !m.svc.Trusted {
		return m, m.setError("Repository settings need trust — press t to trust this repository first")
	}
	switch def.Kind {
	case "cycle", "bool":
		m.openSettingChoice(def)
		return m, nil
	case "model":
		m.pickerReturn = ModeSettings
		m.openModelPicker(ModeSettings)
		return m, m.discoverModelsCmd()
	case "agent":
		m.pickerReturn = ModeSettings
		m.openAgentPicker(ModeSettings)
		return m, m.discoverAgentsCmd()
	case "text", "int":
		raw := m.currentRawValue(def.Key)
		m.setEditKey = def.Key
		m.setEditBuf = raw
		m.editor.Reset()
		m.editor.SetValue(raw)
		m.editor.SetWidth(max(8, m.w-2))
		m.editor.SetMaxLines(1)
		m.editor.Focus(true)
		m.mode = ModeSetEdit
		m.errMsg = ""
	}
	return m, nil
}

func nextInCycle(cycle []string, cur string) string {
	for i, c := range cycle {
		if c == cur {
			return cycle[(i+1)%len(cycle)]
		}
	}
	if len(cycle) > 0 {
		return cycle[0]
	}
	return cur
}

// currentRawValue returns the parseable current value for cycle/bool rows,
// using effective settings as the base for repository overrides.
func (m *Model) currentRawValue(key string) string {
	if m.setScope == "repo" {
		p := m.setProject
		switch key {
		case "planner":
			if p.Planner != nil {
				return *p.Planner
			}
			return m.svc.Settings.Planner
		case "permissions":
			if p.Permissions != nil {
				return *p.Permissions
			}
			return m.svc.Settings.Permissions
		case "auto_commit":
			if p.AutoCommit != nil {
				return strconv.FormatBool(*p.AutoCommit)
			}
			return strconv.FormatBool(m.svc.Settings.AutoCommit)
		case "concurrency":
			if p.Concurrency != nil {
				return strconv.Itoa(*p.Concurrency)
			}
			return strconv.Itoa(m.svc.Settings.Concurrency)
		case "git_policy":
			if p.GitPolicy != nil {
				return *p.GitPolicy
			}
			if p.AutoCommit != nil {
				if *p.AutoCommit {
					return settings.GitPolicyEnd
				}
				return settings.GitPolicyOff
			}
			if m.svc.Settings.GitPolicy != "" {
				return m.svc.Settings.GitPolicy
			}
			return settings.GitPolicyOff
		case "hands_free":
			if p.HandsFree != nil {
				return strconv.FormatBool(*p.HandsFree)
			}
			return strconv.FormatBool(m.svc.Settings.HandsFree)
		case "delegation":
			if p.Delegation != nil {
				return strconv.FormatBool(*p.Delegation)
			}
			return strconv.FormatBool(m.svc.Settings.Delegation)
		}
	}
	raw, _ := m.globalSettingValue(key)
	return raw
}

func (m *Model) applySetting(key, value string) error {
	if m.setScope == "repo" {
		if !m.svc.Trusted {
			return fmt.Errorf("repository settings need trust — press t first")
		}
		return m.applyRepoSetting(key, value)
	}
	return m.applyGlobalSetting(key, value)
}

func (m *Model) applyGlobalSetting(key, value string) error {
	cand := m.svc.Global
	value = strings.TrimSpace(value)
	switch key {
	case "planner":
		cand.Planner = value
	case "planner_model":
		cand.PlannerModel = value
	case "executor_model":
		cand.ExecutorModel = value
	case "executor_agent":
		cand.ExecutorAgent = value
	case "permissions":
		cand.Permissions = value
	case "workspace":
		cand.Workspace = value
	case "auto_commit":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("auto_commit must be true or false")
		}
		cand.AutoCommit = b
		if b {
			cand.GitPolicy = settings.GitPolicyEnd
		} else {
			cand.GitPolicy = settings.GitPolicyOff
		}
	case "git_policy":
		if !settings.ValidGitPolicy(value) {
			return fmt.Errorf("git_policy must be off, end, or step")
		}
		cand.GitPolicy = value
		cand.AutoCommit = value != settings.GitPolicyOff
	case "hands_free":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("hands_free must be true or false")
		}
		cand.HandsFree = b
	case "keep_awake":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("keep_awake must be true or false")
		}
		cand.KeepAwake = b
	case "delegation":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("delegation must be true or false")
		}
		cand.Delegation = b
	case "concurrency":
		n, err := settings.ParseSettingInt(key, value)
		if err != nil {
			return err
		}
		cand.Concurrency = n
	case "log_level":
		cand.LogLevel = value
	case "theme":
		cand.Display.Theme = value
	case "compact":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("compact must be true or false")
		}
		cand.Display.Compact = b
	case "transcripts":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("transcripts must be true or false")
		}
		cand.Privacy.Transcripts = b
	case "telemetry":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("telemetry must be true or false")
		}
		cand.Privacy.Telemetry = b
	case "key_palette":
		cand.Keys.Palette = value
	case "key_help":
		cand.Keys.Help = value
	case "retention_max_runs":
		n, err := settings.ParseSettingInt(key, value)
		if err != nil {
			return err
		}
		cand.Retention.MaxRuns = n
	case "retention_max_events":
		n, err := settings.ParseSettingInt(key, value)
		if err != nil {
			return err
		}
		cand.Retention.MaxEvents = n
	case "retention_max_disk_mb":
		n, err := settings.ParseSettingInt(key, value)
		if err != nil {
			return err
		}
		cand.Retention.MaxDiskMB = n
	case "favorites":
		var favs []string
		for _, p := range strings.Split(value, ",") {
			if t := strings.TrimSpace(p); t != "" {
				favs = append(favs, t)
			}
		}
		cand.Favorites = favs
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	if err := m.svc.SaveGlobal(cand); err != nil {
		return err
	}
	m.syncActiveFromSettings(key)
	return nil
}

func (m *Model) applyRepoSetting(key, value string) error {
	cand := m.setProject
	cand.Version = 1
	value = strings.TrimSpace(value)
	s := value
	switch key {
	case "planner":
		cand.Planner = &s
	case "executor_model":
		cand.ExecutorModel = &s
	case "executor_agent":
		cand.ExecutorAgent = &s
	case "permissions":
		cand.Permissions = &s
	case "auto_commit":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("auto_commit must be true or false")
		}
		cand.AutoCommit = &b
		policy := settings.GitPolicyOff
		if b {
			policy = settings.GitPolicyEnd
		}
		cand.GitPolicy = &policy
	case "git_policy":
		if !settings.ValidGitPolicy(value) {
			return fmt.Errorf("git_policy must be off, end, or step")
		}
		cand.GitPolicy = &s
		b := value != settings.GitPolicyOff
		cand.AutoCommit = &b
	case "hands_free":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("hands_free must be true or false")
		}
		cand.HandsFree = &b
	case "delegation":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("delegation must be true or false")
		}
		cand.Delegation = &b
	case "concurrency":
		n, err := settings.ParseSettingInt(key, value)
		if err != nil {
			return err
		}
		cand.Concurrency = &n
	default:
		return fmt.Errorf("unknown repository setting %q", key)
	}
	if err := settings.SaveProject(m.workspace, m.svc.Global, cand); err != nil {
		return err
	}
	m.setProject = cand
	m.setHasProj = true
	m.svc.Project = &cand
	m.svc.ProjectOK = true
	if merged, err := settings.ApplyProject(m.svc.Global, cand); err == nil {
		m.svc.Settings = merged
	}
	m.syncActiveFromSettings(key)
	return nil
}

// clearRepoOverride removes one repository override so the setting inherits
// the global value again. The repository file is rewritten atomically.
func (m *Model) clearRepoOverride(key string) error {
	if m.setScope != "repo" {
		return fmt.Errorf("only repository overrides can be cleared — press p for Repository scope")
	}
	if !m.svc.Trusted {
		return fmt.Errorf("repository settings need trust — press t first")
	}
	cand := m.setProject
	cand.Version = 1
	switch key {
	case "planner":
		cand.Planner = nil
	case "executor_model":
		cand.ExecutorModel = nil
	case "executor_agent":
		cand.ExecutorAgent = nil
	case "permissions":
		cand.Permissions = nil
	case "auto_commit":
		cand.AutoCommit = nil
	case "git_policy":
		cand.GitPolicy = nil
	case "hands_free":
		cand.HandsFree = nil
	case "delegation":
		cand.Delegation = nil
	case "concurrency":
		cand.Concurrency = nil
	default:
		return fmt.Errorf("unknown repository setting %q", key)
	}
	if err := settings.SaveProject(m.workspace, m.svc.Global, cand); err != nil {
		return err
	}
	m.setProject = cand
	m.setHasProj = true
	m.svc.Project = &cand
	m.svc.ProjectOK = true
	if merged, err := settings.ApplyProject(m.svc.Global, cand); err == nil {
		m.svc.Settings = merged
	}
	m.syncActiveFromSettings(key)
	return nil
}

func (m *Model) syncActiveFromSettings(key string) {
	eff := m.svc.Settings
	switch key {
	case "planner":
		m.planner = eff.Planner
		if m.planner == "" {
			m.planner = settings.PlannerDemo
		}
		if m.opt.Demo {
			m.planner = settings.PlannerDemo
		}
	case "executor_model":
		m.model = eff.ExecutorModel
		if m.opt.Demo && m.model == "" {
			m.model = "demo/synthetic"
		}
		if m.run != nil && !m.running && m.pendingResume == nil {
			m.run.ExecutorModel = m.model
		}
	case "executor_agent":
		m.agent = eff.ExecutorAgent
		if m.run != nil && !m.running && m.pendingResume == nil {
			m.run.AgentName = m.agent
		}
	case "permissions":
		if m.run != nil && !m.running && m.pendingResume == nil {
			m.run.Permissions = eff.Permissions
		}
	case "auto_commit", "git_policy":
		if m.run != nil && !m.running && m.pendingResume == nil {
			m.run.AutoCommit = eff.AutoCommit
			m.run.GitPolicy = eff.GitPolicy
		}
	case "hands_free":
		if m.run != nil && !m.running && m.pendingResume == nil {
			m.run.HandsFree = m.handsFreeEnabled()
		}
	case "keep_awake":
		m.setKeepAwakeEnabled(eff.KeepAwake)
	case "delegation":
		if m.run != nil && !m.running && m.pendingResume == nil {
			m.run.Delegation = eff.Delegation
		}
	case "theme":
		m.st = m.stylesForTheme(eff.Display.Theme)
	}
	if key != "theme" && key != "keep_awake" && m.run != nil && !m.running && m.pendingResume == nil {
		m.saveRunQuiet()
	}
	if m.pendingResume != nil && m.steerFollowUp != "" && m.brief != nil {
		m.syncSteeringContinuation()
		m.prompt = m.executionPrompt()
	}
	if key != "theme" && key != "keep_awake" && m.brief != nil {
		m.invalidateApproval("settings changed (" + key + ")")
	}
}

func (m *Model) syncAllFromSettings() {
	for _, key := range []string{"planner", "executor_model", "executor_agent", "permissions", "auto_commit", "git_policy", "hands_free", "keep_awake", "delegation", "theme"} {
		m.syncActiveFromSettings(key)
	}
}

func (m *Model) updateSetEdit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		m.editor.Focus(false)
		m.mode = ModeSettings
		return m, nil
	}
	if m.editor.HandleKey(msg) {
		val := strings.TrimSpace(m.editor.Value())
		if err := m.applySetting(m.setEditKey, val); err != nil {
			return m, m.setError(err.Error())
		}
		m.editor.Focus(false)
		m.mode = ModeSettings
		return m, m.setStatus("Saved " + m.setEditKey + " = " + m.settingValue(m.setEditKey))
	}
	return m, nil
}

func (m *Model) viewSetEdit() string {
	label := m.setEditKey
	var def settingDef
	found := false
	for _, d := range m.settingDefs() {
		if d.Key == m.setEditKey {
			label = d.Label
			def = d
			found = true
		}
	}
	width := max(10, m.w)
	body := []string{
		m.st.Title.Render("Edit " + label),
		m.st.Muted.Render("Setting: " + m.setEditKey + " · scope " + m.setScope + " · Enter saves, Esc cancels"),
	}
	for i, l := range strings.Split(m.editor.View(m.st), "\n") {
		prefix := m.st.Subtle.Render("│ ")
		if i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}
	if m.errMsg != "" {
		for _, l := range wrapPlain("✕ "+redact.SanitizeLine(m.errMsg), max(8, width-2)) {
			body = append(body, clipANSI(m.st.Danger.Render(l), width))
		}
	}
	if found {
		body = append(body, clipANSI(m.st.Muted.Render(clipPlain("  Current saved: "+m.settingValue(def.Key)+" · Default: "+settingDefaultDisplay(def.Key), width)), width))
		body = append(body, m.settingHelpLines(def, width)...)
	}
	return m.frame(body, "enter save · esc cancel")
}

// viewSettingChoice renders the finite option chooser for cycle/bool rows. It
// marks both the current effective value and the shipped default with text
// cues so they do not rely on color.
func (m *Model) viewSettingChoice() string {
	width := max(10, m.w)
	defs := m.settingDefs()
	def, ok := settingDefByKey(defs, m.setChoiceKey)
	if !ok {
		m.closeSettingChoice()
		return m.viewSettings()
	}
	opts := m.setChoiceOpts
	if len(opts) == 0 {
		m.closeSettingChoice()
		return m.viewSettings()
	}
	if m.setChoiceIdx < 0 {
		m.setChoiceIdx = 0
	}
	if m.setChoiceIdx >= len(opts) {
		m.setChoiceIdx = len(opts) - 1
	}
	curRaw := m.currentRawValue(def.Key)
	spec, _ := settings.FieldSpecFor(def.Key)
	body := []string{
		m.st.Title.Render("Choose " + def.Label),
		clipANSI(m.st.Muted.Render("Setting "+def.Key+" · scope "+m.setScope+" · ↑↓ or 1-9 move · enter apply · esc cancel"), width),
	}
	scopeNote := ""
	if m.setScope == "repo" {
		isOverride, disp := m.repoSettingValue(def.Key)
		if isOverride {
			scopeNote = "Current repository override: " + disp + " · global value: " + m.globalSettingValueDisplay(def.Key)
		} else {
			scopeNote = "Inheriting global value: " + disp + " · choosing a value creates a repository override"
		}
	} else {
		scopeNote = "Current: " + m.settingValue(def.Key) + " · Default: " + settingDefaultDisplay(def.Key)
	}
	for _, l := range wrapPlain(scopeNote, width) {
		body = append(body, clipANSI(m.st.Muted.Render(l), width))
	}
	if m.setScope == "repo" {
		inherit := "Default (inherit): " + m.globalSettingValueDisplay(def.Key)
		for _, l := range wrapPlain(inherit, width) {
			body = append(body, clipANSI(m.st.Subtle.Render(l), width))
		}
	}
	body = append(body, "")
	// Reserve two rows for the selected option detail/hint at the bottom.
	avail := m.bodyHeight() - len(body) - 3
	if avail < 1 {
		avail = 1
	}
	start := 0
	if m.setChoiceIdx >= avail {
		start = m.setChoiceIdx - avail + 1
	}
	if start > len(opts)-avail {
		start = max(0, len(opts)-avail)
	}
	m.setChoiceOffset = start
	m.settingsZones = nil
	for i := start; i < len(opts) && i < start+avail; i++ {
		opt := opts[i]
		sel := "  "
		if i == m.setChoiceIdx {
			sel = "▸ "
		}
		suffix := ""
		if opt.Value == curRaw {
			suffix += " · current"
		}
		if opt.Value == spec.DefaultValue {
			suffix += " · default"
		}
		plain := fmt.Sprintf("%s%d %s%s", sel, i+1, opt.Label, suffix)
		rowY := 2 + len(body)
		if i == m.setChoiceIdx {
			body = append(body, clipANSI(m.st.Selected.Render(clipPlain(plain, width)), width))
		} else if opt.Value == curRaw {
			body = append(body, clipANSI(m.st.Accent.Render(clipPlain(plain, width)), width))
		} else {
			body = append(body, clipANSI(m.st.Text.Render(clipPlain(plain, width)), width))
		}
		m.settingsZones = append(m.settingsZones, clickZone{
			Y0: rowY, Y1: rowY, X0: 0, X1: max(4, width-1),
			Kind: "setting-choice", Index: i, ID: opt.Value,
		})
	}
	if len(opts) > avail {
		body = append(body, clipANSI(m.st.Subtle.Render(clipPlain(fmt.Sprintf("  showing %d-%d of %d options", start+1, min(len(opts), start+avail), len(opts)), width)), width))
	}
	body = append(body, "")
	selected := opts[m.setChoiceIdx]
	detail := selected.Detail
	if detail == "" {
		detail = spec.Hint
	}
	if detail == "" {
		detail = def.Hint
	}
	wrapped := wrapPlain("▸ "+selected.Label+": "+detail, width)
	if len(wrapped) > 2 {
		wrapped = wrapped[:2]
		wrapped[1] = clipPlain(wrapped[1]+"…", width)
	}
	for _, l := range wrapped {
		body = append(body, clipANSI(m.st.Subtle.Render(l), width))
	}
	hints := "↑↓/1-9 move · enter apply · esc cancel · click a row"
	return m.frame(body, hints)
}

func (m *Model) globalSettingValueDisplay(key string) string {
	if m.setScope == "repo" {
		p := m.setProject
		switch key {
		case "planner":
			if p.Planner != nil {
				return displaySettingValue(key, *p.Planner)
			}
		case "executor_model":
			if p.ExecutorModel != nil {
				return displaySettingValue(key, *p.ExecutorModel)
			}
		case "executor_agent":
			if p.ExecutorAgent != nil {
				return displaySettingValue(key, *p.ExecutorAgent)
			}
		case "permissions":
			if p.Permissions != nil {
				return displaySettingValue(key, *p.Permissions)
			}
		case "auto_commit":
			if p.AutoCommit != nil {
				return displaySettingValue(key, strconv.FormatBool(*p.AutoCommit))
			}
		case "git_policy":
			if p.GitPolicy != nil {
				return displaySettingValue(key, *p.GitPolicy)
			}
			if p.AutoCommit != nil {
				if *p.AutoCommit {
					return settings.GitPolicyEnd
				}
				return settings.GitPolicyOff
			}
		case "hands_free":
			if p.HandsFree != nil {
				return displaySettingValue(key, strconv.FormatBool(*p.HandsFree))
			}
		case "delegation":
			if p.Delegation != nil {
				return displaySettingValue(key, strconv.FormatBool(*p.Delegation))
			}
		}
	}
	_, d := m.globalSettingValue(key)
	return d
}

func (m *Model) settingRowValue(def settingDef) (value, marker string) {
	display := m.settingValue(def.Key)
	if m.setScope == "repo" {
		isOverride, _ := m.repoSettingValue(def.Key)
		if isOverride {
			return display, " · override"
		}
		return display, ""
	}
	spec, ok := settings.FieldSpecFor(def.Key)
	if ok {
		raw := m.currentRawValue(def.Key)
		if raw == spec.DefaultValue {
			return display, " · default"
		}
		return display, " · custom"
	}
	return display, ""
}

func (m *Model) viewSettings() string {
	if m.setChoiceOpen {
		return m.viewSettingChoice()
	}
	defs := m.settingDefs()
	scopeLabel := "Global"
	if m.setScope == "repo" {
		scopeLabel = "Repository"
	}
	body := []string{m.st.Title.Render("Settings")}
	tabs := "[" + m.st.Accent.Render("Global") + "]  Repository"
	if m.setScope == "repo" {
		tabs = "Global  [" + m.st.Accent.Render("Repository") + "]"
	}
	body = append(body, tabs+"  "+m.st.Muted.Render("· scope "+scopeLabel+" (p toggles)"))
	if m.setScope == "repo" {
		path := settings.ProjectPath(m.workspace)
		if m.svc.Trusted {
			body = append(body, m.st.Success.Render("✓ Trusted repository")+m.st.Muted.Render(" · "+clipPlain(path, max(10, m.w-24))))
		} else {
			body = append(body, m.st.Warning.Render("▲ Repository settings need trust — press t to review/trust")+m.st.Muted.Render(" · "+clipPlain(path, max(10, m.w-24))))
		}
	} else {
		body = append(body, m.st.Muted.Render("Saved atomically (0600) to "+clipPlain(settings.GlobalPath(m.opt.Paths.ConfigDir), max(10, m.w-32))))
	}
	body = append(body, "")
	if m.setIdx >= len(defs) {
		m.setIdx = len(defs) - 1
	}
	var helpLines []string
	if m.setIdx >= 0 && m.setIdx < len(defs) {
		helpLines = m.settingHelpLines(defs[m.setIdx], max(10, m.w))
	}
	avail := m.bodyHeight() - len(body) - len(helpLines) - 2
	if avail < 1 {
		avail = 1
	}
	start := 0
	if m.setIdx >= avail {
		start = m.setIdx - avail + 1
	}
	m.settingsZones = nil
	for i := start; i < len(defs) && i < start+avail; i++ {
		d := defs[i]
		val, marker := m.settingRowValue(d)
		sel := "  "
		if i == m.setIdx {
			sel = "▸ "
		}
		labelW := 26
		line := sel + fmt.Sprintf("%-*s %s%s", labelW, d.Label, val, marker)
		rowY := 2 + len(body)
		if i == m.setIdx {
			body = append(body, clipANSI(m.st.Selected.Render(clipPlain(line, max(10, m.w))), m.w))
		} else {
			body = append(body, clipANSI(m.st.Muted.Render(sel+fmt.Sprintf("%-*s ", labelW, d.Label))+m.st.Text.Render(clipPlain(val+marker, max(8, m.w-labelW-4))), m.w))
		}
		m.settingsZones = append(m.settingsZones, clickZone{Y0: rowY, Y1: rowY, X0: 0, X1: max(4, m.w), Kind: "setting", Index: i, ID: d.Key})
	}
	if len(defs) > avail {
		body = append(body, clipANSI(m.st.Subtle.Render(clipPlain(fmt.Sprintf("  showing %d-%d of %d settings", start+1, min(len(defs), start+avail), len(defs)), max(10, m.w))), m.w))
	}
	body = append(body, "")
	body = append(body, helpLines...)
	hints := "↑↓ select · enter choose/edit · p scope · u clear · t trust · esc back"
	return m.frame(body, hints)
}
