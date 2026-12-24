package tui

import (
	"strings"
	"unicode"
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
	switch {
	case r >= 0x1100 && r <= 0x115f,
		r >= 0x2e80 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe4f,
		r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1faff,
		r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

// strWidth returns display width of plain or ANSI-styled single-line text.
func strWidth(s string) int {
	w := 0
	inEsc := false
	for _, r := range s {
		if inEsc {
			if r >= 0x40 && r <= 0x7e {
				inEsc = false
			}
			continue
		}
		if r == 0x1b {
			inEsc = true
			continue
		}
		if r == '\n' || r == '\r' {
			continue
		}
		w += runeWidth(r)
	}
	return w
}

// clipANSI truncates a single line to at most w terminal cells while
// preserving ANSI escape sequences. It appends a reset when any escape was
// emitted before the cut.
func clipANSI(s string, w int) string {
	if w <= 0 {
		return ""
	}
	var sb strings.Builder
	cells := 0
	sawEsc := false
	truncated := false
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			j := i + 1
			if j < len(s) && s[j] == '[' {
				j++
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j < len(s) {
					j++
				}
			} else if j < len(s) {
				j++
			}
			sb.WriteString(s[i:j])
			sawEsc = true
			i = j
			continue
		}
		r, size := decodeRune(s[i:])
		rw := runeWidth(r)
		if cells+rw > w {
			truncated = true
			break
		}
		sb.WriteString(s[i : i+size])
		cells += rw
		i += size
	}
	if truncated && sawEsc {
		sb.WriteString("\x1b[0m")
	}
	return sb.String()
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
	if w == 1 {
		return "…"
	}
	var sb strings.Builder
	cells := 0
	for _, r := range s {
		rw := runeWidth(r)
		if cells+rw > w-1 {
			break
		}
		sb.WriteRune(r)
		cells += rw
	}
	sb.WriteString("…")
	return sb.String()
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
			if curW > 0 && curW+ww > width {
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
