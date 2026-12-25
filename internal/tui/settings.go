package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/settings"
)

func globalSettingDefs() []settingDef {
	return []settingDef{
		{Key: "planner", Label: "Planner", Kind: "cycle", Cycle: []string{"codex", "claude", "demo", ""}, Hint: "Planning adapter (empty auto-selects demo). Only one planner is required."},
		{Key: "planner_model", Label: "Planner model", Kind: "text", Hint: "Optional model passed to the planner CLI; empty uses its default."},
		{Key: "executor_model", Label: "Destination model", Kind: "model", Hint: "OpenCode provider/model (IDs with multiple slashes are kept verbatim; #variant supported)."},
		{Key: "executor_agent", Label: "Executor agent", Kind: "agent", Hint: "OpenCode agent name; empty uses its default primary agent."},
		{Key: "permissions", Label: "Permissions", Kind: "cycle", Cycle: []string{settings.PermissionsStandard, settings.PermissionsAuto}, Hint: "standard omits --auto (non-interactive runs auto-reject asks); auto passes --auto."},
		{Key: "workspace", Label: "Default workspace", Kind: "text", Hint: "Directory used as default working directory; empty uses the launch cwd."},
		{Key: "auto_commit", Label: "Auto-commit", Kind: "bool", Hint: "Off by default. When on, commits only Git-observed changed paths after a completed run."},
		{Key: "concurrency", Label: "Concurrency", Kind: "int", Hint: "Maximum concurrent OpenCode work (0 lets OpenCode decide)."},
		{Key: "log_level", Label: "Log level", Kind: "cycle", Cycle: settings.LogLevels(), Hint: "Verbosity for local diagnostics."},
		{Key: "theme", Label: "Theme", Kind: "cycle", Cycle: ThemeNames(), Hint: "harbor, contrast, or mono (mono uses no color)."},
		{Key: "compact", Label: "Compact layout", Kind: "bool", Hint: "Reduce spacing in dense views."},
		{Key: "transcripts", Label: "Transcripts", Kind: "bool", Hint: "Opt-in redacted local transcript persistence (off by default)."},
		{Key: "telemetry", Label: "Telemetry", Kind: "bool", Hint: "Reserved flag; PromptHelm sends no telemetry (off by default)."},
		{Key: "key_palette", Label: "Palette key", Kind: "text", Hint: "Binding for the command palette, e.g. ctrl+k or alt+p."},
		{Key: "key_help", Label: "Help key", Kind: "text", Hint: "Binding for help, e.g. ? or ctrl+h. Must differ from palette key."},
		{Key: "retention_max_runs", Label: "Retention: max runs", Kind: "int", Hint: "Oldest run journals are pruned beyond this count."},
		{Key: "retention_max_events", Label: "Retention: max events", Kind: "int", Hint: "Per-run event history bound stored in journals."},
		{Key: "retention_max_disk_mb", Label: "Retention: max disk MB", Kind: "int", Hint: "Total run-journal disk budget."},
		{Key: "favorites", Label: "Favorite models", Kind: "text", Hint: "Comma-separated model IDs marked with ★ in the model picker."},
		{Key: "git_policy", Label: "Git commit policy", Kind: "cycle", Cycle: settings.GitPolicies(), Hint: "off keeps changes uncommitted; end commits changed paths after a completed run; step commits at observed step boundaries."},
		{Key: "hands_free", Label: "Setup mode (hands-free)", Kind: "bool", Hint: "Opt-in: auto-plan, auto-resolve questions with assumptions, auto-approve, and execute. Toggle per session with /hands-free or h on approval."},
	}
}

func repoSettingDefs() []settingDef {
	return []settingDef{
		{Key: "planner", Label: "Planner", Kind: "cycle", Cycle: []string{"codex", "claude", "demo"}, Hint: "Repository override for the planning adapter."},
		{Key: "executor_model", Label: "Destination model", Kind: "model", Hint: "Repository override for the OpenCode model."},
		{Key: "executor_agent", Label: "Executor agent", Kind: "agent", Hint: "Repository override for the OpenCode agent."},
		{Key: "permissions", Label: "Permissions", Kind: "cycle", Cycle: []string{settings.PermissionsStandard, settings.PermissionsAuto}, Hint: "Repository override for permissions."},
		{Key: "auto_commit", Label: "Auto-commit", Kind: "bool", Hint: "Repository override; off unless enabled here or globally."},
		{Key: "concurrency", Label: "Concurrency", Kind: "int", Hint: "Repository override for concurrency."},
		{Key: "git_policy", Label: "Git commit policy", Kind: "cycle", Cycle: settings.GitPolicies(), Hint: "Repository override for the commit policy (off, end, or step)."},
		{Key: "hands_free", Label: "Setup mode (hands-free)", Kind: "bool", Hint: "Repository override for hands-free setup mode."},
	}
}

func (m *Model) settingDefs() []settingDef {
	if m.setScope == "repo" {
		return repoSettingDefs()
	}
	return globalSettingDefs()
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
		if g.ExecutorAgent == "" {
			return "", "(default)"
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
			return true, *p.ExecutorAgent
		}
		return false, "(inherit: " + effOr(eff.ExecutorAgent, "default") + ")"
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
	defs := m.settingDefs()
	switch msg.String() {
	case "esc", "q":
		ret := m.settingsReturn
		if ret == "" || ret == ModeSettings {
			ret = ModeHome
		}
		m.settingsReturn = ModeHome
		m.mode = ret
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
	case "cycle":
		cur := m.currentRawValue(def.Key)
		next := nextInCycle(def.Cycle, cur)
		if err := m.applySetting(def.Key, next); err != nil {
			return m, m.setError(err.Error())
		}
		return m, m.setStatus("Saved " + def.Label + " = " + m.settingValue(def.Key))
	case "bool":
		cur := m.currentRawValue(def.Key)
		b, _ := strconv.ParseBool(cur)
		if err := m.applySetting(def.Key, strconv.FormatBool(!b)); err != nil {
			return m, m.setError(err.Error())
		}
		return m, m.setStatus("Saved " + def.Label + " = " + m.settingValue(def.Key))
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
	case "concurrency":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("concurrency must be an integer 0..16")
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
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("retention.max_runs must be an integer")
		}
		cand.Retention.MaxRuns = n
	case "retention_max_events":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("retention.max_events must be an integer")
		}
		cand.Retention.MaxEvents = n
	case "retention_max_disk_mb":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("retention.max_disk_mb must be an integer")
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
	case "concurrency":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("concurrency must be an integer 0..16")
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
	case "theme":
		m.st = m.stylesForTheme(eff.Display.Theme)
	}
	if key != "theme" && m.run != nil && !m.running && m.pendingResume == nil {
		m.saveRunQuiet()
	}
	if m.pendingResume != nil && m.steerFollowUp != "" && m.brief != nil {
		m.syncSteeringContinuation()
		m.prompt = m.executionPrompt()
	}
	if key != "theme" && m.brief != nil {
		m.invalidateApproval("settings changed (" + key + ")")
	}
}

func (m *Model) syncAllFromSettings() {
	for _, key := range []string{"planner", "executor_model", "executor_agent", "permissions", "auto_commit", "git_policy", "hands_free", "theme"} {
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
	for _, d := range m.settingDefs() {
		if d.Key == m.setEditKey {
			label = d.Label
		}
	}
	body := []string{
		m.st.Title.Render("Edit " + label),
		m.st.Muted.Render("Setting: " + m.setEditKey + " · scope " + m.setScope + " · Enter saves, Esc cancels"),
		"",
	}
	for i, l := range strings.Split(m.editor.View(m.st), "\n") {
		prefix := m.st.Subtle.Render("│ ")
		if i == 0 {
			prefix = m.st.Accent.Render("▸ ")
		}
		body = append(body, prefix+l)
	}
	return m.frame(body, "enter save · esc cancel")
}

func (m *Model) viewSettings() string {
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
	avail := m.bodyHeight() - len(body) - 2 // leave room for selected hint
	if avail < 1 {
		avail = 1
	}
	if m.setIdx >= len(defs) {
		m.setIdx = len(defs) - 1
	}
	start := 0
	if m.setIdx >= avail {
		start = m.setIdx - avail + 1
	}
	m.settingsZones = nil
	for i := start; i < len(defs) && i < start+avail; i++ {
		d := defs[i]
		val := m.settingValue(d.Key)
		sel := "  "
		if i == m.setIdx {
			sel = "▸ "
		}
		labelW := 26
		line := sel + fmt.Sprintf("%-*s %s", labelW, d.Label, val)
		rowY := 2 + len(body)
		if i == m.setIdx {
			body = append(body, clipANSI(m.st.Selected.Render(clipPlain(line, max(10, m.w))), m.w))
		} else {
			body = append(body, clipANSI(m.st.Muted.Render(sel+fmt.Sprintf("%-*s ", labelW, d.Label))+m.st.Text.Render(clipPlain(val, max(8, m.w-labelW-4))), m.w))
		}
		m.settingsZones = append(m.settingsZones, clickZone{Y0: rowY, Y1: rowY, X0: 0, X1: max(4, m.w), Kind: "setting", Index: i, ID: d.Key})
	}
	body = append(body, "")
	if m.setIdx >= 0 && m.setIdx < len(defs) {
		body = append(body, clipANSI(m.st.Subtle.Render(clipPlain("  "+defs[m.setIdx].Hint, max(10, m.w))), m.w))
	}
	hints := "↑↓ select · enter edit · p scope · u clear · t trust · esc back"
	return m.frame(body, hints)
}
