package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/keepawake"
	"github.com/prompthelm/prompthelm/internal/planner"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

func fakeKeepAwakeController(t *testing.T) *keepawake.Controller {
	t.Helper()
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep unavailable")
	}
	script := filepath.Join(t.TempDir(), "caffeinate")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec "+sleepPath+" 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctl := &keepawake.Controller{
		GOOS:     "darwin",
		LookPath: func(name string) (string, error) { return script, nil },
		Command:  exec.Command,
		PID:      os.Getpid(),
	}
	t.Cleanup(func() { _ = ctl.Stop() })
	return ctl
}

func TestKeepAwakePreferenceDefaultsOffAndDoesNotTouchWorkloadsWhenDisabled(t *testing.T) {
	m, _ := newQueueTestModel(t)
	if m.svc.Settings.KeepAwake || m.svc.Global.KeepAwake {
		t.Fatalf("default keep_awake should be false: eff=%v global=%v", m.svc.Settings.KeepAwake, m.svc.Global.KeepAwake)
	}
	ctl := fakeKeepAwakeController(t)
	m.qKeepAwakeCtl = ctl
	m.beginKeepAwakeWorkload("run:r1")
	if ctl.Active() || m.qKeepAwake {
		t.Fatalf("disabled preference started caffeinate: active=%v manual=%v", ctl.Active(), m.qKeepAwake)
	}
	m.endKeepAwakeWorkload("run:r1")
	if ctl.Active() {
		t.Fatal("no work should leave caffeinate active")
	}
}

func TestKeepAwakeAutomaticLifecycleOverlapIdempotencyAndRelease(t *testing.T) {
	m, _ := newQueueTestModel(t)
	ctl := fakeKeepAwakeController(t)
	m.qKeepAwakeCtl = ctl
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	if ctl.Active() {
		t.Fatal("enabling preference with no active workload should not start caffeinate")
	}
	m.mode = ModeSettings
	m.setIdx = settingRowIndex(t, m.settingDefs(), "keep_awake")
	if !strings.Contains(plainView(m), "Keep-awake") || !strings.Contains(plainView(m), "keep-awake off") {
		t.Fatalf("settings row missing keep-awake:\n%s", plainView(m))
	}
	m.mode = ModeHome

	// Two overlapping workloads retain one assertion until both end.
	m.beginKeepAwakeWorkload("run:r1")
	if !ctl.Active() {
		t.Fatal("automatic keep-awake did not start for active run")
	}
	line := m.keepAwakeStatusLine()
	if !strings.Contains(line, "keep-awake active") || !strings.Contains(line, "auto") || !strings.Contains(line, "closed lid") {
		t.Fatalf("automatic status=%q", line)
	}
	m.beginKeepAwakeWorkload("run:r1") // repeated start is idempotent
	m.beginKeepAwakeWorkload("plan:2")
	if !ctl.Active() {
		t.Fatal("overlapping workload dropped active caffeinate")
	}
	m.endKeepAwakeWorkload("run:r1")
	if !ctl.Active() {
		t.Fatal("released while overlapping planning workload still active")
	}
	m.endKeepAwakeWorkload("plan:2")
	if ctl.Active() {
		t.Fatal("did not release after last workload ended")
	}
	m.endKeepAwakeWorkload("plan:2") // repeated end is safe
	if ctl.Active() {
		t.Fatal("repeated end changed active state")
	}
}

func TestKeepAwakeRuntimeToggleStartsAndStopsDuringActiveWorkload(t *testing.T) {
	m, _ := newQueueTestModel(t)
	ctl := fakeKeepAwakeController(t)
	m.qKeepAwakeCtl = ctl
	m.beginKeepAwakeWorkload("run:live")
	if ctl.Active() {
		t.Fatal("should stay off before runtime enable")
	}
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	if !ctl.Active() || !strings.Contains(m.keepAwakeStatusLine(), "keep-awake active") {
		t.Fatalf("runtime enable did not acquire assertion: active=%v status=%q", ctl.Active(), m.keepAwakeStatusLine())
	}
	loaded, err := settings.LoadGlobal(m.opt.Paths.ConfigDir)
	if err != nil || !loaded.KeepAwake {
		t.Fatalf("keep_awake not persisted: loaded=%v err=%v", loaded.KeepAwake, err)
	}
	if err := m.applyGlobalSetting("keep_awake", "false"); err != nil {
		t.Fatal(err)
	}
	if ctl.Active() {
		t.Fatal("runtime disable did not release assertion")
	}
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	if !ctl.Active() {
		t.Fatal("re-enable did not reacquire assertion")
	}
	m.endKeepAwakeWorkload("run:live")
	if ctl.Active() {
		t.Fatal("assertion remained after workload ended")
	}
	loaded, err = settings.LoadGlobal(m.opt.Paths.ConfigDir)
	if err != nil || !loaded.KeepAwake {
		t.Fatalf("runtime toggle not persisted: loaded=%v err=%v", loaded.KeepAwake, err)
	}
}

func TestKeepAwakeFailureSurfacedAndRetriedOnNextEpisode(t *testing.T) {
	m, _ := newQueueTestModel(t)
	lookups := 0
	ctl := &keepawake.Controller{
		GOOS: "darwin",
		LookPath: func(string) (string, error) {
			lookups++
			return "", os.ErrNotExist
		},
	}
	m.qKeepAwakeCtl = ctl
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	m.beginKeepAwakeWorkload("run:fail")
	if ctl.Active() || lookups != 1 {
		t.Fatalf("expected one failed lookup: active=%v lookups=%d", ctl.Active(), lookups)
	}
	if !strings.Contains(m.errMsg, "caffeinate not found") || !strings.Contains(m.keepAwakeStatusLine(), "caffeinate not found") {
		t.Fatalf("failure not surfaced: err=%q status=%q", m.errMsg, m.keepAwakeStatusLine())
	}
	// Repeated reconcile while the same desired episode stays true does not
	// respawn/look up in a loop.
	m.beginKeepAwakeWorkload("run:fail")
	if lookups != 1 {
		t.Fatalf("failure retried within same episode: lookups=%d", lookups)
	}
	m.endKeepAwakeWorkload("run:fail")
	m.beginKeepAwakeWorkload("run:next")
	if lookups != 2 {
		t.Fatalf("next workload episode did not retry: lookups=%d", lookups)
	}
	m.endKeepAwakeWorkload("run:next")
}

func TestKeepAwakeNonDarwinPlatformIsolation(t *testing.T) {
	m, _ := newQueueTestModel(t)
	ctl := &keepawake.Controller{
		GOOS: "linux",
		LookPath: func(string) (string, error) {
			t.Fatal("lookup should not run on linux")
			return "", nil
		},
	}
	m.qKeepAwakeCtl = ctl
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	m.beginKeepAwakeWorkload("run:linux")
	if ctl.Active() || !strings.Contains(m.errMsg, "unavailable on linux") || !strings.Contains(m.keepAwakeStatusLine(), "unavailable on linux") {
		t.Fatalf("non-darwin degrade failed: active=%v err=%q status=%q", ctl.Active(), m.errMsg, m.keepAwakeStatusLine())
	}
	m.endKeepAwakeWorkload("run:linux")
}

func TestKeepAwakePlanningEndCancelRunFinalizeQuitRelease(t *testing.T) {
	m, _ := newQueueTestModel(t)
	ctl := fakeKeepAwakeController(t)
	m.qKeepAwakeCtl = ctl
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}

	// Plan completion releases the planning workload.
	m.planID = 7
	m.cancelPlan = func() {}
	m.mode = ModeThinking
	m.beginKeepAwakeWorkload("plan:7")
	if !ctl.Active() {
		t.Fatal("planning workload did not acquire assertion")
	}
	m.Update(planDoneMsg{reqID: 7, resp: planner.Response{Reply: brief.PlannerReply{Kind: "questions", Questions: []string{"Which file?"}}}})
	if ctl.Active() {
		t.Fatal("plan completion did not release assertion")
	}

	// Planning cancellation releases the planning workload.
	m.planID = 8
	canceled := false
	m.cancelPlan = func() { canceled = true }
	m.mode = ModeThinking
	m.beginKeepAwakeWorkload("plan:8")
	if !ctl.Active() {
		t.Fatal("planning cancel setup did not acquire assertion")
	}
	_, _ = m.handleKey(testKey("ctrl+c"))
	if !canceled || ctl.Active() {
		t.Fatalf("planning cancel failed: canceled=%v active=%v", canceled, ctl.Active())
	}

	// A run keeps the assertion through cancellation/finalization and releases
	// when the finalized run settles.
	run := m.svc.NewRun(m.now(), true, "finalize me")
	run.Workspace = m.workspace
	run.Status = state.StatusCancelled
	m.run = run
	m.activeRun = run
	m.running = true
	m.beginKeepAwakeWorkload("run:" + run.ID)
	if !ctl.Active() {
		t.Fatal("run workload did not acquire assertion")
	}
	cancelCalled := false
	m.cancelRun = func() { cancelCalled = true }
	m.cancelActiveRun()
	if !cancelCalled || !ctl.Active() {
		t.Fatalf("cancel released prematurely: canceled=%v active=%v", cancelCalled, ctl.Active())
	}
	m.Update(finalizeDoneMsg{run: run})
	if ctl.Active() {
		t.Fatal("run finalization did not release assertion")
	}

	// Quit force-releases even if workloads are still registered.
	m.beginKeepAwakeWorkload("run:still-live")
	if !ctl.Active() {
		t.Fatal("quit setup did not acquire assertion")
	}
	cmd := m.quitModel()
	if cmd == nil || ctl.Active() {
		t.Fatalf("quit did not release assertion: active=%v", ctl.Active())
	}
}

func TestKeepAwakeStatusVisibleInRunView(t *testing.T) {
	m, _ := newQueueTestModel(t)
	ctl := fakeKeepAwakeController(t)
	m.qKeepAwakeCtl = ctl
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	run := m.svc.NewRun(m.now(), true, "show keep awake")
	run.Workspace = m.workspace
	run.Status = state.StatusRunning
	run.StartedAt = m.now()
	m.run = run
	m.activeRun = run
	m.running = true
	m.mode = ModeRunning
	m.beginKeepAwakeWorkload("run:" + run.ID)
	defer m.endKeepAwakeWorkload("run:" + run.ID)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	view := plainView(m)
	if !strings.Contains(view, "keep-awake active") || !strings.Contains(view, "closed lid") {
		t.Fatalf("run view missing keep-awake status:\n%s", view)
	}
}

func TestKeepAwakeManualQueueOverrideAndAutoOverlapProtection(t *testing.T) {
	m, _ := newQueueTestModel(t)
	ctl := fakeKeepAwakeController(t)
	m.qKeepAwakeCtl = ctl
	if err := m.applyGlobalSetting("keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	m.beginKeepAwakeWorkload("run:auto")
	if !ctl.Active() || !strings.Contains(m.keepAwakeStatusLine(), "(auto") {
		t.Fatalf("auto workload not active: active=%v status=%q", ctl.Active(), m.keepAwakeStatusLine())
	}
	// StopQueueKeepAwake (used after queue pause/batch completion) clears the
	// manual override but must preserve the automatic workload assertion.
	m.qKeepAwake = true
	m.stopQueueKeepAwake()
	if !ctl.Active() || !strings.Contains(m.keepAwakeStatusLine(), "(auto") {
		t.Fatalf("stopQueueKeepAwake dropped auto assertion: active=%v status=%q", ctl.Active(), m.keepAwakeStatusLine())
	}
	// A manual toggle off while auto workload is active also keeps auto on.
	m.toggleQueueKeepAwake() // manual on
	if !m.qKeepAwake {
		t.Fatal("manual toggle did not enable")
	}
	m.toggleQueueKeepAwake() // manual off, auto remains
	if m.qKeepAwake || !ctl.Active() {
		t.Fatalf("manual off dropped auto assertion: manual=%v active=%v", m.qKeepAwake, ctl.Active())
	}
	// Leaving auto workload keeps manual assertion when manual is on.
	m.qKeepAwake = true
	m.endKeepAwakeWorkload("run:auto")
	if !ctl.Active() || !strings.Contains(m.keepAwakeStatusLine(), "(manual") {
		t.Fatalf("manual assertion not retained: active=%v status=%q", ctl.Active(), m.keepAwakeStatusLine())
	}
	m.qKeepAwake = false
	m.reconcileKeepAwake()
	if ctl.Active() {
		t.Fatal("assertion not released after both auto and manual ended")
	}
}
