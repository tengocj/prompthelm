package tui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func keyRunes(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func keyPaste(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true}
}

func keyOf(t tea.KeyType) tea.KeyMsg {
	return tea.KeyMsg{Type: t}
}

// assertViewInvariants checks the contract shared by View, Height, and Lines:
// View has exactly Height() lines, Height() stays within 1..MaxLines, and no
// rendered line (styled or plain) exceeds the configured width.
func assertViewInvariants(t *testing.T, c *Composer, st Styles, label string) string {
	t.Helper()

	view := c.View(st)
	width := c.effWidth()
	maxLines := c.effMaxLines()

	h := c.Height()
	if h < 1 || h > maxLines {
		t.Errorf("%s: Height() = %d, want between 1 and %d", label, h, maxLines)
	}
	lines := strings.Split(view, "\n")
	if len(lines) != h {
		t.Errorf("%s: View returned %d lines, Height() = %d; view=%q", label, len(lines), h, view)
	}
	for i, ln := range lines {
		if w := lipgloss.Width(ln); w > width {
			t.Errorf("%s: View line %d width %d exceeds width %d: %q", label, i, w, width, ln)
		}
	}
	for i, ln := range c.Lines() {
		if w := lipgloss.Width(ln); w > width {
			t.Errorf("%s: Lines()[%d] width %d exceeds width %d: %q", label, i, w, width, ln)
		}
	}
	return view
}

func TestComposerDefaultsAndPlaceholder(t *testing.T) {
	useANSI256(t)
	st := NewStyles("harbor")

	c := NewComposer("Ask PromptHelm…")
	if c.Focused() {
		t.Error("new composer should be unfocused")
	}
	if c.Value() != "" {
		t.Errorf("new composer Value() = %q, want empty", c.Value())
	}
	if c.Height() != 1 {
		t.Errorf("empty composer Height() = %d, want 1", c.Height())
	}
	if got := c.Lines(); len(got) != 1 || got[0] != "" {
		t.Errorf("empty composer Lines() = %#v, want [\"\"]", got)
	}
	if c.effWidth() != defaultComposerWidth || c.effMaxLines() != defaultComposerMaxLines {
		t.Errorf("defaults = width %d, maxLines %d; want %d, %d",
			c.effWidth(), c.effMaxLines(), defaultComposerWidth, defaultComposerMaxLines)
	}

	// Unfocused empty: muted placeholder, no cursor.
	view := assertViewInvariants(t, &c, st, "empty unfocused")
	if got := stripSGR(view); got != "Ask PromptHelm…" {
		t.Errorf("unfocused placeholder plain text = %q", got)
	}
	if hasSGRCode(view, 7) {
		t.Errorf("unfocused composer should not draw a cursor: %q", view)
	}
	if !strings.Contains(view, "38;5;") {
		t.Errorf("placeholder should be rendered in a muted ANSI 256 color: %q", view)
	}

	// Focused empty: reverse block cursor before the muted placeholder.
	c.Focus(true)
	if !c.Focused() {
		t.Error("Focus(true) did not mark composer focused")
	}
	view = assertViewInvariants(t, &c, st, "empty focused")
	if got := stripSGR(view); got != " Ask PromptHelm…" {
		t.Errorf("focused placeholder plain text = %q, want cursor cell + placeholder", got)
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("focused empty composer should draw a reverse block cursor: %q", view)
	}
	if !strings.Contains(view, "38;5;") {
		t.Errorf("focused placeholder should keep its muted color: %q", view)
	}

	c.Focus(false)
	if c.Focused() {
		t.Error("Focus(false) did not clear focus")
	}
	if hasSGRCode(c.View(st), 7) {
		t.Error("blurred composer should stop drawing the cursor")
	}

	// Empty placeholder + focused still shows a visible cursor cell.
	noPH := NewComposer("")
	noPH.Focus(true)
	noPH.SetWidth(4)
	view = assertViewInvariants(t, &noPH, NewStyles("mono"), "empty no-placeholder focused")
	if got := stripSGR(view); got != " " {
		t.Errorf("empty focused composer with no placeholder = %q, want single cursor cell", got)
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("empty focused composer with no placeholder missing reverse cursor: %q", view)
	}
}

func TestComposerPlaceholderTruncationAndTinyWidths(t *testing.T) {
	useANSI256(t)
	st := NewStyles("mono")

	placeholders := []string{"Ask PromptHelm…", "世界你好", "e\u0301e\u0301", "", "a\tb", "line1\nline2"}
	for _, ph := range placeholders {
		for width := 1; width <= 8; width++ {
			for _, focused := range []bool{false, true} {
				c := NewComposer(ph)
				c.SetWidth(width)
				c.Focus(focused)
				label := fmt.Sprintf("placeholder=%q width=%d focused=%v", ph, width, focused)
				view := assertViewInvariants(t, &c, st, label)
				plain := stripSGR(view)
				if strings.ContainsAny(plain, "\r\t\n") {
					t.Errorf("%s: placeholder leaked control characters: %q", label, plain)
				}
				if focused {
					if !hasSGRCode(view, 7) {
						t.Errorf("%s: focused empty composer missing reverse cursor: %q", label, view)
					}
				} else if hasSGRCode(view, 7) {
					t.Errorf("%s: unfocused empty composer should not draw cursor: %q", label, view)
				}
			}
		}
	}

	// Sanity-check truncation of a wide-rune placeholder at very small widths.
	c := NewComposer("世界")
	c.SetWidth(1)
	if got := stripSGR(c.View(st)); got != "…" {
		t.Errorf("width 1 wide placeholder = %q, want %q", got, "…")
	}
	c.SetWidth(2)
	if got := stripSGR(c.View(st)); got != "世" {
		t.Errorf("width 2 wide placeholder = %q, want %q", got, "世")
	}
	c.Focus(true)
	c.SetWidth(2)
	if got := stripSGR(c.View(st)); got != " …" {
		t.Errorf("focused width 2 wide placeholder = %q, want cursor cell + ellipsis", got)
	}
}

func TestComposerTypingEnterAndNewlineVariants(t *testing.T) {
	c := NewComposer("")
	c.Focus(true)

	// Space arrives as KeySpace in Bubble Tea (with or without Runes).
	c.HandleKey(tea.KeyMsg{Type: tea.KeySpace})
	c.HandleKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	c.HandleKey(keyRunes("hi"))
	if got := c.Value(); got != "  hi" {
		t.Fatalf("after typing spaces and text Value() = %q, want %q", got, "  hi")
	}
	if c.cursor != 4 {
		t.Fatalf("cursor = %d, want 4", c.cursor)
	}

	// Enter submits without mutating the buffer.
	if submitted := c.HandleKey(keyOf(tea.KeyEnter)); !submitted {
		t.Error("Enter should report submitted=true")
	}
	if got := c.Value(); got != "  hi" {
		t.Errorf("Enter mutated the buffer: %q", got)
	}

	// ctrl+j inserts a newline and does not submit.
	if submitted := c.HandleKey(keyOf(tea.KeyCtrlJ)); submitted {
		t.Error("ctrl+j should insert a newline, not submit")
	}
	if got := c.Value(); got != "  hi\n" {
		t.Errorf("after ctrl+j Value() = %q", got)
	}

	c.HandleKey(keyRunes("next"))
	if got := c.Value(); got != "  hi\nnext" {
		t.Errorf("after typing next Value() = %q", got)
	}

	// alt+enter inserts a newline.
	if submitted := c.HandleKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true}); submitted {
		t.Error("alt+enter should insert a newline, not submit")
	}
	if got := c.Value(); got != "  hi\nnext\n" {
		t.Errorf("after alt+enter Value() = %q", got)
	}

	// A KeyEnter delivered with Paste set also inserts rather than submitting.
	if submitted := c.HandleKey(tea.KeyMsg{Type: tea.KeyEnter, Paste: true}); submitted {
		t.Error("pasted KeyEnter should insert a newline, not submit")
	}
	if got := c.Value(); got != "  hi\nnext\n\n" {
		t.Errorf("after pasted KeyEnter Value() = %q", got)
	}

	// Submitting an empty buffer is reported so the caller can decide.
	empty := NewComposer("Ask…")
	if !empty.HandleKey(keyOf(tea.KeyEnter)) {
		t.Error("Enter on empty composer should still report submitted=true")
	}
	if empty.Value() != "" {
		t.Errorf("Enter on empty composer changed Value() to %q", empty.Value())
	}
}

func TestComposerBracketPasteNeverSubmits(t *testing.T) {
	c := NewComposer("")
	c.Focus(true)
	c.SetWidth(40)

	// Bracketed paste with CRLF, LF, and spaces arrives as KeyRunes+Paste.
	if submitted := c.HandleKey(keyPaste("line one\r\nline two\nline three")); submitted {
		t.Fatal("multiline paste should not submit")
	}
	want := "line one\nline two\nline three"
	if got := c.Value(); got != want {
		t.Fatalf("pasted Value() = %q, want %q", got, want)
	}
	if c.cursor != len([]rune(want)) {
		t.Errorf("cursor after paste = %d, want %d", c.cursor, len([]rune(want)))
	}
	if c.Height() != 3 {
		t.Errorf("Height() after 3-line paste = %d, want 3", c.Height())
	}
	if got := c.Lines(); !reflect.DeepEqual(got, []string{"line one", "line two", "line three"}) {
		t.Errorf("Lines() after paste = %#v", got)
	}

	// A pasted trailing newline is preserved and creates an empty cursor row.
	c.Reset()
	if submitted := c.HandleKey(keyPaste("a\n")); submitted {
		t.Fatal("paste with trailing newline should not submit")
	}
	if got := c.Value(); got != "a\n" {
		t.Errorf("Value() = %q, want %q", got, "a\n")
	}
	if c.Height() != 2 {
		t.Errorf("Height() with trailing newline = %d, want 2", c.Height())
	}
	if got := c.Lines(); !reflect.DeepEqual(got, []string{"a", ""}) {
		t.Errorf("Lines() with trailing newline = %#v, want [\"a\" \"\"]", got)
	}
	if !c.HandleKey(keyOf(tea.KeyEnter)) {
		t.Error("explicit Enter after paste should submit")
	}

	// Paste containing text that looks like a key name still inserts literally.
	c.Reset()
	if submitted := c.HandleKey(keyPaste("enter\nctrl+j")); submitted {
		t.Fatal("paste containing key names should not submit")
	}
	if got := c.Value(); got != "enter\nctrl+j" {
		t.Errorf("Value() = %q, want %q", got, "enter\nctrl+j")
	}
}

func TestComposerPasteAtCursor(t *testing.T) {
	c := NewComposer("")
	c.Focus(true)
	c.SetValue("ab")
	c.HandleKey(keyOf(tea.KeyHome))
	if c.cursor != 0 {
		t.Fatalf("cursor after Home = %d, want 0", c.cursor)
	}

	if submitted := c.HandleKey(keyPaste("X\r\nY")); submitted {
		t.Fatal("paste at cursor should not submit")
	}
	if got := c.Value(); got != "X\nYab" {
		t.Fatalf("Value() = %q, want %q", got, "X\nYab")
	}
	if c.cursor != 3 {
		t.Fatalf("cursor after paste = %d, want 3", c.cursor)
	}

	// ctrl+e goes to the end of the logical line, not the previous line.
	c.HandleKey(keyOf(tea.KeyCtrlE))
	if c.cursor != 5 {
		t.Errorf("cursor after ctrl+e = %d, want 5", c.cursor)
	}
	c.Insert("Z")
	if got := c.Value(); got != "X\nYabZ" {
		t.Errorf("Value() = %q, want %q", got, "X\nYabZ")
	}
}

func TestComposerEditingKeys(t *testing.T) {
	c := NewComposer("")

	// ctrl+w deletes the previous word, including whitespace and newlines.
	c.SetValue("hello world")
	c.HandleKey(keyOf(tea.KeyCtrlW))
	if got := c.Value(); got != "hello " {
		t.Errorf("ctrl+w #1 Value() = %q, want %q", got, "hello ")
	}
	c.HandleKey(keyOf(tea.KeyCtrlW))
	if got := c.Value(); got != "" {
		t.Errorf("ctrl+w #2 Value() = %q, want empty", got)
	}
	c.HandleKey(keyOf(tea.KeyCtrlW)) // empty buffer must not panic
	if got := c.Value(); got != "" {
		t.Errorf("ctrl+w on empty Value() = %q", got)
	}

	c.SetValue("one\ntwo three")
	c.HandleKey(keyOf(tea.KeyCtrlW))
	if got := c.Value(); got != "one\ntwo " {
		t.Errorf("ctrl+w across line Value() = %q, want %q", got, "one\ntwo ")
	}
	c.HandleKey(keyOf(tea.KeyCtrlW))
	if got := c.Value(); got != "one\n" {
		t.Errorf("ctrl+w eating second word Value() = %q, want %q", got, "one\n")
	}
	c.HandleKey(keyOf(tea.KeyCtrlW))
	if got := c.Value(); got != "" {
		t.Errorf("ctrl+w across newline Value() = %q, want empty", got)
	}

	// Backspace and ctrl+h delete before the cursor; delete removes after it.
	c.SetValue("abc")
	c.HandleKey(keyOf(tea.KeyBackspace))
	if got := c.Value(); got != "ab" {
		t.Errorf("backspace Value() = %q, want %q", got, "ab")
	}
	c.HandleKey(keyOf(tea.KeyCtrlH))
	if got := c.Value(); got != "a" {
		t.Errorf("ctrl+h Value() = %q, want %q", got, "a")
	}
	c.HandleKey(keyOf(tea.KeyBackspace))
	c.HandleKey(keyOf(tea.KeyBackspace)) // at start, no-op
	if got := c.Value(); got != "" {
		t.Errorf("backspace to empty Value() = %q", got)
	}

	c.SetValue("abc")
	c.HandleKey(keyOf(tea.KeyHome))
	c.HandleKey(keyOf(tea.KeyDelete))
	if got := c.Value(); got != "bc" {
		t.Errorf("delete at start Value() = %q, want %q", got, "bc")
	}
	c.HandleKey(keyOf(tea.KeyDelete))
	if got := c.Value(); got != "c" {
		t.Errorf("second delete Value() = %q, want %q", got, "c")
	}
	c.HandleKey(keyOf(tea.KeyDelete))
	c.HandleKey(keyOf(tea.KeyDelete)) // at end, no-op
	if got := c.Value(); got != "" {
		t.Errorf("delete to empty Value() = %q", got)
	}

	// Left/right clamp at buffer boundaries.
	c.SetValue("ab")
	c.HandleKey(keyOf(tea.KeyLeft))
	c.HandleKey(keyOf(tea.KeyLeft))
	c.HandleKey(keyOf(tea.KeyLeft))
	c.Insert("X")
	if got := c.Value(); got != "Xab" {
		t.Errorf("left clamp Value() = %q, want %q", got, "Xab")
	}
	c.HandleKey(keyOf(tea.KeyEnd))
	c.HandleKey(keyOf(tea.KeyRight))
	c.HandleKey(keyOf(tea.KeyRight))
	c.Insert("Y")
	if got := c.Value(); got != "XabY" {
		t.Errorf("right clamp Value() = %q, want %q", got, "XabY")
	}

	// ctrl+u clears the whole buffer regardless of cursor position.
	c.SetValue("line1\nline2")
	c.HandleKey(keyOf(tea.KeyLeft))
	if submitted := c.HandleKey(keyOf(tea.KeyCtrlU)); submitted {
		t.Error("ctrl+u should not submit")
	}
	if got := c.Value(); got != "" || c.cursor != 0 {
		t.Errorf("after ctrl+u Value() = %q cursor = %d", got, c.cursor)
	}
	if c.Height() != 1 {
		t.Errorf("Height() after ctrl+u = %d, want 1", c.Height())
	}

	// Up/down are intentionally inert (no history yet) and do not move the cursor.
	c.SetValue("ab")
	c.HandleKey(keyOf(tea.KeyLeft)) // between a and b
	c.HandleKey(keyOf(tea.KeyUp))
	c.HandleKey(keyOf(tea.KeyDown))
	c.Insert("X")
	if got := c.Value(); got != "aXb" {
		t.Errorf("up/down should not move cursor; Value() = %q, want %q", got, "aXb")
	}

	// Unrelated keys are ignored and never submit.
	c.SetValue("abc")
	for _, kt := range []tea.KeyType{tea.KeyTab, tea.KeyEsc, tea.KeyCtrlC, tea.KeyPgUp, tea.KeyPgDown, tea.KeyShiftTab} {
		if c.HandleKey(keyOf(kt)) {
			t.Errorf("key %v should not submit", kt)
		}
	}
	if got := c.Value(); got != "abc" {
		t.Errorf("unrelated keys changed Value() to %q", got)
	}
}

func TestComposerHomeEndAndCtrlAE(t *testing.T) {
	c := NewComposer("")
	c.SetValue("ab\ncd")
	if c.cursor != 5 {
		t.Fatalf("SetValue cursor = %d, want 5", c.cursor)
	}

	// Home moves to the start of the current logical line, not the buffer.
	c.HandleKey(keyOf(tea.KeyHome))
	if c.cursor != 3 {
		t.Fatalf("Home cursor = %d, want 3", c.cursor)
	}
	c.Insert("X") // "ab\nXcd"
	if got := c.Value(); got != "ab\nXcd" {
		t.Fatalf("Value() after insert at line start = %q", got)
	}

	c.HandleKey(keyOf(tea.KeyCtrlE))
	if c.cursor != 6 {
		t.Fatalf("ctrl+e cursor = %d, want 6", c.cursor)
	}
	c.Insert("Y") // "ab\nXcdY"
	if got := c.Value(); got != "ab\nXcdY" {
		t.Fatalf("Value() after ctrl+e insert = %q", got)
	}

	c.HandleKey(keyOf(tea.KeyCtrlA))
	if c.cursor != 3 {
		t.Fatalf("ctrl+a cursor = %d, want 3", c.cursor)
	}
	c.Insert("Z") // "ab\nZXcdY"
	if got := c.Value(); got != "ab\nZXcdY" {
		t.Fatalf("Value() after ctrl+a insert = %q", got)
	}

	c.HandleKey(keyOf(tea.KeyEnd))
	if c.cursor != len([]rune(c.Value())) {
		t.Errorf("End cursor = %d, want %d", c.cursor, len([]rune(c.Value())))
	}
	c.HandleKey(keyOf(tea.KeyHome))
	c.HandleKey(keyOf(tea.KeyHome)) // idempotent at line start
	if c.cursor != 3 {
		t.Errorf("repeated Home cursor = %d, want 3", c.cursor)
	}

	c.SetValue("")
	c.HandleKey(keyOf(tea.KeyHome))
	c.HandleKey(keyOf(tea.KeyEnd))
	c.HandleKey(keyOf(tea.KeyCtrlA))
	c.HandleKey(keyOf(tea.KeyCtrlE))
	if c.cursor != 0 || c.Value() != "" {
		t.Errorf("Home/End on empty buffer changed state: cursor=%d value=%q", c.cursor, c.Value())
	}
}

func TestComposerUnicodeEditing(t *testing.T) {
	useANSI256(t)
	st := NewStyles("harbor")
	c := NewComposer("")
	c.Focus(true)

	// Backspace removes the combining mark, then the base rune, then wide runes.
	c.Insert("héllo 世界 e\u0301")
	if got := c.Value(); got != "héllo 世界 e\u0301" {
		t.Fatalf("Value() = %q", got)
	}
	c.HandleKey(keyOf(tea.KeyBackspace))
	if got := c.Value(); got != "héllo 世界 e" {
		t.Errorf("backspace over combining mark Value() = %q", got)
	}
	c.HandleKey(keyOf(tea.KeyCtrlH))
	if got := c.Value(); got != "héllo 世界 " {
		t.Errorf("ctrl+h Value() = %q", got)
	}
	c.HandleKey(keyOf(tea.KeyBackspace))
	c.HandleKey(keyOf(tea.KeyBackspace))
	if got := c.Value(); got != "héllo 世" {
		t.Errorf("backspace over wide rune Value() = %q", got)
	}

	// Left/right move by rune across a wide character, and delete removes it whole.
	c.SetValue("a世b") // runes: a(0) 世(1) b(2), cursor 3
	c.HandleKey(keyOf(tea.KeyLeft))
	c.HandleKey(keyOf(tea.KeyLeft))
	if c.cursor != 1 {
		t.Fatalf("cursor after two Lefts = %d, want 1", c.cursor)
	}
	c.Insert("X")
	if got := c.Value(); got != "aX世b" {
		t.Fatalf("insert before wide rune Value() = %q", got)
	}
	c.HandleKey(keyOf(tea.KeyDelete)) // removes 世 at cursor index 2
	if got := c.Value(); got != "aXb" {
		t.Errorf("delete wide rune Value() = %q", got)
	}

	// Cursor between a base rune and its combining mark still renders visibly.
	c.SetValue("e\u0301x")
	c.HandleKey(keyOf(tea.KeyHome))
	c.cursor = 1 // white-box: between 'e' and combining acute
	c.SetWidth(8)
	view := assertViewInvariants(t, &c, st, "combining-mark cursor")
	if got := stripSGR(view); got != "e\u0301x" {
		t.Errorf("combining cursor plain view = %q, want %q", got, "e\u0301x")
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("cursor inside combining cluster should still render reverse video: %q", view)
	}

	// A lone leading combining mark gets a visible reverse cell at tiny widths.
	c.SetValue("\u0301abc")
	c.HandleKey(keyOf(tea.KeyHome))
	for width := 1; width <= 5; width++ {
		c.SetWidth(width)
		view = assertViewInvariants(t, &c, st, fmt.Sprintf("leading combining mark width=%d", width))
		if !hasSGRCode(view, 7) {
			t.Errorf("leading combining mark cursor missing reverse video at width %d: %q", width, view)
		}
	}

	// Emoji modifiers, ZWJ sequences, and flags stay within narrow widths.
	for _, val := range []string{"👍🏽 ok", "👩‍👩‍👧", "🇩🇪 flag", "e\u0301\u0302"} {
		c.SetValue(val)
		for width := 1; width <= 6; width++ {
			c.SetWidth(width)
			assertViewInvariants(t, &c, st, fmt.Sprintf("value=%q width=%d", val, width))
		}
	}
}

func TestComposerWrappingAndNewlines(t *testing.T) {
	useANSI256(t)
	st := NewStyles("mono")
	c := NewComposer("")
	c.SetWidth(5)
	c.SetMaxLines(5)
	c.SetValue("abcdefgh") // wraps to "abcde" + "fgh"; cursor ends after "fgh"

	if got := c.Lines(); !reflect.DeepEqual(got, []string{"abcde", "fgh"}) {
		t.Fatalf("Lines() = %#v, want [\"abcde\" \"fgh\"]", got)
	}
	if c.Height() != 2 {
		t.Fatalf("Height() = %d, want 2", c.Height())
	}

	c.Focus(true)
	view := assertViewInvariants(t, &c, st, "wrapped focused")
	if got := strings.Split(stripSGR(view), "\n"); !reflect.DeepEqual(got, []string{"abcde", "fgh "}) {
		t.Errorf("focused wrapped view = %#v, want cursor cell after fgh", got)
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("wrapped focused view missing reverse cursor: %q", view)
	}

	c.Focus(false)
	view = assertViewInvariants(t, &c, st, "wrapped unfocused")
	if got := strings.Split(stripSGR(view), "\n"); !reflect.DeepEqual(got, []string{"abcde", "fgh"}) {
		t.Errorf("unfocused wrapped view = %#v", got)
	}
	if hasSGRCode(view, 7) {
		t.Errorf("unfocused wrapped view should not draw cursor: %q", view)
	}

	// Explicit newlines create rows; blank lines are preserved.
	c.SetValue("ab\n\ncd")
	if got := c.Lines(); !reflect.DeepEqual(got, []string{"ab", "", "cd"}) {
		t.Fatalf("Lines() with blank line = %#v", got)
	}
	if c.Height() != 3 {
		t.Fatalf("Height() with blank line = %d, want 3", c.Height())
	}
	view = assertViewInvariants(t, &c, st, "explicit newlines")
	if got := strings.Split(stripSGR(view), "\n"); !reflect.DeepEqual(got, []string{"ab", "", "cd"}) {
		t.Errorf("explicit newline view = %#v", got)
	}

	// Cursor across a soft-wrap boundary: it appears on the next row's first rune.
	c.SetValue("abcdef") // rows "abcde" + "f"
	c.Focus(true)
	c.HandleKey(keyOf(tea.KeyLeft)) // cursor 5, start of "f" on row 1
	view = assertViewInvariants(t, &c, st, "cursor at soft-wrap start")
	if got := strings.Split(stripSGR(view), "\n"); !reflect.DeepEqual(got, []string{"abcde", "f"}) {
		t.Errorf("soft-wrap cursor view = %#v", got)
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("soft-wrap cursor missing reverse video: %q", view)
	}
	c.HandleKey(keyOf(tea.KeyLeft)) // cursor 4, on "e" at end of row 0
	view = assertViewInvariants(t, &c, st, "cursor at soft-wrap end")
	if got := strings.Split(stripSGR(view), "\n"); !reflect.DeepEqual(got, []string{"abcde", "f"}) {
		t.Errorf("soft-wrap end cursor view = %#v", got)
	}
	c.Insert("Z") // "abcdZef" wraps to "abcdZ" + "ef"
	if got := c.Value(); got != "abcdZef" {
		t.Fatalf("Value() after insert at wrap boundary = %q", got)
	}
	if got := c.Lines(); !reflect.DeepEqual(got, []string{"abcdZ", "ef"}) {
		t.Errorf("Lines() after insert at wrap boundary = %#v", got)
	}
}

func TestComposerHeightCapAndTail(t *testing.T) {
	useANSI256(t)
	st := NewStyles("mono")

	c := NewComposer("")
	c.SetWidth(20)
	c.SetMaxLines(3)
	c.SetValue("l1\nl2\nl3\nl4\nl5")
	c.Focus(true)
	if c.Height() != 3 {
		t.Fatalf("Height() = %d, want 3", c.Height())
	}
	if got := c.Lines(); len(got) != 5 {
		t.Errorf("Lines() should expose all 5 content rows, got %d: %#v", len(got), got)
	}

	view := assertViewInvariants(t, &c, st, "tail at end")
	plain := strings.Split(stripSGR(view), "\n")
	wantTail := []string{"↑ l3", "  l4", "  l5 "}
	if !reflect.DeepEqual(plain, wantTail) {
		t.Fatalf("tail view = %#v, want %#v", plain, wantTail)
	}
	if strings.Contains(strings.Join(plain, "\n"), "l1") || strings.Contains(strings.Join(plain, "\n"), "l2") {
		t.Errorf("tail view leaked hidden lines: %#v", plain)
	}

	// Moving the cursor up into hidden lines scrolls the window and flips the
	// gutter to a trailing "↓" hint.
	for i := 0; i < 12; i++ {
		c.HandleKey(keyOf(tea.KeyLeft))
	}
	if c.cursor != 2 {
		t.Fatalf("cursor after 12 Lefts = %d, want 2 (newline after l1)", c.cursor)
	}
	view = assertViewInvariants(t, &c, st, "scrolled to top")
	plain = strings.Split(stripSGR(view), "\n")
	wantTop := []string{"  l1 ", "  l2", "↓ l3"}
	if !reflect.DeepEqual(plain, wantTop) {
		t.Fatalf("scrolled view = %#v, want %#v", plain, wantTop)
	}

	// With MaxLines=1 and hidden content on both sides, a single "↕" gutter
	// marks that rows exist above and below.
	c.SetMaxLines(1)
	c.SetValue("l1\nl2\nl3\nl4\nl5")
	for i := 0; i < 6; i++ {
		c.HandleKey(keyOf(tea.KeyLeft))
	}
	if c.cursor != 8 {
		t.Fatalf("cursor = %d, want 8 (newline after l3)", c.cursor)
	}
	if c.Height() != 1 {
		t.Fatalf("Height() with MaxLines=1 = %d, want 1", c.Height())
	}
	view = assertViewInvariants(t, &c, st, "single-row middle")
	plainOne := stripSGR(view)
	if !strings.HasPrefix(plainOne, "↕ ") || !strings.Contains(plainOne, "l3") {
		t.Errorf("single-row middle view = %q, want ↕ gutter showing l3", plainOne)
	}

	// On narrow widths the gutter is dropped, but the tail still tracks the cursor.
	narrow := NewComposer("")
	narrow.SetWidth(3)
	narrow.SetMaxLines(2)
	narrow.SetValue("abc\ndef\ngh")
	narrow.Focus(true)
	view = assertViewInvariants(t, &narrow, st, "narrow tail")
	plain = strings.Split(stripSGR(view), "\n")
	if !reflect.DeepEqual(plain, []string{"def", "gh "}) {
		t.Errorf("narrow tail view = %#v, want [\"def\" \"gh \"]", plain)
	}
	if strings.Contains(view, "↑") || strings.Contains(view, "↓") || strings.Contains(view, "↕") {
		t.Errorf("narrow width should not draw a gutter: %q", view)
	}
}

func TestComposerCursorRendering(t *testing.T) {
	useANSI256(t)
	st := NewStyles("harbor")

	c := NewComposer("")
	c.SetWidth(20)
	c.SetValue("abc")

	// Unfocused: text is styled but no reverse cursor is drawn.
	view := assertViewInvariants(t, &c, st, "unfocused")
	if got := stripSGR(view); got != "abc" {
		t.Errorf("unfocused plain view = %q, want %q", got, "abc")
	}
	if hasSGRCode(view, 7) {
		t.Errorf("unfocused view should not contain reverse video: %q", view)
	}
	if !strings.Contains(view, "38;5;") {
		t.Errorf("harbor text should use ANSI 256 color: %q", view)
	}

	// Focused at end: a reverse blank cell follows the text.
	c.Focus(true)
	view = assertViewInvariants(t, &c, st, "focused at end")
	if got := stripSGR(view); got != "abc " {
		t.Errorf("focused end plain view = %q, want %q", got, "abc ")
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("focused end view missing reverse cursor: %q", view)
	}

	// Focused on a rune: that rune is reverse-video and plain text is unchanged.
	c.HandleKey(keyOf(tea.KeyLeft)) // cursor before "c"
	view = assertViewInvariants(t, &c, st, "focused on rune c")
	if got := stripSGR(view); got != "abc" {
		t.Errorf("cursor-on-rune plain view = %q, want %q", got, "abc")
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("cursor-on-rune view missing reverse video: %q", view)
	}

	c.HandleKey(keyOf(tea.KeyHome)) // cursor before "a"
	view = assertViewInvariants(t, &c, st, "focused on rune a")
	if got := stripSGR(view); got != "abc" {
		t.Errorf("cursor-at-start plain view = %q, want %q", got, "abc")
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("cursor-at-start view missing reverse video: %q", view)
	}
}

func TestComposerThemesRenderConsistently(t *testing.T) {
	useANSI256(t)

	for _, theme := range ThemeNames() {
		st := NewStyles(theme)
		c := NewComposer("Ask PromptHelm…")
		c.SetWidth(16)
		c.SetMaxLines(3)
		c.Insert("first line\nsecond line is longer than sixteen columns\nthird\nfourth")
		c.Focus(true)

		view := assertViewInvariants(t, &c, st, "theme "+theme)
		if view == "" {
			t.Fatalf("%s: View returned empty string", theme)
		}
		if !hasSGRCode(view, 7) {
			t.Errorf("%s: focused composer should draw a reverse cursor: %q", theme, view)
		}
		if theme == "mono" {
			for _, code := range sgrCodesOf(view) {
				switch code {
				case 0, 1, 2, 4, 7:
				default:
					t.Errorf("mono composer emitted color SGR code %d: %q", code, view)
				}
			}
		} else {
			if !strings.Contains(view, "38;5;") {
				t.Errorf("%s: composer should use ANSI 256 color: %q", theme, view)
			}
			if strings.Contains(view, "48;5;") {
				t.Errorf("%s: composer should not use background fills: %q", theme, view)
			}
		}
	}
}

func TestComposerSanitization(t *testing.T) {
	c := NewComposer("Ask\tme\r\nnow\x1b[31m")
	if c.placeholder != "Ask  me now[31m" {
		t.Errorf("sanitized placeholder = %q, want %q", c.placeholder, "Ask  me now[31m")
	}

	c.SetValue("a\r\nb\tc\rd\x07e\x7ff")
	want := "a\nb  c\ndef"
	if got := c.Value(); got != want {
		t.Errorf("sanitized Value() = %q, want %q", got, want)
	}
	if strings.ContainsAny(c.Value(), "\r\t\x07\x7f\x1b") {
		t.Errorf("Value() leaked raw control characters: %q", c.Value())
	}
	if got := c.Lines(); !reflect.DeepEqual(got, []string{"a", "b  c", "def"}) {
		t.Errorf("Lines() = %#v", got)
	}
	for _, ln := range c.Lines() {
		if strings.ContainsAny(ln, "\r\t\x00\x07\x1b\x7f") {
			t.Errorf("Lines() leaked raw control characters: %q", ln)
		}
	}
}

func TestComposerWidthAndMaxLinesClamping(t *testing.T) {
	c := NewComposer("")

	c.SetWidth(0)
	if c.effWidth() != 1 {
		t.Errorf("SetWidth(0) effective width = %d, want 1", c.effWidth())
	}
	c.SetWidth(-4)
	if c.effWidth() != 1 {
		t.Errorf("SetWidth(-4) effective width = %d, want 1", c.effWidth())
	}
	c.SetWidth(7)
	if c.effWidth() != 7 {
		t.Errorf("SetWidth(7) effective width = %d, want 7", c.effWidth())
	}

	c.SetMaxLines(0)
	if c.effMaxLines() != 1 {
		t.Errorf("SetMaxLines(0) effective max = %d, want 1", c.effMaxLines())
	}
	c.SetMaxLines(-2)
	if c.effMaxLines() != 1 {
		t.Errorf("SetMaxLines(-2) effective max = %d, want 1", c.effMaxLines())
	}
	c.SetMaxLines(4)
	if c.effMaxLines() != 4 {
		t.Errorf("SetMaxLines(4) effective max = %d, want 4", c.effMaxLines())
	}
}

func TestComposerResetPreservesConfiguration(t *testing.T) {
	c := NewComposer("Ask PromptHelm…")
	c.SetWidth(12)
	c.SetMaxLines(2)
	c.Focus(true)
	c.Insert("line1\nline2\nline3")
	if c.Value() == "" {
		t.Fatal("setup failed: Value() is empty")
	}

	c.Reset()
	if got := c.Value(); got != "" {
		t.Errorf("after Reset Value() = %q, want empty", got)
	}
	if c.cursor != 0 {
		t.Errorf("after Reset cursor = %d, want 0", c.cursor)
	}
	if !c.Focused() {
		t.Error("Reset should preserve focus")
	}
	if c.effWidth() != 12 || c.effMaxLines() != 2 {
		t.Errorf("Reset changed config: width=%d maxLines=%d", c.effWidth(), c.effMaxLines())
	}
	if c.Height() != 1 {
		t.Errorf("after Reset Height() = %d, want 1", c.Height())
	}

	c.Insert("new")
	if got := c.Value(); got != "new" {
		t.Errorf("Insert after Reset Value() = %q, want %q", got, "new")
	}
}

func TestComposerZeroValueIsUsable(t *testing.T) {
	useANSI256(t)
	var c Composer

	if got := c.Value(); got != "" {
		t.Errorf("zero-value Value() = %q", got)
	}
	if got := c.Height(); got != 1 {
		t.Errorf("zero-value Height() = %d, want 1", got)
	}
	if got := c.Lines(); len(got) != 1 || got[0] != "" {
		t.Errorf("zero-value Lines() = %#v", got)
	}
	if c.Focused() {
		t.Error("zero-value composer should be unfocused")
	}

	c.HandleKey(keyOf(tea.KeySpace))
	c.HandleKey(keyRunes("hi"))
	if got := c.Value(); got != " hi" {
		t.Fatalf("zero-value typing Value() = %q, want %q", got, " hi")
	}
	c.Focus(true)
	st := NewStyles("harbor")
	view := assertViewInvariants(t, &c, st, "zero-value composer")
	if !hasSGRCode(view, 7) {
		t.Errorf("zero-value focused composer missing reverse cursor: %q", view)
	}
}

func TestComposerLinesReturnsCopy(t *testing.T) {
	c := NewComposer("")
	c.SetWidth(4)
	c.SetValue("abcdef")
	lines := c.Lines()
	if !reflect.DeepEqual(lines, []string{"abcd", "ef"}) {
		t.Fatalf("Lines() = %#v, want [\"abcd\" \"ef\"]", lines)
	}
	lines[0] = "mutated"
	if got := c.Lines()[0]; got != "abcd" {
		t.Errorf("mutating Lines() result changed composer state: %q", got)
	}
}

func TestComposerCursorPositionsAcrossTinyWidths(t *testing.T) {
	useANSI256(t)
	st := NewStyles("harbor")
	val := "a世e\u0301\n\nxy z"
	runeLen := len([]rune(val))

	c := NewComposer("")
	c.SetValue(val)
	c.Focus(true)

	for _, width := range []int{1, 2, 3, 4, 5, 6} {
		c.SetWidth(width)
		c.SetMaxLines(3)

		// Start at the end and step left through every rune position.
		c.HandleKey(keyOf(tea.KeyEnd))
		for c.cursor = runeLen; c.cursor >= 0; c.cursor-- {
			view := assertViewInvariants(t, &c, st, fmt.Sprintf("width=%d left cursor=%d", width, c.cursor))
			if !hasSGRCode(view, 7) {
				t.Errorf("width=%d cursor=%d: cursor should be visible: %q", width, c.cursor, view)
			}
		}

		// Step right from the start through every rune position.
		c.cursor = 0
		for ; c.cursor <= runeLen; c.cursor++ {
			view := assertViewInvariants(t, &c, st, fmt.Sprintf("width=%d right cursor=%d", width, c.cursor))
			if !hasSGRCode(view, 7) {
				t.Errorf("width=%d cursor=%d: cursor should be visible: %q", width, c.cursor, view)
			}
		}
	}
}

func TestComposerViewInvariantsAcrossInputsAndWidths(t *testing.T) {
	useANSI256(t)
	st := NewStyles("harbor")

	values := []string{
		"",
		"a",
		"ab",
		"世界",
		"世界你好",
		"e\u0301",
		"\u0301abc",
		"👍🏽 ok",
		"🇩🇪 flag",
		"👩‍👩‍👧 family",
		"a\r\nb\tc",
		"line1\nline2\nline3\n",
		strings.Repeat("w", 25),
		"abcde",
		"abcdef",
		"x y z\n\nlast",
	}

	for _, val := range values {
		for _, width := range []int{-5, 0, 1, 2, 3, 4, 5, 6} {
			for _, maxLines := range []int{1, 2, 3, 8} {
				for _, focused := range []bool{false, true} {
					c := NewComposer("Ask anything…")
					c.SetWidth(width)
					c.SetMaxLines(maxLines)
					c.SetValue(val)
					c.Focus(focused)
					label := fmt.Sprintf("value=%q width=%d maxLines=%d focused=%v", val, width, maxLines, focused)
					assertViewInvariants(t, &c, st, label)
				}
			}
		}
	}
}

func TestComposerCursorRowKeepsViewportAtExactFullLine(t *testing.T) {
	useANSI256(t)
	st := NewStyles("mono")
	c := NewComposer("")
	c.SetWidth(4)
	c.SetMaxLines(4)
	c.SetValue("abcd") // exactly fills row 0; cursor at end needs its own row
	c.Focus(true)

	if got := c.Lines(); !reflect.DeepEqual(got, []string{"abcd"}) {
		t.Fatalf("Lines() = %#v, want [\"abcd\"]", got)
	}
	if c.Height() != 2 {
		t.Fatalf("Height() = %d, want 2 (content row + virtual cursor row)", c.Height())
	}
	view := assertViewInvariants(t, &c, st, "full line at end")
	plain := strings.Split(stripSGR(view), "\n")
	if !reflect.DeepEqual(plain, []string{"abcd", " "}) {
		t.Errorf("full-line view = %#v, want text row plus cursor row", plain)
	}
	if !hasSGRCode(view, 7) {
		t.Errorf("virtual cursor row missing reverse cursor: %q", view)
	}

	// Moving left onto a rune removes the virtual row.
	c.HandleKey(keyOf(tea.KeyLeft))
	if c.Height() != 1 {
		t.Errorf("Height() with cursor on rune = %d, want 1", c.Height())
	}
	plain = strings.Split(stripSGR(c.View(st)), "\n")
	if !reflect.DeepEqual(plain, []string{"abcd"}) {
		t.Errorf("cursor-on-rune view = %#v, want [\"abcd\"]", plain)
	}

	// Typing at the exact full-line boundary wraps the new rune to the next row.
	c.SetValue("abcd")
	c.Insert("e")
	if got := c.Lines(); !reflect.DeepEqual(got, []string{"abcd", "e"}) {
		t.Errorf("Lines() after wrapping = %#v", got)
	}
	if c.Height() != 2 {
		t.Errorf("Height() after wrapping = %d, want 2", c.Height())
	}
}
