package tui

import (
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	defaultComposerWidth    = 80
	defaultComposerMaxLines = 5
	gutterWidth             = 2
	minGutterWidth          = 4
	ellipsis                = "…"
)

// Composer is a compact, custom multi-line text composer for a single focused
// input. It deliberately avoids bubbles/textarea so PromptHelm controls
// wrapping, height, and cursor rendering directly.
//
// The buffer is stored as sanitized runes: "\r\n" and lone "\r" become "\n",
// tabs expand to two spaces, and other C0/C1 control characters are dropped.
// Cursor movement and deletion operate on rune indices; combining marks and
// wide runes never panic and are wrapped by display cell width.
//
// HandleKey processes editing keys whether or not Focus has been set, so
// callers should route key messages to the composer only while it is focused.
// Focused controls only whether View draws the block cursor.
type Composer struct {
	placeholder string
	value       []rune
	cursor      int
	width       int
	maxLines    int
	focused     bool
}

// NewComposer returns an empty, unfocused composer with a default width of 80
// columns and a maximum rendered height of 5 lines. placeholder is shown in
// Muted while the buffer is empty and is sanitized to a single line.
func NewComposer(placeholder string) Composer {
	return Composer{
		placeholder: sanitizePlaceholder(placeholder),
		width:       defaultComposerWidth,
		maxLines:    defaultComposerMaxLines,
	}
}

// SetWidth sets the total column budget for View, including any scroll gutter.
// Widths below 1 are clamped to 1.
func (c *Composer) SetWidth(w int) {
	if w < 1 {
		w = 1
	}
	c.width = w
}

// SetMaxLines caps the number of rendered lines. Values below 1 are clamped
// to 1. The default is 5.
func (c *Composer) SetMaxLines(n int) {
	if n < 1 {
		n = 1
	}
	c.maxLines = n
}

// Focus sets whether View renders the block cursor and end-of-input wrapping
// cursor position. It does not change the buffer or cursor index.
func (c *Composer) Focus(f bool) {
	c.focused = f
}

// Focused reports whether the composer is focused.
func (c *Composer) Focused() bool {
	return c.focused
}

// Value returns the current sanitized buffer as a string.
func (c *Composer) Value() string {
	return string(c.value)
}

// SetValue replaces the buffer with the sanitized form of s and places the
// cursor at the end.
func (c *Composer) SetValue(s string) {
	c.value = sanitizeComposerText(s)
	c.cursor = len(c.value)
}

// Reset clears the buffer and returns the cursor to the start. It preserves the
// placeholder, width, height limit, and focus state.
func (c *Composer) Reset() {
	c.value = nil
	c.cursor = 0
}

// Insert sanitizes s and inserts it at the cursor, moving the cursor past the
// inserted text. Newlines in s are inserted literally; they never submit.
func (c *Composer) Insert(s string) {
	runes := sanitizeComposerText(s)
	if len(runes) == 0 {
		return
	}
	c.clampCursor()
	out := make([]rune, 0, len(c.value)+len(runes))
	out = append(out, c.value[:c.cursor]...)
	out = append(out, runes...)
	out = append(out, c.value[c.cursor:]...)
	c.value = out
	c.cursor += len(runes)
}

// HandleKey applies one key message to the composer and reports whether the
// message should submit the buffer.
//
//   - KeyRunes and KeySpace insert text. Bracketed paste arrives as KeyRunes
//     with Paste set and may contain newlines; those are inserted, never
//     treated as Enter.
//   - Enter (without Alt or Paste) returns true and leaves the buffer intact so
//     the caller can decide what to do (including ignoring empty submits).
//   - ctrl+j, alt+enter, shift+enter (when reported as such), and a pasted
//     KeyEnter insert a newline.
//   - backspace / ctrl+h delete before the cursor, delete removes at the
//     cursor, left/right move one rune.
//   - home / ctrl+a move to the start of the logical line; end / ctrl+e move
//     to its end.
//   - ctrl+u clears the entire buffer; ctrl+w deletes the previous word
//     (whitespace and newlines count as word separators).
//   - up and down are ignored (there is no history).
func (c *Composer) HandleKey(msg tea.KeyMsg) (submitted bool) {
	// Some terminals report shift+enter as a distinct key string even though
	// Bubble Tea v1 has no KeyShiftEnter constant. Guard against KeyRunes so
	// literal text equal to "shift+enter" is still inserted verbatim.
	if msg.Type != tea.KeyRunes && msg.String() == "shift+enter" {
		c.Insert("\n")
		return false
	}

	switch msg.Type {
	case tea.KeyRunes:
		c.Insert(string(msg.Runes))
	case tea.KeySpace:
		if len(msg.Runes) > 0 {
			c.Insert(string(msg.Runes))
		} else {
			c.Insert(" ")
		}
	case tea.KeyEnter:
		if msg.Alt || msg.Paste {
			c.Insert("\n")
			return false
		}
		return true
	case tea.KeyCtrlJ:
		c.Insert("\n")
	case tea.KeyBackspace, tea.KeyCtrlH:
		c.deleteBefore()
	case tea.KeyDelete:
		c.deleteAt()
	case tea.KeyLeft:
		c.clampCursor()
		if c.cursor > 0 {
			c.cursor--
		}
	case tea.KeyRight:
		c.clampCursor()
		if c.cursor < len(c.value) {
			c.cursor++
		}
	case tea.KeyHome, tea.KeyCtrlA:
		c.cursor = c.lineStart()
	case tea.KeyEnd, tea.KeyCtrlE:
		c.cursor = c.lineEnd()
	case tea.KeyCtrlU:
		c.value = nil
		c.cursor = 0
	case tea.KeyCtrlW:
		c.deleteWordBefore()
	case tea.KeyUp, tea.KeyDown:
		// No history or vertical navigation by design.
	}
	return false
}

// Height returns the number of lines View renders: always between 1 and the
// effective MaxLines. It accounts for soft wrapping, explicit newlines, the
// tail viewport, and the cursor's virtual wrap row.
func (c *Composer) Height() int {
	l := c.computeLayout()
	h := l.end - l.start
	if h < 1 {
		return 1
	}
	return h
}

// Lines returns the wrapped content rows at the current width, without ANSI
// styling, scroll gutters, or the virtual cursor row. Explicit newlines yield
// empty entries; soft wrapping splits by display width. Lines always contains
// at least one entry and may be longer than Height when MaxLines scrolls the
// view; View renders the visible subset. The returned slice is a copy.
func (c *Composer) Lines() []string {
	l := c.computeLayout()
	out := make([]string, 0, len(l.rows))
	for i, r := range l.rows {
		if i == l.virtual {
			continue
		}
		out = append(out, plainRow(r, l.wrapWidth))
	}
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

// View renders the composer at the configured width and height. It returns
// exactly Height() lines joined by "\n"; no line exceeds the configured width
// in display cells and no line contains trailing padding beyond the cursor or
// scroll gutter. Styling comes from st.Text, st.Muted, and st.Cursor only;
// there is no outer border, leaving focus framing to the surrounding layout.
//
// When the content exceeds MaxLines, View shows the tail around the cursor.
// On widths of 4 or more it reserves a two-column leading gutter: "↑ " on the
// first visible row when earlier lines are hidden, "↓ " on the last visible
// row when later lines are hidden, or "↕ " if both apply to a single row. On
// narrower widths it simply shows the tail without a gutter.
func (c *Composer) View(st Styles) string {
	width := c.width
	if width < 1 {
		width = 1
	}
	if len(c.value) == 0 {
		return c.placeholderView(st, width)
	}

	l := c.computeLayout()
	lines := make([]string, 0, l.end-l.start)
	for ri := l.start; ri < l.end; ri++ {
		content := c.renderRow(l, ri, st)

		if l.gutter {
			glyph := ""
			showUp := ri == l.start && l.start > 0
			showDown := ri == l.end-1 && l.end < len(l.rows)
			switch {
			case showUp && showDown:
				glyph = "↕"
			case showUp:
				glyph = "↑"
			case showDown:
				glyph = "↓"
			}
			if glyph == "" {
				content = "  " + content
			} else {
				content = st.Muted.Render(glyph) + " " + content
			}
		}
		lines = append(lines, content)
	}
	return strings.Join(lines, "\n")
}

// env is the effective width, clamped to at least 1.
func (c *Composer) effWidth() int {
	if c.width < 1 {
		return 1
	}
	return c.width
}

// effMaxLines is the effective line cap. An unset (zero-value) cap uses the
// default; SetMaxLines always stores at least 1.
func (c *Composer) effMaxLines() int {
	if c.maxLines <= 0 {
		return defaultComposerMaxLines
	}
	return c.maxLines
}

func (c *Composer) clampCursor() {
	if c.cursor < 0 {
		c.cursor = 0
	}
	if c.cursor > len(c.value) {
		c.cursor = len(c.value)
	}
}

func (c *Composer) deleteBefore() {
	c.clampCursor()
	if c.cursor == 0 {
		return
	}
	c.value = append(c.value[:c.cursor-1], c.value[c.cursor:]...)
	c.cursor--
}

func (c *Composer) deleteAt() {
	c.clampCursor()
	if c.cursor >= len(c.value) {
		return
	}
	c.value = append(c.value[:c.cursor], c.value[c.cursor+1:]...)
}

func (c *Composer) lineStart() int {
	i := c.cursor
	if i > len(c.value) {
		i = len(c.value)
	}
	for i > 0 && c.value[i-1] != '\n' {
		i--
	}
	return i
}

func (c *Composer) lineEnd() int {
	i := c.cursor
	if i < 0 {
		i = 0
	}
	for i < len(c.value) && c.value[i] != '\n' {
		i++
	}
	return i
}

func (c *Composer) deleteWordBefore() {
	c.clampCursor()
	i := c.cursor
	for i > 0 && unicode.IsSpace(c.value[i-1]) {
		i--
	}
	for i > 0 && !unicode.IsSpace(c.value[i-1]) {
		i--
	}
	if i < c.cursor {
		c.value = append(c.value[:i], c.value[c.cursor:]...)
		c.cursor = i
	}
}

// sanitizeComposerText converts arbitrary input into the composer's canonical
// single-newline representation. CRLF and lone CR become LF, tabs become two
// spaces, and other control characters are dropped. A leading/trailing newline
// is preserved because pasted text may intentionally end with one.
func sanitizeComposerText(s string) []rune {
	runes := []rune(s)
	out := make([]rune, 0, len(runes))
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\r':
			if i+1 < len(runes) && runes[i+1] == '\n' {
				continue
			}
			out = append(out, '\n')
		case r == '\t':
			out = append(out, ' ', ' ')
		case r == '\n':
			out = append(out, '\n')
		case r == 0x7f:
			// DEL is a control character, not visible text.
		case r < 0x20 || (r >= 0x80 && r <= 0x9f):
			// Drop remaining C0 controls and C1 controls (including ESC).
		default:
			out = append(out, r)
		}
	}
	return out
}

func sanitizePlaceholder(s string) string {
	runes := sanitizeComposerText(s)
	for i, r := range runes {
		if r == '\n' {
			runes[i] = ' '
		}
	}
	return string(runes)
}

// compCluster is a rune or a sequence of runes that must render together:
// base plus combining marks, variation selectors, ZWJ emoji sequences, emoji
// skin-tone modifiers, or a pair of regional indicators (a flag).
type compCluster struct {
	text  string
	width int // display cells, measured with lipgloss.Width
	start int // first rune index in the buffer
	end   int // one past the last rune index in the buffer
}

// compRow is one visual row produced by wrapping.
type compRow struct {
	clusters  []compCluster
	width     int
	startRune int
	endRune   int
	lineEnd   bool // final visual row of a logical line (before newline or EOF)
}

type compCursor struct {
	row     int
	cluster int // index into rows[row].clusters; -1 means end-of-row cell
	col     int
}

type composerLayout struct {
	rows      []compRow
	pos       compCursor
	gutter    bool
	wrapWidth int
	virtual   int // index of the virtual cursor row, or -1
	start     int
	end       int
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

func isEmojiModifier(r rune) bool {
	return r >= 0x1F3FB && r <= 0x1F3FF
}

// splitClusters groups runes that must not be separated at render or wrap time.
func splitClusters(line []rune, base int) []compCluster {
	clusters := make([]compCluster, 0, len(line))
	prevZWJ := false
	for i, r := range line {
		idx := base + i
		w := lipgloss.Width(string(r))
		attach := false
		if len(clusters) > 0 {
			last := clusters[len(clusters)-1]
			lastRunes := []rune(last.text)
			switch {
			case w == 0, prevZWJ, isEmojiModifier(r):
				attach = true
			case isRegionalIndicator(r) && len(lastRunes) == 1 && isRegionalIndicator(lastRunes[0]):
				attach = true
			}
		}
		if attach {
			last := &clusters[len(clusters)-1]
			last.text += string(r)
			last.width = lipgloss.Width(last.text)
			last.end = idx + 1
		} else {
			clusters = append(clusters, compCluster{
				text:  string(r),
				width: w,
				start: idx,
				end:   idx + 1,
			})
		}
		prevZWJ = r == '\u200d'
	}
	return clusters
}

// wrapClusters breaks one logical line into visual rows by display width.
// Wrapping is character-based (not word-based), which keeps cursor positions,
// long URLs, and pasted code predictable.
func wrapClusters(clusters []compCluster, base, width int) []compRow {
	if len(clusters) == 0 {
		return []compRow{{startRune: base, endRune: base, lineEnd: true}}
	}
	rows := make([]compRow, 0, 1)
	cur := compRow{startRune: clusters[0].start}
	curWidth := 0
	for _, cl := range clusters {
		if len(cur.clusters) > 0 && curWidth+cl.width > width {
			cur.width = curWidth
			cur.endRune = cur.clusters[len(cur.clusters)-1].end
			cur.lineEnd = false
			rows = append(rows, cur)
			cur = compRow{startRune: cl.start}
			curWidth = 0
		}
		cur.clusters = append(cur.clusters, cl)
		curWidth += cl.width
	}
	cur.width = curWidth
	cur.endRune = cur.clusters[len(cur.clusters)-1].end
	cur.lineEnd = true
	rows = append(rows, cur)
	return rows
}

// wrapValue wraps the entire buffer, honoring explicit newlines. An empty
// logical line still produces a row so the cursor can sit on it.
func wrapValue(value []rune, width int) []compRow {
	rows := make([]compRow, 0, 1)
	lineStart := 0
	for i := 0; i <= len(value); i++ {
		if i == len(value) || value[i] == '\n' {
			clusters := splitClusters(value[lineStart:i], lineStart)
			rows = append(rows, wrapClusters(clusters, lineStart, width)...)
			lineStart = i + 1
		}
	}
	if len(rows) == 0 {
		rows = append(rows, compRow{})
	}
	return rows
}

// locateCursor finds the visual position for a rune-index cursor. A cursor
// inside a cluster highlights that cluster; a cursor on a newline or at EOF
// sits at the end of the corresponding logical row.
func locateCursor(rows []compRow, cursor int) compCursor {
	for ri := range rows {
		col := 0
		for ci, cl := range rows[ri].clusters {
			if cursor >= cl.start && cursor < cl.end {
				return compCursor{row: ri, cluster: ci, col: col}
			}
			col += cl.width
		}
	}
	for ri := range rows {
		r := rows[ri]
		if r.lineEnd && r.endRune == cursor {
			return compCursor{row: ri, cluster: -1, col: r.width}
		}
	}
	last := len(rows) - 1
	return compCursor{row: last, cluster: -1, col: rows[last].width}
}

// computeLayout builds the wrapped rows, resolves the cursor position
// (including a virtual wrap row when the cursor needs a cell past a full row),
// and computes the visible window.
func (c *Composer) computeLayout() composerLayout {
	width := c.effWidth()
	maxLines := c.effMaxLines()
	c.clampCursor()

	l := composerLayout{wrapWidth: width, virtual: -1}
	if len(c.value) == 0 {
		l.rows = []compRow{{lineEnd: true}}
		l.pos = compCursor{row: 0, cluster: -1, col: 0}
		l.start, l.end = 0, 1
		return l
	}

	rows := wrapValue(c.value, width)
	if len(rows) > maxLines && width >= minGutterWidth {
		l.gutter = true
		l.wrapWidth = width - gutterWidth
		rows = wrapValue(c.value, l.wrapWidth)
	}

	pos := locateCursor(rows, c.cursor)
	needsOwnCell := pos.cluster < 0 || rows[pos.row].clusters[pos.cluster].width == 0
	if needsOwnCell && rows[pos.row].width+1 > l.wrapWidth {
		// The cursor sits at a row boundary where no cell is left. Give it its
		// own wrap row so typing continues naturally and width is never exceeded.
		rows = append(rows, compRow{})
		copy(rows[pos.row+2:], rows[pos.row+1:])
		rows[pos.row+1] = compRow{startRune: c.cursor, endRune: c.cursor}
		l.virtual = pos.row + 1
		pos = compCursor{row: pos.row + 1, cluster: -1, col: 0}
	}

	l.rows = rows
	l.pos = pos

	total := len(rows)
	if total > maxLines {
		start := pos.row - maxLines + 1
		if start < 0 {
			start = 0
		}
		if maxStart := total - maxLines; start > maxStart {
			start = maxStart
		}
		l.start = start
		l.end = start + maxLines
	} else {
		l.start, l.end = 0, total
	}
	return l
}

// fitClusterText replaces a cluster that is wider than the available content
// width (only possible with a wide rune on a one-column row) with a one-cell
// ellipsis so View never exceeds its column budget.
func fitClusterText(cl compCluster, width int) string {
	if cl.width > width {
		return ellipsis
	}
	return cl.text
}

func plainRow(r compRow, width int) string {
	if len(r.clusters) == 0 {
		return ""
	}
	var b strings.Builder
	for _, cl := range r.clusters {
		b.WriteString(fitClusterText(cl, width))
	}
	return b.String()
}

func renderRowWithEndCursor(r compRow, st Styles, width int) string {
	txt := plainRow(r, width)
	if txt == "" {
		return st.Cursor.Render(" ")
	}
	return st.Text.Render(txt) + st.Cursor.Render(" ")
}

func renderRowWithClusterCursor(r compRow, ci int, st Styles, width int) string {
	var pre, post strings.Builder
	for i, cl := range r.clusters {
		switch {
		case i < ci:
			pre.WriteString(fitClusterText(cl, width))
		case i > ci:
			post.WriteString(fitClusterText(cl, width))
		}
	}

	cl := r.clusters[ci]
	curText := fitClusterText(cl, width)
	if cl.width == 0 {
		// A zero-width cluster (for example a leading combining mark) gets a
		// reverse-video cell to make the cursor visible.
		curText = " " + cl.text
	}

	var b strings.Builder
	if pre.Len() > 0 {
		b.WriteString(st.Text.Render(pre.String()))
	}
	b.WriteString(st.Cursor.Render(curText))
	if post.Len() > 0 {
		b.WriteString(st.Text.Render(post.String()))
	}
	return b.String()
}

func (c *Composer) renderRow(l composerLayout, ri int, st Styles) string {
	r := l.rows[ri]
	if c.focused && ri == l.pos.row {
		if l.pos.cluster >= 0 {
			return renderRowWithClusterCursor(r, l.pos.cluster, st, l.wrapWidth)
		}
		return renderRowWithEndCursor(r, st, l.wrapWidth)
	}
	txt := plainRow(r, l.wrapWidth)
	if txt == "" {
		return ""
	}
	return st.Text.Render(txt)
}

// placeholderView renders the single-row empty state. When focused, a reverse
// block cursor sits before the muted placeholder; when unfocused, only the
// muted placeholder is shown.
func (c *Composer) placeholderView(st Styles, width int) string {
	if !c.focused {
		if c.placeholder == "" {
			return ""
		}
		return st.Muted.Render(truncatePlain(c.placeholder, width))
	}
	cur := st.Cursor.Render(" ")
	if c.placeholder == "" || width <= 1 {
		return cur
	}
	ph := truncatePlain(c.placeholder, width-1)
	if ph == "" {
		return cur
	}
	return cur + st.Muted.Render(ph)
}

// truncatePlain cuts single-line text to at most limit display cells without
// splitting wide runes or grapheme-like clusters.
func truncatePlain(text string, limit int) string {
	if text == "" || limit < 1 {
		return ""
	}
	if lipgloss.Width(text) <= limit {
		return text
	}
	clusters := splitClusters([]rune(text), 0)
	var b strings.Builder
	used := 0
	for _, cl := range clusters {
		if cl.width == 0 {
			b.WriteString(cl.text)
			continue
		}
		if used+cl.width > limit {
			if used == 0 {
				b.WriteString(ellipsis)
			}
			break
		}
		b.WriteString(cl.text)
		used += cl.width
	}
	return b.String()
}
