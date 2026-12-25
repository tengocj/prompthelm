// Package app holds noninteractive product flows (doctor, offline demo
// script) shared by the CLI entrypoint.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/prompthelm/prompthelm/internal/buildinfo"
	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/executor"
	"github.com/prompthelm/prompthelm/internal/git"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/storage"
)

// DoctorReport is the machine-readable doctor output.
type DoctorReport struct {
	Version      string                          `json:"version"`
	Platform     string                          `json:"platform"`
	Workspace    string                          `json:"workspace"`
	ConfigDir    string                          `json:"config_dir"`
	DataDir      string                          `json:"data_dir"`
	SettingsOK   bool                            `json:"settings_ok"`
	SettingsErr  string                          `json:"settings_error,omitempty"`
	ProjectFile  bool                            `json:"project_settings_present"`
	ProjectTrust bool                            `json:"project_settings_trusted"`
	Git          git.Snapshot                    `json:"git"`
	Planners     map[string]planner.Capabilities `json:"planners"`
	OpenCode     executor.Capabilities           `json:"opencode"`
	Models       []executor.Model                `json:"models,omitempty"`
	ModelsErr    string                          `json:"models_error,omitempty"`
	Agents       []executor.AgentInfo            `json:"agents,omitempty"`
	AgentsErr    string                          `json:"agents_error,omitempty"`
	Runs         int                             `json:"runs"`
}

// Doctor probes local tools and configuration without paid model calls,
// credential-store reads, or auth changes.
func Doctor(ctx context.Context, paths storage.Paths, workspace string) DoctorReport {
	rep := DoctorReport{
		Version:   buildinfo.Version,
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		Workspace: workspace,
		ConfigDir: paths.ConfigDir,
		DataDir:   paths.DataDir,
		Planners:  map[string]planner.Capabilities{},
	}
	global, err := settings.LoadGlobal(paths.ConfigDir)
	if err != nil {
		rep.SettingsErr = err.Error()
	} else {
		rep.SettingsOK = true
	}
	if _, exists, perr := settings.LoadProject(workspace); perr != nil {
		rep.ProjectFile = true
		if rep.SettingsErr == "" {
			rep.SettingsErr = perr.Error()
			rep.SettingsOK = false
		}
	} else if exists {
		rep.ProjectFile = true
		rep.ProjectTrust = global.IsTrusted(workspace)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rep.Git = git.Observe(ctx, workspace)
	// Probe each external capability with its own bounded timeout in parallel
	// so one slow CLI cannot cause later probes to be falsely reported as failed.
	const doctorProbeTimeout = 12 * time.Second
	var codexCaps, claudeCaps, demoCaps planner.Capabilities
	var openCode executor.Capabilities
	var models []executor.Model
	var modelsErr error
	var agents []executor.AgentInfo
	var agentsErr error
	var wg sync.WaitGroup
	runProbe := func(fn func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, doctorProbeTimeout)
			defer cancel()
			fn(cctx)
		}()
	}
	runProbe(func(c context.Context) { codexCaps = planner.NewCodex().Probe(c) })
	runProbe(func(c context.Context) { claudeCaps = planner.NewClaude().Probe(c) })
	runProbe(func(c context.Context) { demoCaps = planner.NewDemo().Probe(c) })
	runProbe(func(c context.Context) { openCode = executor.Probe(c) })
	runProbe(func(c context.Context) {
		if m, err := executor.DiscoverModels(c); err != nil {
			modelsErr = err
		} else {
			models = m
		}
	})
	runProbe(func(c context.Context) {
		if a, err := executor.DiscoverAgents(c); err != nil {
			agentsErr = err
		} else {
			agents = a
		}
	})
	wg.Wait()
	rep.Planners["codex"] = codexCaps
	rep.Planners["claude"] = claudeCaps
	rep.Planners[planner.DemoName] = demoCaps
	rep.OpenCode = openCode
	if modelsErr != nil {
		rep.ModelsErr = modelsErr.Error()
	} else {
		rep.Models = models
	}
	if agentsErr != nil {
		rep.AgentsErr = agentsErr.Error()
	} else {
		rep.Agents = agents
	}
	store := storage.NewStore(paths.DataDir)
	if runs, err := store.ListRuns(); err == nil {
		rep.Runs = len(runs)
	}
	return rep
}

// WriteDoctorText prints a concise human-readable doctor report.
func WriteDoctorText(w io.Writer, rep DoctorReport) {
	fmt.Fprintf(w, "PromptHelm doctor\n")
	fmt.Fprintf(w, "  version      %s (%s)\n", rep.Version, rep.Platform)
	fmt.Fprintf(w, "  workspace    %s\n", rep.Workspace)
	fmt.Fprintf(w, "  config dir   %s\n", rep.ConfigDir)
	fmt.Fprintf(w, "  data dir     %s\n", rep.DataDir)
	fmt.Fprintf(w, "  settings     %s\n", okLabel(rep.SettingsOK, rep.SettingsErr))
	if rep.ProjectFile {
		fmt.Fprintf(w, "  repo settings present; trusted: %v\n", rep.ProjectTrust)
	} else {
		fmt.Fprintf(w, "  repo settings none (.prompthelm/config.json)\n")
	}
	if rep.Git.IsRepo {
		branch := rep.Git.Branch
		if branch == "" {
			branch = "detached"
		}
		fmt.Fprintf(w, "  git          repo %s @%s, %d changed path(s)\n", branch, rep.Git.Head, len(rep.Git.Files))
	} else {
		fmt.Fprintf(w, "  git          not a repository (executor still works; Git verification unavailable)\n")
	}
	fmt.Fprintf(w, "  planners\n")
	for _, name := range []string{"codex", "claude", planner.DemoName} {
		c := rep.Planners[name]
		fmt.Fprintf(w, "    %-7s %s\n", name, capabilityLine(c))
		if c.Installed && c.AuthOK == false && c.AuthStatus != "" {
			fmt.Fprintf(w, "            hint: run `%s` (official interactive login)\n", c.LoginHint)
		}
		if c.Installed && !c.AuthOK && c.Setup != "" {
			fmt.Fprintf(w, "            setup: %s\n", c.Setup)
		}
	}
	fmt.Fprintf(w, "  opencode %s\n", executorCapabilityLine(rep.OpenCode))
	if !rep.OpenCode.Installed {
		fmt.Fprintf(w, "            setup: %s\n", executor.ExecutorSetup)
	}
	if rep.ModelsErr != "" {
		fmt.Fprintf(w, "    models     error: %s\n", rep.ModelsErr)
	} else {
		fmt.Fprintf(w, "    models     %d discovered\n", len(rep.Models))
	}
	if rep.AgentsErr != "" {
		fmt.Fprintf(w, "    agents     error: %s\n", rep.AgentsErr)
	} else {
		fmt.Fprintf(w, "    agents     %d discovered\n", len(rep.Agents))
	}
	fmt.Fprintf(w, "  runs         %d journal(s)\n", rep.Runs)
}

func okLabel(ok bool, errMsg string) string {
	if ok {
		return "valid"
	}
	return "invalid: " + errMsg
}

func capabilityLine(c planner.Capabilities) string {
	if !c.Installed {
		return "✕ missing — " + c.Setup
	}
	status := "✓ installed"
	if c.Version != "" {
		status += " " + c.Version
	}
	if c.AuthOK {
		status += " · auth ok"
		if c.AuthStatus != "" {
			status += " (" + c.AuthStatus + ")"
		}
	} else if c.AuthStatus != "" {
		status += " · ▲ " + c.AuthStatus
	}
	if c.Err != "" {
		status += " · " + c.Err
	}
	return status
}

func executorCapabilityLine(c executor.Capabilities) string {
	if !c.Installed {
		return "✕ missing — " + c.Setup
	}
	status := "✓ installed"
	if c.Version != "" {
		status += " " + c.Version
	}
	if c.Err != "" {
		status += " · " + c.Err
	}
	return status
}

// WriteDoctorJSON prints the doctor report as indented JSON.
func WriteDoctorJSON(w io.Writer, rep DoctorReport) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

// DemoScript runs the offline guided demo noninteractively and writes a
// deterministic walkthrough using synthetic data only.
func DemoScript(ctx context.Context, w io.Writer) error {
	d := planner.NewDemo()
	first, err := d.Plan(ctx, planner.Request{Task: "Add a safe divide helper to the calculator", IsolatedDir: "(demo, no directory)"})
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "PromptHelm offline demo (synthetic data, no network or CLI required)")
	fmt.Fprintln(w, "workspace: offline-demo/ (synthetic)")
	fmt.Fprintln(w, "planner:   demo (offline)")
	fmt.Fprintln(w, "executor:  offline demo simulator")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "1. Task: Add a safe divide helper to the calculator")
	qs := first.Reply.Questions
	fmt.Fprintf(w, "2. Planner asks %d follow-up question(s):\n", len(qs))
	for i, q := range qs {
		fmt.Fprintf(w, "   %d. %s\n", i+1, q)
	}
	answer := "Return an error on division by zero and cover it with table tests."
	fmt.Fprintf(w, "3. Answer: %s\n", answer)
	second, err := d.Plan(ctx, planner.Request{
		Task:        answer,
		Transcript:  []planner.Turn{{Role: "user", Text: "Add a safe divide helper to the calculator"}, {Role: "planner", Text: strings.Join(qs, "\n")}, {Role: "user", Text: answer}},
		IsolatedDir: "(demo, no directory)",
	})
	if err != nil {
		return err
	}
	if second.Reply.Brief == nil {
		return fmt.Errorf("demo planner returned no brief")
	}
	b := *second.Reply.Brief
	fmt.Fprintln(w, "4. Editable execution brief:")
	for _, line := range strings.Split(strings.TrimRight(b.Render(), "\n"), "\n") {
		fmt.Fprintf(w, "   %s\n", line)
	}
	approvalHash := event.Hash(b.Render() + "\nmodel=acme/team/demo-model\npermissions=standard\ngit_policy=off")[:12]
	fmt.Fprintf(w, "5. Approval gate: prompt + destination model + destination directory + permissions + Git policy are shown before execution.\n   binding hash: %s (synthetic; any material edit or model/agent/setup change re-binds approval)\n", approvalHash)
	fmt.Fprintln(w, "6. Setup mode (hands-free): opt-in only. When enabled globally, per repository, or with /hands-free for the session, clarification questions are answered with explicitly logged assumptions, the approval gate is entered automatically, and the run starts; the approval hash is still recorded.")
	fmt.Fprintln(w, "7. Synthetic run activity:")
	var events []string
	res := executor.DemoRun(ctx, executor.RunRequest{
		RunID: "demo-run", Prompt: b.Render(), Workspace: "offline-demo", Model: "acme/team/demo-model",
		Permissions: "standard",
		OnEvent: func(e eventAlias) {
			if e.Type == "text" || e.Type == "tool_completed" || e.Type == "test_result" || e.Type == "agent_started" || e.Type == "agent_completed" || e.Type == "step_finished" || e.Type == "step_completed" || e.Type == "background_wait" || e.Type == "commit" || e.Type == "file_change" {
				events = append(events, fmt.Sprintf("%s %s", e.Type, e.Text))
			}
		},
	})
	for _, line := range events {
		fmt.Fprintf(w, "   - %s\n", line)
	}
	fmt.Fprintf(w, "8. Run result: completed=%v (synthetic); session=%s; tasks evolve as work progresses and the reviewer's approval wait is a visible blocker that resolves.\n", res.Completed, res.SessionID)
	var followTexts []string
	followRes := executor.DemoRun(ctx, executor.RunRequest{
		RunID: "demo-follow-up", Prompt: b.Render() + "\n\nFollow-up: keep the guard and add a caller check.", Workspace: "offline-demo", Model: "acme/team/demo-model",
		Permissions: "standard", FollowUp: "Keep the guard and add a caller check.", ResumeOf: "demo-run",
		OnEvent: func(e eventAlias) {
			if e.Type == "agent_started" || e.Type == "agent_completed" || e.Type == "test_result" || e.Type == "step_completed" || e.Type == "file_change" {
				followTexts = append(followTexts, fmt.Sprintf("%s %s", e.Type, e.Text))
			}
		},
	})
	fmt.Fprintf(w, "9. Follow-up demo (synthetic): a correction is refined into a new editable brief preserving completed work; enter starts a linked fresh continuation. completed=%v session=%s; %d follow-up events observed, including nested verification and a resolved approval blocker.\n", followRes.Completed, followRes.SessionID, len(followTexts))
	fmt.Fprintln(w, "10. Agents and sessions: the observed agent tree separates active agents, background jobs, approval waits, and inactive agents; failures stay visible. Session totals are shown separately from streamed step usage so tokens are never counted twice.")
	fmt.Fprintln(w, "11. Git commit policy (no real Git mutation in the demo): off (default) observes changed paths and commits only on request; end commits remaining Git-observed changed paths after a completed run; step commits Git-observed paths at each completed step boundary and commits trailing changes at finalization. Pre-existing user changes are never swept into auto-commits.")
	fmt.Fprintln(w, "12. Evidence is labelled: test results are reported by the agent; Git commits and changed files are Git-verified; the offline demo marks commits/files as synthetic. A persisted run summary separates Completed (observed) from Remaining / unresolved.")
	fmt.Fprintln(w, "13. Launch the interactive guided demo with: prompthelm demo --interactive")
	return nil
}

// WorkspacePath resolves and cleans a workspace path.
func WorkspacePath(flagDir, cwd string, s settings.Settings) (string, error) {
	dir := flagDir
	if dir == "" {
		if strings.TrimSpace(s.Workspace) != "" {
			dir = s.Workspace
		} else {
			dir = cwd
		}
	}
	if strings.HasPrefix(dir, "~") {
		if home, err := os.UserHomeDir(); err == nil && (dir == "~" || strings.HasPrefix(dir, "~/")) {
			dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs), nil
}
