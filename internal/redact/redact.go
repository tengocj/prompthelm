// Package redact removes common secret shapes from provider output and escapes
// untrusted terminal control sequences before text is rendered or persisted.
package redact

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	rePrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reBearer     = regexp.MustCompile(`(?i)\b(bearer)\s+([A-Za-z0-9._~+/=-]{8,})`)
	reKnown      = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|sk-ant-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,}|xox[baprs]-[A-Za-z0-9-]{8,}|AIza[0-9A-Za-z_-]{20,}|AKIA[0-9A-Z]{16})\b`)
	reURLPass    = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^@\s/]+)(@)`)
	reAssign     = regexp.MustCompile(`(?i)(["']?)\b([A-Z0-9_]*(?:SECRET|TOKEN|PASSWORD|PASSWD|API_KEY|APIKEY|ACCESS_KEY|PRIVATE_KEY|AUTH)[A-Z0-9_]*)\b(["']?\s*[=:]\s*["']?)([^\s"'\x60,;]{6,})(["']?)`)
)

// Secrets replaces common credential shapes with [REDACTED]. It is pattern
// based and never reads credential stores or environment variables.
func Secrets(s string) string {
	if s == "" {
		return s
	}
	// Cheap necessary-condition guards avoid running five regex scans on the
	// common case of ordinary log text that contains no credential shape.
	if strings.Contains(s, "-----BEGIN ") {
		s = rePrivateKey.ReplaceAllString(s, "[REDACTED PRIVATE KEY]")
	}
	if strings.Contains(s, "://") {
		s = reURLPass.ReplaceAllString(s, "${1}[REDACTED]${3}")
	}
	if containsFoldASCII(s, "bearer") {
		s = reBearer.ReplaceAllString(s, "${1} [REDACTED]")
	}
	if hasKnownTokenPrefix(s) {
		s = reKnown.ReplaceAllString(s, "[REDACTED]")
	}
	if hasAssignKey(s) {
		s = reAssign.ReplaceAllStringFunc(s, func(m string) string {
			sub := reAssign.FindStringSubmatch(m)
			if len(sub) < 6 {
				return m
			}
			return sub[1] + sub[2] + sub[3] + "[REDACTED]" + sub[5]
		})
	}
	return s
}

var assignKeyMarkers = []string{
	"secret", "token", "password", "passwd", "api_key", "apikey",
	"access_key", "private_key", "auth",
}

func hasAssignKey(s string) bool {
	for _, marker := range assignKeyMarkers {
		if containsFoldASCII(s, marker) {
			return true
		}
	}
	return false
}

func hasKnownTokenPrefix(s string) bool {
	for _, prefix := range []string{"sk-", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "xox", "aiza", "akia"} {
		if containsFoldASCII(s, prefix) {
			return true
		}
	}
	return false
}

// containsFoldASCII reports whether s contains sub under ASCII case folding.
func containsFoldASCII(s, sub string) bool {
	n := len(sub)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	lower := func(b byte) byte {
		if b >= 'A' && b <= 'Z' {
			return b + ('a' - 'A')
		}
		return b
	}
	first := lower(sub[0])
	for i := 0; i+len(sub) <= len(s); i++ {
		if lower(s[i]) != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			if lower(s[i+j]) != lower(sub[j]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// Clean applies secret redaction and control-character escaping while
// preserving line breaks and tabs as spaces.
func Clean(s string) string {
	return Sanitize(Secrets(s))
}

// SanitizeLine applies redaction, strips ANSI escapes, replaces all control
// characters and newlines with spaces, and trims outer whitespace.
func SanitizeLine(s string) string {
	s = Sanitize(Secrets(s))
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(s)
}

// needsSanitize is a fast necessary-condition check: it returns false only when
// Sanitize would return the input byte-for-byte unchanged.
func needsSanitize(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case b == '\n':
		case b < 0x20 || b == 0x7f:
			return true
		case b == 0xC2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f:
			return true
		case b >= 0x80:
			if !utf8.ValidString(s) {
				return true
			}
		}
	}
	return false
}

// Sanitize strips ANSI CSI/OSC/other escape sequences and escapes remaining
// control characters so untrusted provider text cannot move the terminal
// cursor, clear the screen, or change colors.
func Sanitize(s string) string {
	if !needsSanitize(s) {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = StripANSI(s)
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			sb.WriteByte('\n')
		case r == '\t':
			sb.WriteString("  ")
		case r == 0x1b:
			sb.WriteString("^[")
		case r < 0x20:
			sb.WriteByte('^')
			sb.WriteByte(byte(r) + '@')
		case r == 0x7f:
			sb.WriteString("^?")
		case r >= 0x80 && r <= 0x9f:
			sb.WriteByte('^')
			sb.WriteByte(byte(r - 0x40))
		case r == utf8.RuneError:
			sb.WriteByte('?')
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// StripANSI removes ANSI escape sequences using a small state machine that
// understands CSI, OSC, and two-byte escapes.
func StripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != 0x1b {
			sb.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			break
		}
		next := s[i+1]
		switch next {
		case '[': // CSI: ESC [ params final 0x40-0x7e
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			i = j - 1
		case ']': // OSC: ESC ] ... BEL or ST (ESC \)
			j := i + 2
			for j < len(s) {
				if s[j] == 0x07 {
					j++
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			i = j - 1
		case 'P', 'X', '^', '_': // DCS/SOS/PM/APC terminated by ST
			j := i + 2
			for j < len(s) {
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			i = j - 1
		case '(', ')', '*', '+', '-', '.', '/':
			// Charset designation: ESC ( B
			if i+2 < len(s) {
				i += 2
			} else {
				i++
			}
		default:
			// Two-byte escape (including ESC \ ST).
			i++
		}
	}
	return sb.String()
}

// Truncate shortens s to at most max runes, appending an ellipsis when cut.
func Truncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

// TailRunes returns the last max runes of s, prefixed with an ellipsis if cut.
func TailRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return "…" + string(r[len(r)-(max-1):])
}
