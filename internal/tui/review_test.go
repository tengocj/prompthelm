package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/prompthelm/prompthelm/internal/event"
	"github.com/prompthelm/prompthelm/internal/redact"
	"github.com/prompthelm/prompthelm/internal/settings"
	"github.com/prompthelm/prompthelm/internal/state"
)

// clickButton finds label in the currently rendered view and sends one left
// mouse press on its first cell. It returns the command produced by Update so
// callers can pump asynchronous work.
func clickButton(t *testing.T, m *Model, label string) tea.Cmd {
	t.Helper()
	view := plainView(m)
	for y, line := range strings.Split(view, "\n") {
		if x := strings.Index(line, label); x >= 0 {
			_, cmd := m.Update(tea.MouseMsg{
				Button: tea.MouseButtonLeft,
				Action: tea.MouseActionPress,
				X:      strWidth(line[:x]),
				Y:      y,
			})
			return cmd
		}
	}
	t.Fatalf("missing clickable %q in view:\n%s", label, view)
	return nil
}

func clickAt(t *testing.T, m *Model, x, y int) tea.Cmd {
	t.Helper()
	_, cmd := m.Update(tea.MouseMsg{
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
		X:      x,
		Y:      y,
	})
	return cmd
}

func reviewBriefAt64(t *testing.T) *Model {
	t.Helper()
	m, _ := newTestModel(t, true)
	pump(m, m.Init())
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	send(m, "ctrl+u")
	send(m, "Add a safe divide helper to the calculator")
	pump(m, clickButton(t, m, "[Plan]"))
	if m.Mode() != ModeQuestions {
		t.Fatalf("after Plan click mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	send(m, "Use table tests and safe defaults.")
	pump(m, clickButton(t, m, "[Send answer]"))
	if m.Mode() != ModeBrief {
		t.Fatalf("after answer click mode=%s err=%q view:\n%s", m.Mode(), m.errMsg, plainView(m))
	}
	return m
}

func TestReviewMouseOnlyFlowOverflowMenuExactPromptAndExecution(t *testing.T) {
	m := reviewBriefAt64(t)
	assertFrameBounds(t, m)
	view := plainView(m)
	for _, want := range []string{"[Review]", "[Edit]", "[Revise]", "[Undo]", "[Copy]", "[Save]", "[Back]", "[More]"} {
		if !strings.Contains(view, want) {
			t.Fatalf("brief 64x20 missing %q:\n%s", want, view)
		}
	}

	// Overflow exposes every action that did not fit.
	pump(m, clickButton(t, m, "[More]"))
	if m.Mode() != ModeActionMenu {
		t.Fatalf("More click mode=%s", m.Mode())
	}
	menu := plainView(m)
	for _, want := range []string{"Actions", "[Compare]", "[Exact prompt]", "[Back]", "primary", "secondary"} {
		if !strings.Contains(menu, want) {
			t.Fatalf("action menu missing %q:\n%s", want, menu)
		}
	}
	assertFrameBounds(t, m)
	pump(m, clickButton(t, m, "[Compare]"))
	if m.Mode() != ModeDiff {
		t.Fatalf("Compare click mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if !strings.Contains(plainView(m), "Brief diff") {
		t.Fatalf("Compare did not open brief diff:\n%s", plainView(m))
	}
	pump(m, clickButton(t, m, "[Back]"))
	if m.Mode() != ModeBrief {
		t.Fatalf("Back from diff mode=%s", m.Mode())
	}

	// Exact prompt preview scrolls with the wheel, copies, and returns.
	pump(m, clickButton(t, m, "[More]"))
	pump(m, clickButton(t, m, "[Exact prompt]"))
	if m.Mode() != ModeExactPrompt {
		t.Fatalf("Exact prompt click mode=%s err=%q", m.Mode(), m.errMsg)
	}
	exact := plainView(m)
	wantHash := event.Hash(m.executionPrompt())
	for _, want := range []string{"Exact prompt", "exact bytes", "source: brief", wantHash, "c copy exact bytes"} {
		if !strings.Contains(exact, want) {
			t.Fatalf("exact prompt view missing %q:\n%s", want, exact)
		}
	}
	before := m.exactPromptScroll
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.exactPromptScroll <= before {
		t.Fatalf("wheel did not scroll exact prompt: %d -> %d", before, m.exactPromptScroll)
	}
	pump(m, clickButton(t, m, "[Back]"))
	if m.Mode() != ModeBrief {
		t.Fatalf("Back from exact prompt mode=%s", m.Mode())
	}

	// Edit via single-click, save, then undo restores the previous brief.
	oldTitle := m.brief.Title
	pump(m, clickButton(t, m, "[Edit]"))
	if m.Mode() != ModeBriefEdit {
		t.Fatalf("Edit click mode=%s", m.Mode())
	}
	send(m, "ctrl+u")
	send(m, "Edited title")
	pump(m, clickButton(t, m, "[Save]"))
	if m.Mode() != ModeBrief || m.brief.Title != "Edited title" {
		t.Fatalf("save edit mode=%s title=%q", m.Mode(), m.brief.Title)
	}
	pump(m, clickButton(t, m, "[Undo]"))
	if m.brief.Title != oldTitle {
		t.Fatalf("undo title=%q want %q", m.brief.Title, oldTitle)
	}
	// Cancel edit leaves the brief unchanged.
	pump(m, clickButton(t, m, "[Edit]"))
	send(m, "ctrl+u")
	send(m, "Discarded")
	pump(m, clickButton(t, m, "[Cancel]"))
	if m.Mode() != ModeBrief || m.brief.Title != oldTitle {
		t.Fatalf("cancel edit mode=%s title=%q", m.Mode(), m.brief.Title)
	}
	// Revise is reachable as a single click too.
	pump(m, clickButton(t, m, "[Revise]"))
	if m.Mode() != ModeRevise {
		t.Fatalf("Revise click mode=%s", m.Mode())
	}
	pump(m, clickButton(t, m, "[Back]"))
	if m.Mode() != ModeBrief {
		t.Fatalf("Back from revise mode=%s", m.Mode())
	}

	// Approval keeps the destination visible at 64x20; exact prompt and
	// payload live in the overflow menu.
	pump(m, clickButton(t, m, "[Review]"))
	if m.Mode() != ModeApproval {
		t.Fatalf("Review click mode=%s err=%q", m.Mode(), m.errMsg)
	}
	approval := plainView(m)
	for _, want := range []string{"Approve execution", "Destination model", "Agent", "Working directory", "Permissions", "[Approve & run]", "[Back]", "[More]"} {
		if !strings.Contains(approval, want) {
			t.Fatalf("approval 64x20 missing %q:\n%s", want, approval)
		}
	}
	assertFrameBounds(t, m)
	pump(m, clickButton(t, m, "[More]"))
	moreMenu := plainView(m)
	for _, want := range []string{"[Exact prompt]", "[Payload]", "[Trust]"} {
		if !strings.Contains(moreMenu, want) {
			t.Fatalf("approval overflow missing %q:\n%s", want, moreMenu)
		}
	}
	pump(m, clickButton(t, m, "[Exact prompt]"))
	if m.Mode() != ModeExactPrompt {
		t.Fatalf("approval exact prompt mode=%s", m.Mode())
	}
	exact = plainView(m)
	if !strings.Contains(exact, "[Approve & run]") || !strings.Contains(exact, wantHash) {
		t.Fatalf("approval exact view missing approve/hash:\n%s", exact)
	}
	pump(m, clickButton(t, m, "[Back]"))
	if m.Mode() != ModeApproval {
		t.Fatalf("exact back mode=%s", m.Mode())
	}
	runCmd := clickButton(t, m, "[Approve & run]")
	if m.Mode() != ModeRunning || !m.running {
		t.Fatalf("Approve & run click mode=%s running=%v err=%q", m.Mode(), m.running, m.errMsg)
	}
	pump(m, runCmd)
	if m.Run() == nil || m.Run().Status != state.StatusCompleted {
		t.Fatalf("demo run did not complete: %+v", m.Run())
	}
	if m.Run().Prompt != m.executionPrompt() || m.Run().PromptHash != event.Hash(m.Run().Prompt) {
		t.Fatalf("run prompt/hash mismatch")
	}
}

func TestReviewExactPromptBytesCanonicalAcrossPreviewCopySaveApprovalAndPersistence(t *testing.T) {
	m := reviewBriefAt64(t)
	if m.brief == nil {
		t.Fatal("missing brief")
	}
	// Seed control characters and secrets in every brief field category.
	m.brief.Title = "Title\twith\x1b[31m secret API_KEY=supersecretvalue"
	m.brief.Objective = "Objective with\ttab\r\nand\nAPI_KEY=supersecretvalue"
	m.brief.Risks = []string{"Risk with password: hunter2 and \x1b[2Jclear"}
	m.brief.FinalReport = []string{"Report token: abcdefghijklmnop"}
	m.syncBriefPrompt()
	expected := redact.Clean(m.brief.Render())
	if m.executionPrompt() != expected || m.prompt != expected {
		t.Fatalf("execution prompt not canonical:\ngot=%q\nwant=%q", m.executionPrompt(), expected)
	}
	if strings.Contains(expected, "supersecretvalue") || strings.Contains(expected, "hunter2") {
		t.Fatalf("secret survived canonical prompt: %q", expected)
	}

	// Copy from the exact prompt screen uses the canonical bytes.
	bin := t.TempDir()
	capture := filepath.Join(bin, "clipboard.txt")
	script := "#!/bin/sh\ncat > \"$CLIP_CAPTURE\"\n"
	// Provide deterministic stubs for every backend CopyToClipboard can select
	// (pbcopy on macOS, wl-copy/xclip/xsel on Linux) so headless CI never
	// depends on a desktop clipboard or preinstalled utilities.
	for _, tool := range []string{"pbcopy", "wl-copy", "xclip", "xsel"} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLIP_CAPTURE", capture)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	pump(m, clickButton(t, m, "[More]"))
	pump(m, clickButton(t, m, "[Exact prompt]"))
	if m.Mode() != ModeExactPrompt {
		t.Fatalf("exact mode=%s", m.Mode())
	}
	exact := plainView(m)
	if !strings.Contains(exact, event.Hash(expected)) || !strings.Contains(exact, "source: brief") {
		t.Fatalf("exact preview missing canonical hash/source:\n%s", exact)
	}
	if strings.Contains(exact, "supersecretvalue") || !strings.Contains(exact, "[REDACTED]") {
		t.Fatalf("exact preview did not show redacted canonical bytes:\n%s", exact)
	}
	pump(m, clickButton(t, m, "[Copy]"))
	if m.errMsg != "" {
		t.Fatalf("copy exact prompt failed: %s", m.errMsg)
	}
	clipped, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("read clipboard capture after copy (status=%q): %v", m.status, err)
	}
	if string(clipped) != expected {
		t.Fatalf("clipboard bytes differ:\nclip=%q\nwant=%q", clipped, expected)
	}
	pump(m, clickButton(t, m, "[Back]"))

	// Save brief writes the same exact bytes.
	pump(m, clickButton(t, m, "[Save]"))
	if m.run == nil {
		t.Fatal("missing placeholder run")
	}
	path := filepath.Join(m.opt.Paths.DataDir, "briefs", m.run.ID+".md")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved brief: %v (status=%q)", err, m.status)
	}
	if string(saved) != expected {
		t.Fatalf("saved brief bytes differ:\nsaved=%q\nwant=%q", saved, expected)
	}

	// Approval displays the same prompt and binds the same bytes.
	pump(m, clickButton(t, m, "[Review]"))
	if m.Mode() != ModeApproval {
		t.Fatalf("approval mode=%s err=%q", m.Mode(), m.errMsg)
	}
	if m.prompt != expected {
		t.Fatalf("approval prompt differs from canonical bytes:\ngot=%q\nwant=%q", m.prompt, expected)
	}
	// Metadata occupies the first screen; scrolling reaches the same prompt.
	sendAndPump(m, "pgdown")
	approvalView := plainView(m)
	if !strings.Contains(approvalView, "API_KEY=[REDACTED]") {
		t.Fatalf("approval preview missing redacted content:\n%s", approvalView)
	}
	runCmd := clickButton(t, m, "[Approve & run]")
	pump(m, runCmd)
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted {
		t.Fatalf("run incomplete: %+v", run)
	}
	if run.Prompt != expected || run.PromptHash != event.Hash(expected) {
		t.Fatalf("run prompt/hash differs:\nrun prompt=%q\nwant=%q\nhash=%q", run.Prompt, expected, run.PromptHash)
	}
	loaded, err := m.svc.Store.LoadRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Prompt != expected || loaded.PromptHash != event.Hash(expected) {
		t.Fatalf("persisted prompt/hash differs:\nloaded=%q\nwant=%q\nhash=%q", loaded.Prompt, expected, loaded.PromptHash)
	}
	if loaded.Brief == nil || strings.Contains(strings.Join(loaded.Brief.Risks, " "), "hunter2") ||
		strings.Contains(strings.Join(loaded.Brief.FinalReport, " "), "abcdefghijklmnop") {
		t.Fatalf("persisted brief Risks/FinalReport not redacted: %+v", loaded.Brief)
	}
}

func TestReviewClickGuardsDoubleClickReleaseResizeAndBack(t *testing.T) {
	m := reviewBriefAt64(t)
	view := plainView(m)
	var reviewX, reviewY int
	for y, line := range strings.Split(view, "\n") {
		if x := strings.Index(line, "[Review]"); x >= 0 {
			reviewX, reviewY = strWidth(line[:x]), y
			break
		}
	}
	// Releases and motion never activate actions.
	beforeMode := m.Mode()
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: reviewX, Y: reviewY})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: reviewX, Y: reviewY})
	if m.Mode() != beforeMode {
		t.Fatalf("release/motion changed mode to %s", m.Mode())
	}
	// A double press on Review must not approve/execute; the second press hits
	// Back on the approval screen at the same coordinates and is ignored.
	clickAt(t, m, reviewX, reviewY)
	if m.Mode() != ModeApproval {
		t.Fatalf("first Review press mode=%s", m.Mode())
	}
	clickAt(t, m, reviewX, reviewY)
	if m.Mode() != ModeApproval || m.running {
		t.Fatalf("double press Review navigated/executed: mode=%s running=%v", m.Mode(), m.running)
	}
	// Resize clears transient click state, so the next deliberate Back click is
	// accepted even at the same cell quickly after the previous press.
	_, _ = m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
	_ = plainView(m) // the next frame redraws hit zones after resize
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 0, Y: 1})
	if m.Mode() != ModeBrief {
		t.Fatalf("Back after resize ignored: mode=%s", m.Mode())
	}
	// Double-clicking Approve & run starts exactly one demo run.
	pump(m, clickButton(t, m, "[Review]"))
	approveView := plainView(m)
	var ax, ay int
	for y, line := range strings.Split(approveView, "\n") {
		if x := strings.Index(line, "[Approve & run]"); x >= 0 {
			ax, ay = strWidth(line[:x]), y
			break
		}
	}
	cmd := clickAt(t, m, ax, ay)
	clickAt(t, m, ax, ay)
	pump(m, cmd)
	if m.Run() == nil || m.Run().Status != state.StatusCompleted {
		t.Fatalf("double-click approve run incomplete: %+v", m.Run())
	}
	runs, err := m.svc.Store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, r := range runs {
		if r.Task == m.task && r.Status != state.StatusCancelled {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("double-click approve created %d runs: %+v", count, runs)
	}
}

func TestReviewHandsFreeRequiresTrustedWorkspaceAndVisibleConsent(t *testing.T) {
	m, _ := newTestModel(t, true)
	m.svc.Trusted = false
	pump(m, m.Init())
	slash(m, "/hands-free")
	send(m, "Add a safe divide helper to the calculator")
	sendAndPump(m, "enter")
	if m.Mode() != ModeApproval {
		t.Fatalf("untrusted hands-free mode=%s running=%v err=%q view:\n%s", m.Mode(), m.running, m.errMsg, plainView(m))
	}
	if m.running {
		t.Fatal("untrusted hands-free launched without trust")
	}
	blocked := plainView(m)
	for _, want := range []string{"workspace untrusted", "Setup mode", "Hands-free", "Permissions", "standard", "auto-rejects"} {
		if !strings.Contains(blocked, want) {
			t.Fatalf("blocked hands-free approval missing %q:\n%s", want, blocked)
		}
	}
	if !strings.Contains(m.status, "trusted workspace") {
		t.Fatalf("blocked hands-free status missing trust guidance: %q", m.status)
	}
	// Trust is reachable directly from approval and visibly changes consent.
	sendAndPump(m, "t")
	if m.Mode() != ModeTrust {
		t.Fatalf("trust action mode=%s", m.Mode())
	}
	sendAndPump(m, "y")
	if m.Mode() != ModeApproval || !m.svc.Trusted {
		t.Fatalf("after trust mode=%s trusted=%v err=%q", m.Mode(), m.svc.Trusted, m.errMsg)
	}
	trusted := plainView(m)
	if !strings.Contains(trusted, "workspace trusted") || !strings.Contains(trusted, "Changed since last review") {
		t.Fatalf("trusted approval missing trust/reconfirm state:\n%s", trusted)
	}
	if err := m.applyGlobalSetting("permissions", settings.PermissionsAuto); err != nil {
		t.Fatal(err)
	}
	autoView := plainView(m)
	if !strings.Contains(autoView, "--auto") || !strings.Contains(autoView, "auto · --auto") {
		t.Fatalf("approval does not expose supported --auto permissions:\n%s", autoView)
	}
	// Manual reconfirmation still runs once with hands-free provenance.
	sendAndPump(m, "enter")
	if m.Mode() != ModeRunning {
		t.Fatalf("reconfirmed run mode=%s err=%q", m.Mode(), m.errMsg)
	}
	run := m.Run()
	if run == nil || run.Status != state.StatusCompleted || !run.HandsFree {
		t.Fatalf("reconfirmed run missing provenance: %+v", run)
	}
}
