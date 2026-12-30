// Command prompthelm turns a conversation into a reviewed coding brief and
// sends it to OpenCode for execution.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/app"
	"github.com/prompthelm/prompthelm/internal/buildinfo"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/storage"
	"github.com/prompthelm/prompthelm/internal/tui"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runUI(nil, stdout, stderr)
	}
	// Handle top-level help/version flags before routing leading-flag args to
	// the interactive UI (e.g. `prompthelm --demo`).
	switch args[0] {
	case "help", "-h", "--help":
		writeHelp(stdout)
		return 0
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "prompthelm %s (%s/%s)\n", buildinfo.Version, runtime.GOOS, runtime.GOARCH)
		return 0
	}
	if strings.HasPrefix(args[0], "-") {
		return runUI(args, stdout, stderr)
	}
	switch args[0] {
	case "ui":
		return runUI(args[1:], stdout, stderr)
	case "demo":
		return runDemo(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "settings":
		return runSettings(args[1:], stdout, stderr)
	case "runs":
		return runRuns(args[1:], stdout, stderr)
	case "models":
		return runModels(args[1:], stdout, stderr)
	case "agents":
		return runAgents(args[1:], stdout, stderr)
	case "connect":
		return runConnect(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "✕ unknown command %q\n\n", args[0])
		writeHelp(stderr)
		return 2
	}
}

func writeHelp(w io.Writer) {
	fmt.Fprintf(w, `PromptHelm %s — turn a conversation into a reviewed coding brief and run it with OpenCode.

USAGE
  prompthelm [ui] [--dir DIR] [--demo] [--no-color] [--screen NAME]
                                         Interactive terminal workspace
  prompthelm demo [--interactive] [--dir DIR]
                                         Offline guided demo (synthetic, no network/CLI)
  prompthelm doctor [--json] [--dir DIR] Probe planners, OpenCode, Git, and config
  prompthelm settings <list|options|get|set|path|trust|untrust> [--dir DIR] [--json|--project]
  prompthelm settings options [KEY] [--json]
                                         Show accepted values, ranges, formats, and defaults
  prompthelm runs <list|show ID> [--json]
  prompthelm models [--json] [filter]    Discover OpenCode models
  prompthelm agents [--json]             Discover OpenCode agents
  prompthelm connect [planner] [--login] Planner/OpenCode capabilities & setup
  prompthelm version                     Print version
  prompthelm help                        Print this help

PLANNERS (choose one; credentials are reused as-is)
  codex    Codex CLI, read-only via codex exec --sandbox read-only --json
  claude   Claude Code, read-only via claude -p --permission-mode plan --tools Read,Glob,Grep
  demo     Built-in deterministic offline planner

EXECUTOR
  OpenCode CLI (`+"`opencode run --format json`"+`). Models and agents are discovered at runtime.
  Git commit policy is off by default (observe only); set git_policy=end or step globally or per trusted
  repository (.prompthelm/config.json). Setup mode is hands-free only when hands_free=true or /hands-free is used.
  Optional macOS keep-awake is off by default (keep_awake=true auto-owns caffeinate -i while workloads run;
  display may sleep and screen lock still works; closed lid needs macOS closed-display mode).
  Non-interactive OpenCode auto-rejects permission asks unless permissions=auto (--auto) is approved.

FLAGS / ENVIRONMENT
  --dir DIR                 Working directory (default: settings workspace or cwd)
  --demo                    Guided offline demo (synthetic, no network/CLI)
  --no-color                Disable color output in the TUI
  --screen NAME             Initial TUI screen: settings, connect, runs, or help
  PROMPTHELM_CONFIG_DIR     Override config directory (default ~/.config/prompthelm)
  PROMPTHELM_DATA_DIR       Override data directory (default ~/.local/share/prompthelm)
  XDG_CONFIG_HOME / XDG_DATA_HOME
                            Fallback config/data roots when PROMPTHELM_* is unset
  PROMPTHELM_DARK_BACKGROUND
                            Set 1 (dark) or 0 (light) to pin adaptive colors

TUI COMMANDS
  /help /home /run /connect /model /settings /agents /runs /diff /stop /resume
  /context /preview /brief /revise /approve /trust /copy /save /clear /demo /palette /quit
  /hands-free /summary /sessions /logs /steer /followup /queue
  ctrl+k opens the searchable command palette; ctrl+c cancels active planning/execution.
  Mouse: click selects, double-click opens, wheel scrolls lists and run panes.
  Git commit policy: off (default), end (after a completed run), step (only at explicitly correlated planned step boundaries plus trailing changes).

No telemetry is sent. Transcripts are opt-in. Docs: README.md and docs/.
`, buildinfo.Version)
}

func paths() storage.Paths { return storage.ResolvePaths() }

func resolveWorkspace(dir string) (string, settings.Settings, error) {
	p := paths()
	g, err := settings.LoadGlobal(p.ConfigDir)
	if err != nil {
		return "", g, err
	}
	cwd, _ := os.Getwd()
	ws, werr := app.WorkspacePath(dir, cwd, g)
	return ws, g, werr
}

func runUI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "working directory")
	demo := fs.Bool("demo", false, "guided offline demo")
	initial := fs.String("screen", "", "initial screen: settings, connect, runs, or help")
	noColor := fs.Bool("no-color", false, "disable color output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ws, _, err := resolveWorkspace(*dir)
	if err != nil && ws == "" {
		fmt.Fprintln(stderr, "✕ "+err.Error())
		return 1
	}
	m := tui.New(tui.Options{
		Paths:       paths(),
		Workspace:   ws,
		Demo:        *demo,
		InitialMode: *initial,
		NoColor:     *noColor,
		Version:     buildinfo.Version,
	})
	prog := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := prog.Run(); err != nil {
		fmt.Fprintln(stderr, "✕ terminal error: "+err.Error())
		return 1
	}
	return 0
}

func runDemo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	interactive := fs.Bool("interactive", false, "launch the guided demo in the TUI")
	dir := fs.String("dir", "", "working directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *interactive {
		ws, _, _ := resolveWorkspace(*dir)
		m := tui.New(tui.Options{Paths: paths(), Workspace: ws, Demo: true, Version: buildinfo.Version})
		prog := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
		if _, err := prog.Run(); err != nil {
			fmt.Fprintln(stderr, "✕ terminal error: "+err.Error())
			return 1
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := app.DemoScript(ctx, stdout); err != nil {
		fmt.Fprintln(stderr, "✕ demo failed: "+err.Error())
		return 1
	}
	return 0
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "working directory")
	asJSON := fs.Bool("json", false, "machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ws, _, err := resolveWorkspace(*dir)
	if err != nil && ws == "" {
		fmt.Fprintln(stderr, "✕ "+err.Error())
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rep := app.Doctor(ctx, paths(), ws)
	if *asJSON {
		if err := app.WriteDoctorJSON(stdout, rep); err != nil {
			fmt.Fprintln(stderr, "✕ "+err.Error())
			return 1
		}
	} else {
		app.WriteDoctorText(stdout, rep)
	}
	// Doctor exits non-zero only when settings are invalid; missing optional
	// tools are reported but do not fail because the offline demo always works.
	if !rep.SettingsOK {
		return 1
	}
	return 0
}

func runSettings(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	sub := args[0]
	rest := args[1:]
	p := paths()
	switch sub {
	case "path":
		fmt.Fprintf(stdout, "config: %s\n", settings.GlobalPath(p.ConfigDir))
		fmt.Fprintf(stdout, "data:   %s\n", p.DataDir)
		return 0
	case "list":
		fs := flag.NewFlagSet("settings list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dir := fs.String("dir", "", "working directory")
		asJSON := fs.Bool("json", false, "machine-readable JSON")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		ws, _, _ := resolveWorkspace(*dir)
		svc, lerr := app.LoadService(p, ws)
		if lerr != nil {
			fmt.Fprintln(stderr, "✕ "+lerr.Error())
			return 1
		}
		if *asJSON {
			out := map[string]any{
				"settings": svc.Settings, "global": svc.Global,
				"trusted": svc.Trusted, "project_present": svc.ProjectOK,
			}
			if svc.Project != nil {
				out["project"] = svc.Project
			}
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(out)
			return 0
		}
		fmt.Fprintf(stdout, "effective settings for %s (trusted repo: %v)\n", ws, svc.Trusted)
		printSettings(stdout, svc.Settings)
		return 0
	case "options":
		fs := flag.NewFlagSet("settings options", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "machine-readable JSON")
		key := ""
		// Accept flags both before and after KEY (Go's flag package stops at
		// the first positional argument), so `options KEY --json` works.
		var flagArgs, keyArgs []string
		afterDash := false
		for _, a := range rest {
			switch {
			case afterDash:
				keyArgs = append(keyArgs, a)
			case a == "--":
				afterDash = true
			case strings.HasPrefix(a, "-") && a != "-":
				flagArgs = append(flagArgs, a)
			default:
				keyArgs = append(keyArgs, a)
			}
		}
		if err := fs.Parse(append(flagArgs, keyArgs...)); err != nil {
			return 2
		}
		if len(keyArgs) > 1 {
			fmt.Fprintln(stderr, "usage: prompthelm settings options [KEY] [--json]")
			return 2
		}
		if len(keyArgs) == 1 {
			key = keyArgs[0]
		}
		var specs []settings.FieldSpec
		if key != "" {
			spec, ok := settings.FieldSpecFor(key)
			if !ok {
				fmt.Fprintf(stderr, "✕ unknown setting %q (see `prompthelm settings options`)\n", key)
				return 1
			}
			specs = []settings.FieldSpec{spec}
		} else {
			specs = settings.FieldSpecs()
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if len(specs) == 1 {
				_ = enc.Encode(specs[0])
			} else {
				_ = enc.Encode(specs)
			}
			return 0
		}
		for i, spec := range specs {
			if i > 0 {
				fmt.Fprintln(stdout)
			}
			writeSettingOption(stdout, spec)
		}
		return 0
	case "get":
		if len(rest) < 1 {
			fmt.Fprintln(stderr, "usage: prompthelm settings get KEY [--project] [--dir DIR]")
			return 2
		}
		key := rest[0]
		fs := flag.NewFlagSet("settings get", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dir := fs.String("dir", "", "working directory")
		project := fs.Bool("project", false, "read repository override")
		if err := fs.Parse(rest[1:]); err != nil {
			return 2
		}
		ws, _, _ := resolveWorkspace(*dir)
		svc, lerr := app.LoadService(p, ws)
		if lerr != nil {
			fmt.Fprintln(stderr, "✕ "+lerr.Error())
			return 1
		}
		if *project {
			v, err := projectValue(svc, key)
			if err != nil {
				fmt.Fprintln(stderr, "✕ "+err.Error())
				return 1
			}
			fmt.Fprintln(stdout, v)
			return 0
		}
		v, err := settingsValue(svc.Global, key)
		if err != nil {
			fmt.Fprintln(stderr, "✕ "+err.Error())
			return 1
		}
		fmt.Fprintln(stdout, v)
		return 0
	case "set":
		if len(rest) < 2 {
			fmt.Fprintln(stderr, "usage: prompthelm settings set KEY VALUE [--project] [--dir DIR]  (see `prompthelm settings options KEY`)")
			return 2
		}
		key, value := rest[0], rest[1]
		fs := flag.NewFlagSet("settings set", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dir := fs.String("dir", "", "working directory")
		project := fs.Bool("project", false, "write repository override (.prompthelm/config.json)")
		if err := fs.Parse(rest[2:]); err != nil {
			return 2
		}
		ws, _, _ := resolveWorkspace(*dir)
		svc, lerr := app.LoadService(p, ws)
		if lerr != nil {
			fmt.Fprintln(stderr, "✕ "+lerr.Error())
			return 1
		}
		if *project {
			if !svc.Global.IsTrusted(ws) {
				fmt.Fprintf(stderr, "✕ repository settings need trust — run `prompthelm settings trust %s` first\n", ws)
				return 1
			}
			if err := setProjectValue(svc, ws, key, value); err != nil {
				writeSettingSetError(stderr, key, err)
				return 1
			}
			fmt.Fprintf(stdout, "✓ saved repository override %s = %s\n", key, value)
			return 0
		}
		cand := svc.Global
		if err := setGlobalValue(&cand, key, value); err != nil {
			writeSettingSetError(stderr, key, err)
			return 1
		}
		if err := settings.SaveGlobal(p.ConfigDir, cand); err != nil {
			writeSettingSetError(stderr, key, err)
			return 1
		}
		fmt.Fprintf(stdout, "✓ saved %s = %s (%s)\n", key, value, settings.GlobalPath(p.ConfigDir))
		return 0
	case "trust", "untrust":
		dir := ""
		fs := flag.NewFlagSet("settings "+sub, flag.ContinueOnError)
		fs.SetOutput(stderr)
		dirFlag := fs.String("dir", "", "working directory")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		_ = dir
		ws, _, _ := resolveWorkspace(*dirFlag)
		if sub == "trust" {
			svc, lerr := app.LoadService(p, ws)
			if lerr != nil {
				fmt.Fprintln(stderr, "✕ "+lerr.Error())
				return 1
			}
			if svc.ProjectOK && svc.Project != nil {
				fmt.Fprintf(stdout, "Repository overrides in %s:\n", settings.ProjectPath(ws))
				pr := svc.Project
				if pr.Planner != nil {
					fmt.Fprintf(stdout, "  planner = %s\n", *pr.Planner)
				}
				if pr.ExecutorModel != nil {
					fmt.Fprintf(stdout, "  executor_model = %s\n", *pr.ExecutorModel)
				}
				if pr.ExecutorAgent != nil {
					fmt.Fprintf(stdout, "  executor_agent = %s\n", *pr.ExecutorAgent)
				}
				if pr.Permissions != nil {
					fmt.Fprintf(stdout, "  permissions = %s\n", *pr.Permissions)
				}
				if pr.AutoCommit != nil {
					fmt.Fprintf(stdout, "  auto_commit = %v\n", *pr.AutoCommit)
				}
				if pr.GitPolicy != nil {
					fmt.Fprintf(stdout, "  git_policy = %s\n", *pr.GitPolicy)
				}
				if pr.HandsFree != nil {
					fmt.Fprintf(stdout, "  hands_free = %v\n", *pr.HandsFree)
				}
				if pr.Delegation != nil {
					fmt.Fprintf(stdout, "  delegation = %v\n", *pr.Delegation)
				}
				if pr.Concurrency != nil {
					fmt.Fprintf(stdout, "  concurrency = %d\n", *pr.Concurrency)
				}
			}
			if err := svc.TrustWorkspace(ws); err != nil {
				fmt.Fprintln(stderr, "✕ "+err.Error())
				return 1
			}
			fmt.Fprintf(stdout, "✓ trusted %s\n", ws)
			return 0
		}
		g, lerr := settings.LoadGlobal(p.ConfigDir)
		if lerr != nil {
			fmt.Fprintln(stderr, "✕ "+lerr.Error())
			return 1
		}
		delete(g.TrustedRepos, ws)
		if err := settings.SaveGlobal(p.ConfigDir, g); err != nil {
			fmt.Fprintln(stderr, "✕ "+err.Error())
			return 1
		}
		fmt.Fprintf(stdout, "✓ untrusted %s\n", ws)
		return 0
	default:
		fmt.Fprintf(stderr, "✕ unknown settings command %q\n", sub)
		return 2
	}
}

func settingChoiceDisplay(key, value string) string {
	switch key {
	case "planner":
		if value == "" {
			return `"" (auto → demo)`
		}
	case "planner_model":
		if value == "" {
			return `"" (uses planner default)`
		}
	case "executor_model":
		if value == "" {
			return `"" (none — OpenCode default)`
		}
	case "executor_agent":
		if value == settings.AgentAuto {
			return "auto (capability routing)"
		}
		if value == "" {
			return `"" (default primary)`
		}
	case "workspace":
		if value == "" {
			return `"" (launch cwd)`
		}
	case "favorites":
		if value == "" {
			return `"" (none)`
		}
	case "keep_awake", "delegation", "hands_free", "auto_commit", "compact", "transcripts", "telemetry":
		if value == "true" {
			return "true (on)"
		}
		if value == "false" {
			return "false (off)"
		}
	}
	return value
}

func settingExpectation(spec settings.FieldSpec) string {
	switch {
	case spec.Kind == settings.FieldChoice || spec.Kind == settings.FieldBool:
		parts := make([]string, 0, len(spec.Choices))
		for _, c := range spec.Choices {
			parts = append(parts, settingChoiceDisplay(spec.Key, c))
		}
		out := "one of " + strings.Join(parts, ", ")
		if spec.DynamicChoices {
			out += ", or a discovered OpenCode agent name"
		}
		return out
	case spec.HasRange:
		return fmt.Sprintf("an integer %d..%d", spec.Min, spec.Max)
	case spec.Format != "":
		return spec.Format
	}
	return "a value accepted by `prompthelm settings list`"
}

func writeSettingOption(w io.Writer, spec settings.FieldSpec) {
	fmt.Fprintf(w, "%s — %s [%s]\n", spec.Key, spec.Label, spec.Kind)
	fmt.Fprintf(w, "  default: %s\n", settingChoiceDisplay(spec.Key, spec.DefaultValue))
	if len(spec.Choices) > 0 {
		parts := make([]string, 0, len(spec.Choices))
		for _, c := range spec.Choices {
			parts = append(parts, settingChoiceDisplay(spec.Key, c))
		}
		line := "  choices: " + strings.Join(parts, " | ")
		if spec.DynamicChoices {
			line += " | discovered OpenCode agent names"
		}
		fmt.Fprintln(w, line)
	}
	if spec.HasRange {
		fmt.Fprintf(w, "  range: %d..%d (integer)\n", spec.Min, spec.Max)
	}
	if spec.Format != "" {
		fmt.Fprintf(w, "  format: %s\n", spec.Format)
	}
	if spec.Hint != "" {
		fmt.Fprintf(w, "  hint: %s\n", spec.Hint)
	}
}

func writeSettingSetError(w io.Writer, key string, err error) {
	fmt.Fprintln(w, "✕ "+err.Error())
	if spec, ok := settings.FieldSpecFor(key); ok {
		fmt.Fprintf(w, "  expected %s: %s\n", key, settingExpectation(spec))
		fmt.Fprintf(w, "  see: prompthelm settings options %s\n", key)
	} else {
		fmt.Fprintln(w, "  see: prompthelm settings options")
	}
}

func printSettings(w io.Writer, s settings.Settings) {
	lines := [][2]string{
		{"planner", orEmpty(s.Planner)},
		{"planner_model", orEmpty(s.PlannerModel)},
		{"executor_model", orEmpty(s.ExecutorModel)},
		{"executor_agent", orEmpty(s.ExecutorAgent)},
		{"permissions", s.Permissions},
		{"workspace", orEmpty(s.Workspace)},
		{"auto_commit", strconv.FormatBool(s.AutoCommit)},
		{"git_policy", s.GitPolicy},
		{"hands_free", strconv.FormatBool(s.HandsFree)},
		{"keep_awake", strconv.FormatBool(s.KeepAwake)},
		{"delegation", strconv.FormatBool(s.Delegation)},
		{"concurrency", strconv.Itoa(s.Concurrency)},
		{"log_level", s.LogLevel},
		{"theme", s.Display.Theme},
		{"compact", strconv.FormatBool(s.Display.Compact)},
		{"transcripts", strconv.FormatBool(s.Privacy.Transcripts)},
		{"telemetry", strconv.FormatBool(s.Privacy.Telemetry)},
		{"key_palette", s.Keys.Palette},
		{"key_help", s.Keys.Help},
		{"retention_max_runs", strconv.Itoa(s.Retention.MaxRuns)},
		{"retention_max_events", strconv.Itoa(s.Retention.MaxEvents)},
		{"retention_max_disk_mb", strconv.Itoa(s.Retention.MaxDiskMB)},
		{"favorites", strings.Join(s.Favorites, ",")},
	}
	for _, l := range lines {
		fmt.Fprintf(w, "%-24s %s\n", l[0], l[1])
	}
}

func orEmpty(s string) string {
	if s == "" {
		return `""`
	}
	return s
}

func settingsValue(s settings.Settings, key string) (string, error) {
	switch key {
	case "planner":
		return s.Planner, nil
	case "planner_model":
		return s.PlannerModel, nil
	case "executor_model":
		return s.ExecutorModel, nil
	case "executor_agent":
		return s.ExecutorAgent, nil
	case "permissions":
		return s.Permissions, nil
	case "workspace":
		return s.Workspace, nil
	case "auto_commit":
		return strconv.FormatBool(s.AutoCommit), nil
	case "git_policy":
		return s.GitPolicy, nil
	case "hands_free":
		return strconv.FormatBool(s.HandsFree), nil
	case "keep_awake":
		return strconv.FormatBool(s.KeepAwake), nil
	case "delegation":
		return strconv.FormatBool(s.Delegation), nil
	case "concurrency":
		return strconv.Itoa(s.Concurrency), nil
	case "log_level":
		return s.LogLevel, nil
	case "theme":
		return s.Display.Theme, nil
	case "compact":
		return strconv.FormatBool(s.Display.Compact), nil
	case "transcripts":
		return strconv.FormatBool(s.Privacy.Transcripts), nil
	case "telemetry":
		return strconv.FormatBool(s.Privacy.Telemetry), nil
	case "key_palette":
		return s.Keys.Palette, nil
	case "key_help":
		return s.Keys.Help, nil
	case "retention_max_runs":
		return strconv.Itoa(s.Retention.MaxRuns), nil
	case "retention_max_events":
		return strconv.Itoa(s.Retention.MaxEvents), nil
	case "retention_max_disk_mb":
		return strconv.Itoa(s.Retention.MaxDiskMB), nil
	case "favorites":
		return strings.Join(s.Favorites, ","), nil
	}
	return "", fmt.Errorf("unknown setting %q (see `prompthelm settings list`)", key)
}

func setGlobalValue(s *settings.Settings, key, value string) error {
	value = strings.TrimSpace(value)
	parseBool := func() (bool, error) {
		b, err := strconv.ParseBool(value)
		if err != nil {
			return false, fmt.Errorf("%s must be true or false", key)
		}
		return b, nil
	}
	parseInt := func() (int, error) {
		return settings.ParseSettingInt(key, value)
	}
	switch key {
	case "planner":
		if value == "auto" {
			value = ""
		}
		s.Planner = value
	case "planner_model":
		s.PlannerModel = value
	case "executor_model":
		s.ExecutorModel = value
	case "executor_agent":
		s.ExecutorAgent = value
	case "permissions":
		s.Permissions = value
	case "workspace":
		s.Workspace = value
	case "auto_commit":
		b, err := parseBool()
		if err != nil {
			return err
		}
		s.AutoCommit = b
		if b {
			s.GitPolicy = settings.GitPolicyEnd
		} else {
			s.GitPolicy = settings.GitPolicyOff
		}
	case "git_policy":
		if !settings.ValidGitPolicy(value) {
			return errors.New("git_policy must be off, end, or step")
		}
		s.GitPolicy = value
		s.AutoCommit = value != settings.GitPolicyOff
	case "hands_free":
		b, err := parseBool()
		if err != nil {
			return err
		}
		s.HandsFree = b
	case "keep_awake":
		b, err := parseBool()
		if err != nil {
			return err
		}
		s.KeepAwake = b
	case "delegation":
		b, err := parseBool()
		if err != nil {
			return err
		}
		s.Delegation = b
	case "concurrency":
		n, err := parseInt()
		if err != nil {
			return err
		}
		s.Concurrency = n
	case "log_level":
		s.LogLevel = value
	case "theme":
		s.Display.Theme = value
	case "compact":
		b, err := parseBool()
		if err != nil {
			return err
		}
		s.Display.Compact = b
	case "transcripts":
		b, err := parseBool()
		if err != nil {
			return err
		}
		s.Privacy.Transcripts = b
	case "telemetry":
		b, err := parseBool()
		if err != nil {
			return err
		}
		s.Privacy.Telemetry = b
	case "key_palette":
		s.Keys.Palette = value
	case "key_help":
		s.Keys.Help = value
	case "retention_max_runs":
		n, err := parseInt()
		if err != nil {
			return err
		}
		s.Retention.MaxRuns = n
	case "retention_max_events":
		n, err := parseInt()
		if err != nil {
			return err
		}
		s.Retention.MaxEvents = n
	case "retention_max_disk_mb":
		n, err := parseInt()
		if err != nil {
			return err
		}
		s.Retention.MaxDiskMB = n
	case "favorites":
		var favs []string
		for _, p := range strings.Split(value, ",") {
			if t := strings.TrimSpace(p); t != "" {
				favs = append(favs, t)
			}
		}
		s.Favorites = favs
	default:
		return fmt.Errorf("unknown setting %q (see `prompthelm settings list`)", key)
	}
	s.Normalize()
	return s.Validate()
}

func projectValue(svc *app.Service, key string) (string, error) {
	if svc.Project == nil {
		return "", errors.New("no repository override file (.prompthelm/config.json)")
	}
	p := svc.Project
	ptr := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	switch key {
	case "planner":
		return ptr(p.Planner), nil
	case "executor_model":
		return ptr(p.ExecutorModel), nil
	case "executor_agent":
		return ptr(p.ExecutorAgent), nil
	case "permissions":
		return ptr(p.Permissions), nil
	case "auto_commit":
		if p.AutoCommit == nil {
			return "", nil
		}
		return strconv.FormatBool(*p.AutoCommit), nil
	case "git_policy":
		return ptr(p.GitPolicy), nil
	case "hands_free":
		if p.HandsFree == nil {
			return "", nil
		}
		return strconv.FormatBool(*p.HandsFree), nil
	case "delegation":
		if p.Delegation == nil {
			return "", nil
		}
		return strconv.FormatBool(*p.Delegation), nil
	case "concurrency":
		if p.Concurrency == nil {
			return "", nil
		}
		return strconv.Itoa(*p.Concurrency), nil
	}
	return "", fmt.Errorf("unknown repository setting %q (planner, executor_model, executor_agent, permissions, auto_commit, git_policy, hands_free, delegation, concurrency)", key)
}

func setProjectValue(svc *app.Service, ws, key, value string) error {
	p := settings.Project{Version: 1}
	if svc.Project != nil {
		p = *svc.Project
	}
	v := strings.TrimSpace(value)
	switch key {
	case "planner":
		p.Planner = &v
	case "executor_model":
		p.ExecutorModel = &v
	case "executor_agent":
		p.ExecutorAgent = &v
	case "permissions":
		p.Permissions = &v
	case "auto_commit":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return errors.New("auto_commit must be true or false")
		}
		p.AutoCommit = &b
		policy := settings.GitPolicyOff
		if b {
			policy = settings.GitPolicyEnd
		}
		p.GitPolicy = &policy
	case "git_policy":
		if !settings.ValidGitPolicy(v) {
			return errors.New("git_policy must be off, end, or step")
		}
		p.GitPolicy = &v
		ac := v != settings.GitPolicyOff
		p.AutoCommit = &ac
	case "hands_free":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return errors.New("hands_free must be true or false")
		}
		p.HandsFree = &b
	case "delegation":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return errors.New("delegation must be true or false")
		}
		p.Delegation = &b
	case "concurrency":
		n, err := settings.ParseSettingInt("concurrency", v)
		if err != nil {
			return err
		}
		p.Concurrency = &n
	default:
		return fmt.Errorf("unknown repository setting %q", key)
	}
	return settings.SaveProject(ws, svc.Global, p)
}

func runRuns(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	p := paths()
	store := storage.NewStore(p.DataDir)
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("runs list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "machine-readable JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		runs, err := store.ListRuns()
		if err != nil {
			fmt.Fprintln(stderr, "✕ "+err.Error())
			return 1
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(runs)
			return 0
		}
		if len(runs) == 0 {
			fmt.Fprintln(stdout, "No saved runs.")
			return 0
		}
		for _, r := range runs {
			summary := ""
			if r.Brief != nil {
				summary = r.Brief.Summary(48)
			} else if r.Task != "" {
				summary = redact.Truncate(r.Task, 48)
			}
			fmt.Fprintf(stdout, "%-28s %-11s %s  %s\n", redact.SanitizeLine(r.ID), redact.SanitizeLine(string(r.Status)), r.CreatedAt.Local().Format("2006-01-02 15:04"), redact.SanitizeLine(summary))
		}
		return 0
	case "show":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: prompthelm runs show ID [--json]")
			return 2
		}
		id := args[1]
		fs := flag.NewFlagSet("runs show", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "machine-readable JSON")
		if err := fs.Parse(args[2:]); err != nil {
			return 2
		}
		r, err := store.LoadRun(id)
		if err != nil {
			fmt.Fprintln(stderr, "✕ "+err.Error())
			return 1
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(r)
			return 0
		}
		fmt.Fprintf(stdout, "run %s — %s\nworkspace: %s\nmodel: %s\n", redact.SanitizeLine(r.ID), redact.SanitizeLine(string(r.Status)), redact.SanitizeLine(r.Workspace), redact.SanitizeLine(r.ExecutorModel))
		if r.SessionID != "" {
			fmt.Fprintf(stdout, "session: %s\n", redact.SanitizeLine(r.SessionID))
		}
		if r.ResumeOf != "" {
			line := fmt.Sprintf("continuation of: %s", redact.SanitizeLine(r.ResumeOf))
			if r.Continuation != "" {
				line += " (" + redact.SanitizeLine(r.Continuation) + ")"
			}
			fmt.Fprintln(stdout, line)
			if r.ContinuationReason != "" {
				fmt.Fprintf(stdout, "continuation reason: %s\n", redact.SanitizeLine(r.ContinuationReason))
			}
			if r.FollowUp != "" {
				fmt.Fprintf(stdout, "follow-up: %s\n", redact.SanitizeLine(r.FollowUp))
			}
		}
		if r.Brief != nil {
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, redact.Clean(r.Brief.Render()))
		}
		fmt.Fprintf(stdout, "events: %d stored / %d total\n", len(r.Events), r.EventsTotal)
		if r.Usage.Known() {
			fmt.Fprintf(stdout, "usage: %s\n", usageString(r.Usage.InputTokens, r.Usage.OutputTokens, r.Usage.CostUSD))
		} else {
			fmt.Fprintln(stdout, "usage: unknown (provider supplied none)")
		}
		if r.GitPolicy != "" || r.AutoCommit {
			fmt.Fprintf(stdout, "git policy: %s (auto-commit %v)\n", orEmpty(r.GitPolicy), r.AutoCommit)
		}
		if r.HandsFree {
			fmt.Fprintln(stdout, "setup mode: hands-free")
		}
		if len(r.Steps) > 0 {
			fmt.Fprintf(stdout, "steps: %d observed\n", len(r.Steps))
			for _, st := range r.Steps {
				line := fmt.Sprintf("  step %d %s — %s", st.Index, redact.Truncate(redact.SanitizeLine(st.Label), 80), redact.SanitizeLine(st.Status))
				if st.Commit != "" {
					line += " · commit " + redact.SanitizeLine(st.Commit)
				}
				if len(st.ChangedFiles) > 0 {
					line += fmt.Sprintf(" · %d changed path(s)", len(st.ChangedFiles))
				}
				fmt.Fprintln(stdout, line)
			}
		}
		if r.Summary != nil {
			fmt.Fprintf(stdout, "summary: %s\n", redact.SanitizeLine(r.Summary.Headline))
			if r.Summary.Outcome != "" {
				fmt.Fprintf(stdout, "  outcome: %s\n", redact.SanitizeLine(r.Summary.Outcome))
			}
			if r.Summary.Usage != "" {
				fmt.Fprintf(stdout, "  usage: %s\n", redact.SanitizeLine(r.Summary.Usage))
			}
			for _, l := range r.Summary.Completed {
				fmt.Fprintf(stdout, "  completed: %s\n", redact.SanitizeLine(l))
			}
			for _, l := range r.Summary.Remaining {
				fmt.Fprintf(stdout, "  remaining: %s\n", redact.SanitizeLine(l))
			}
			for _, l := range r.Summary.NextActions {
				fmt.Fprintf(stdout, "  next: %s\n", redact.SanitizeLine(l))
			}
			for _, l := range r.Summary.Commits {
				fmt.Fprintf(stdout, "  commit: %s\n", redact.SanitizeLine(l))
			}
			for _, l := range r.Summary.Uncommitted {
				fmt.Fprintf(stdout, "  uncommitted: %s\n", redact.SanitizeLine(l))
			}
		}
		return 0
	default:
		fmt.Fprintf(stderr, "✕ unknown runs command %q\n", args[0])
		return 2
	}
}

func usageString(in, out *int64, cost *float64) string {
	parts := []string{}
	if in != nil {
		parts = append(parts, fmt.Sprintf("input %d", *in))
	}
	if out != nil {
		parts = append(parts, fmt.Sprintf("output %d", *out))
	}
	if cost != nil {
		parts = append(parts, fmt.Sprintf("cost $%.4f", *cost))
	}
	return strings.Join(parts, " · ")
}

func runModels(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	models, err := executor.DiscoverModels(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "✕ "+err.Error())
		return 1
	}
	filter := strings.ToLower(strings.Join(fs.Args(), " "))
	if *asJSON {
		filtered := make([]executor.Model, 0, len(models))
		for _, mo := range models {
			if filter == "" || strings.Contains(strings.ToLower(mo.ID), filter) {
				filtered = append(filtered, mo)
			}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(filtered)
		return 0
	}
	for _, mo := range models {
		if filter != "" && !strings.Contains(strings.ToLower(mo.ID), filter) {
			continue
		}
		fmt.Fprintln(stdout, mo.ID)
	}
	return 0
}

func runAgents(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agents", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	agents, err := executor.DiscoverAgents(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "✕ "+err.Error())
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(agents)
		return 0
	}
	for _, a := range agents {
		fmt.Fprintf(stdout, "%-14s %-8s %s\n", redact.SanitizeLine(a.ID), redact.SanitizeLine(a.Mode), redact.SanitizeLine(a.Description))
	}
	return 0
}

func runConnect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	doLogin := fs.Bool("login", false, "run the official interactive login flow for the chosen planner")
	// Accept flags before or after the optional planner name.
	var flagArgs, positional []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
		} else {
			positional = append(positional, a)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	choice := "codex"
	if len(positional) > 0 {
		choice = positional[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var adapter planner.Adapter
	switch choice {
	case "codex":
		adapter = planner.NewCodex()
	case "claude":
		adapter = planner.NewClaude()
	case "demo":
		adapter = planner.NewDemo()
	default:
		fmt.Fprintf(stderr, "✕ unknown planner %q (codex, claude, demo)\n", choice)
		return 2
	}
	if *doLogin {
		path, largs, ok := adapter.LoginCommand()
		if !ok {
			fmt.Fprintln(stdout, "Demo planner needs no login.")
			return 0
		}
		if path == "" {
			var err error
			path, err = exec.LookPath(choice)
			if err != nil {
				fmt.Fprintf(stderr, "✕ %s is not installed or not on PATH\n", choice)
				return 1
			}
		}
		cmd := exec.Command(path, largs...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(stderr, "✕ login failed: "+err.Error())
			return 1
		}
		fmt.Fprintln(stdout, "✓ login flow finished; run `prompthelm connect "+choice+"` to verify")
		return 0
	}
	c := adapter.Probe(ctx)
	if c.Installed {
		fmt.Fprintf(stdout, "✓ %s installed\n", c.Name)
	} else {
		fmt.Fprintf(stdout, "✕ %s missing\n", c.Name)
	}
	if c.Version != "" {
		fmt.Fprintf(stdout, "  version: %s\n", c.Version)
	}
	if c.Installed {
		auth := "✕ not authenticated"
		if c.AuthOK {
			auth = "✓ auth ok"
		}
		fmt.Fprintf(stdout, "  auth:    %s", auth)
		if c.AuthStatus != "" {
			fmt.Fprintf(stdout, " (%s)", c.AuthStatus)
		}
		fmt.Fprintln(stdout)
	}
	if c.LoginHint != "" {
		fmt.Fprintf(stdout, "  login:   %s (official interactive flow; run with --login)\n", c.LoginHint)
	}
	if c.Setup != "" && (!c.Installed || !c.AuthOK) {
		fmt.Fprintf(stdout, "  setup:   %s\n", c.Setup)
	}
	if c.Err != "" {
		fmt.Fprintf(stdout, "  warning: %s\n", c.Err)
	}
	oc := executor.Probe(ctx)
	if oc.Installed {
		fmt.Fprintf(stdout, "✓ OpenCode installed %s (executor)\n", oc.Version)
	} else {
		fmt.Fprintf(stdout, "✕ OpenCode missing — %s\n", oc.Setup)
	}
	fmt.Fprintln(stdout, "Only one planner is required. The offline demo works without any CLI.")
	return 0
}
