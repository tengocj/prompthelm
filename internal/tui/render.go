package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

// runeWidth approximates terminal cell width without pulling in a new direct
// dependency. Combining marks are zero width; common wide CJK/emoji ranges are
// two cells.
func runeWidth(r rune) int {
	if r == 0 {
		return 0
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == 0x200d || r == 0xfe0f {
		return 0
	}
	if r < 0x20 || r == 0x7f {
		return 0
	}
	return runewidth.RuneWidth(r)
}

// strWidth returns display width of plain or ANSI-styled single-line text.
// It uses the same grapheme-aware width calculation as lipgloss/ansi so
// padding and frame bounds never disagree on emoji or combining sequences.
func strWidth(s string) int {
	return ansi.StringWidth(s)
}

// stripANSI removes escape sequences for width-aware wrapping of styled text.
func stripANSI(s string) string {
	return ansi.Strip(s)
}

// clipANSI truncates a single line to at most w terminal cells while
// preserving ANSI escape sequences. Truncated content carries an ellipsis so
// split panes never cut a word or command in half silently.
func clipANSI(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if strWidth(s) <= w {
		return s
	}
	out := ansi.Truncate(s, w, "…")
	if strings.Contains(s, "\x1b") {
		out += "\x1b[0m"
	}
	return out
}

func decodeRune(s string) (rune, int) {
	for i := 1; i <= len(s) && i <= 4; i++ {
		r := []rune(s[:i])
		if len(r) == 1 && r[0] != unicode.ReplacementChar {
			return r[0], i
		}
	}
	return rune(s[0]), 1
}

// clipPlain truncates plain text to max terminal cells, appending an ellipsis
// when truncated. It never splits a wide rune.
func clipPlain(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if strWidth(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

// clipPlainWords clips plain text to width cells, preferring a word boundary
// and marking truncation with an ellipsis.
func clipPlainWords(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if strWidth(s) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	prefix := ansi.Truncate(s, w-1, "")
	if i := strings.LastIndex(prefix, " "); i > 0 {
		if trimmed := strings.TrimRight(prefix[:i], " "); trimmed != "" {
			return trimmed + "…"
		}
	}
	return strings.TrimRight(prefix, " ") + "…"
}

// padANSI clips or pads an ANSI-styled single line to exactly w cells.
func padANSI(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = clipANSI(s, w)
	pad := w - strWidth(s)
	if pad > 0 {
		// Padding after an ANSI reset is safe; if the line has no reset the
		// caller styles whole lines anyway.
		s += strings.Repeat(" ", pad)
	}
	return s
}

// wrapPlain wraps plain text (honoring explicit newlines) to width cells.
// Long words are hard-broken. Empty input yields one empty line.
func wrapPlain(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		para = strings.TrimRight(para, "\r")
		if para == "" {
			out = append(out, "")
			continue
		}
		var cur strings.Builder
		curW := 0
		flush := func() {
			out = append(out, strings.TrimRight(cur.String(), " "))
			cur.Reset()
			curW = 0
		}
		words := splitWords(para)
		for _, word := range words {
			if word == "\n" {
				flush()
				continue
			}
			ww := strWidth(word)
			// Account for the separator space before deciding whether the word
			// fits; otherwise the composed line exceeds width and later clipping
			// drops the final characters.
			if curW > 0 && curW+1+ww > width {
				flush()
			}
			if ww > width {
				// hard-break the word
				for _, r := range word {
					rw := runeWidth(r)
					if curW > 0 && curW+rw > width {
						flush()
					}
					cur.WriteRune(r)
					curW += rw
					if curW >= width {
						flush()
					}
				}
				continue
			}
			if curW > 0 {
				cur.WriteByte(' ')
				curW++
			}
			cur.WriteString(word)
			curW += ww
		}
		if curW > 0 || len(words) == 0 {
			flush()
		}
	}
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

// splitWords keeps spaces as separators but emits tokens for long runs.
func splitWords(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		if r == ' ' || r == '\t' {
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	return out
}

// viewport returns a clipped window of lines starting at scroll (clamped) and
// the effective scroll offset. Missing rows are not synthesized; callers can
// pad if a fixed-height frame is required.
func viewport(lines []string, scroll, height int) ([]string, int) {
	if height <= 0 {
		return nil, 0
	}
	maxScroll := len(lines) - height
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := scroll + height
	if end > len(lines) {
		end = len(lines)
	}
	return lines[scroll:end], scroll
}

// viewportReserved returns a clipped window of lines where scroll indicators
// are given their own rows instead of overwriting content. showTop/showBottom
// report which indicator rows the caller should render around win; off is the
// effective scroll offset. pinned keeps the window anchored at the end.
func viewportReserved(lines []string, scroll, height int, pinned bool) (win []string, off int, showTop, showBottom bool) {
	if height <= 0 {
		return nil, 0, false, false
	}
	n := len(lines)
	if n == 0 {
		return nil, 0, false, false
	}
	if n <= height {
		return append([]string(nil), lines...), 0, false, false
	}
	if height == 1 {
		if pinned {
			return lines[n-1:], n - 1, false, false
		}
		if scroll < 0 {
			scroll = 0
		}
		if scroll > n-1 {
			scroll = n - 1
		}
		return lines[scroll : scroll+1], scroll, false, false
	}
	if pinned {
		contentH := height - 1
		off = n - contentH
		if off < 0 {
			off = 0
		}
		return lines[off:n], off, off > 0, false
	}
	if scroll < 0 {
		scroll = 0
	}
	if scroll == 0 {
		contentH := height - 1
		return lines[:contentH], 0, false, true
	}
	rowsNoBottom := height - 1
	if scroll+rowsNoBottom < n {
		rows := height - 2
		if rows < 1 {
			rows = 1
		}
		maxOff := n - rows
		if scroll > maxOff {
			scroll = maxOff
		}
		if scroll <= 0 {
			return lines[:max(1, height-1)], 0, false, true
		}
		end := scroll + rows
		if end > n {
			end = n
		}
		return lines[scroll:end], scroll, true, true
	}
	maxOff := n - rowsNoBottom
	if scroll > maxOff {
		scroll = maxOff
	}
	if scroll <= 0 {
		return lines[:height-1], 0, false, true
	}
	return lines[scroll:n], scroll, true, false
}

// humanSize formats a byte count compactly.
func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return itoa(n/(1<<20)) + "." + itoa((n%(1<<20))/(1<<17)) + " MB"
	case n >= 1<<10:
		return itoa(n/(1<<10)) + "." + itoa((n%(1<<10))/(1<<8)) + " KB"
	default:
		return itoa(n) + " B"
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	if n < 0 {
		return "-" + itoa(-n)
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// packSegments greedily packs " · "-separated hint/meta segments into at most
// maxLines lines no wider than width cells. Segments are never split in the
// middle, and a trailing ellipsis marks omitted content.
func packSegments(parts []string, width, maxLines int) ([]string, bool) {
	if width < 1 {
		width = 1
	}
	if maxLines < 1 {
		maxLines = 1
	}
	var lines []string
	cur := ""
	truncated := false
	for _, raw := range parts {
		if raw == "" {
			continue
		}
		p := clipPlain(raw, width)
		if strWidth(raw) > width {
			truncated = true
		}
		if cur == "" {
			cur = p
			continue
		}
		if strWidth(cur)+3+strWidth(p) <= width {
			cur += " · " + p
			continue
		}
		lines = append(lines, cur)
		cur = ""
		if len(lines) == maxLines {
			truncated = true
			break
		}
		cur = p
	}
	if cur != "" {
		if len(lines) < maxLines {
			lines = append(lines, cur)
		} else {
			truncated = true
		}
	}
	if truncated && len(lines) > 0 {
		last := lines[len(lines)-1]
		if strWidth(last)+2 <= width {
			lines[len(lines)-1] = last + " …"
		} else {
			lines[len(lines)-1] = clipPlain(last+"…", width)
		}
	}
	return lines, truncated
}
