// Package termbg pins lipgloss's dark/light background decision before
// Bubble Tea's package initializer probes the terminal.
//
// Bubble Tea v1.3.11 runs lipgloss.HasDarkBackground in its init function.
// termenv answers that by writing an OSC 11 query and waiting up to five
// seconds for a reply from stdin. Plain pseudoterminals (CI, script(1),
// embedded PTYs, some multiplexers) never answer, so startup hangs before the
// first frame renders. Importing this package before bubbletea sets an
// explicit answer using environment hints only, avoiding the blocking query.
package termbg

import (
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func init() {
	Apply()
}

// Apply sets lipgloss's background decision without querying the terminal.
// COLORFGBG is respected when present; dark is the safe fallback because most
// terminal emulators use a dark background. PROMPTHELM_DARK_BACKGROUND=1/0
// overrides both.
func Apply() bool {
	dark := true
	if v := strings.TrimSpace(os.Getenv("PROMPTHELM_DARK_BACKGROUND")); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "dark", "on":
			dark = true
		case "0", "false", "no", "light", "off":
			dark = false
		}
	} else if d, ok := colorFGBGDark(); ok {
		dark = d
	}
	lipgloss.SetHasDarkBackground(dark)
	return dark
}

// colorFGBGDark interprets xterm's COLORFGBG value ("fg;bg") when available.
// Backgrounds 0-6 and 8 are dark; 7 and 9-15 are light. Unparseable values are
// reported as unknown so the caller can fall back.
func colorFGBGDark() (dark bool, ok bool) {
	raw := strings.TrimSpace(os.Getenv("COLORFGBG"))
	if raw == "" {
		return false, false
	}
	parts := strings.Split(raw, ";")
	bg, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if err != nil || bg < 0 || bg > 15 {
		return false, false
	}
	if bg == 7 || bg >= 9 {
		return false, true
	}
	return true, true
}
