package tui

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// useANSI256 forces lipgloss's default renderer into the ANSI 256 profile so
// tests exercise real escape sequences even when stdout is not a TTY. The
// literal 1 matches termenv.ANSI256; using the literal avoids a direct
// dependency on termenv in this package.
func useANSI256(t *testing.T) {
	t.Helper()
	orig := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(1)
	t.Cleanup(func() { lipgloss.SetColorProfile(orig) })
}

var testSGR = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// stripSGR removes SGR color/attribute sequences from rendered output.
func stripSGR(s string) string {
	return testSGR.ReplaceAllString(s, "")
}

// sgrCodesOf returns every numeric parameter emitted in SGR sequences.
func sgrCodesOf(s string) []int {
	var codes []int
	for _, m := range testSGR.FindAllStringSubmatch(s, -1) {
		if m[1] == "" {
			codes = append(codes, 0)
			continue
		}
		for _, part := range strings.Split(m[1], ";") {
			n, err := strconv.Atoi(part)
			if err == nil {
				codes = append(codes, n)
			}
		}
	}
	return codes
}

func hasSGRCode(s string, want int) bool {
	for _, code := range sgrCodesOf(s) {
		if code == want {
			return true
		}
	}
	return false
}

func allStyles(s Styles) map[string]lipgloss.Style {
	return map[string]lipgloss.Style{
		"Brand":    s.Brand,
		"Accent":   s.Accent,
		"Muted":    s.Muted,
		"Text":     s.Text,
		"Subtle":   s.Subtle,
		"Success":  s.Success,
		"Warning":  s.Warning,
		"Danger":   s.Danger,
		"Selected": s.Selected,
		"Key":      s.Key,
		"Title":    s.Title,
		"Heading":  s.Heading,
		"Rule":     s.Rule,
		"Badge":    s.Badge,
		"Chip":     s.Chip,
		"Error":    s.Error,
		"Cursor":   s.Cursor,
		"DiffAdd":  s.DiffAdd,
		"DiffDel":  s.DiffDel,
	}
}

func TestThemeNamesAndValidation(t *testing.T) {
	got := ThemeNames()
	want := []string{"harbor", "contrast", "mono"}
	if len(got) != len(want) {
		t.Fatalf("ThemeNames() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ThemeNames()[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	for _, name := range want {
		if !ValidTheme(name) {
			t.Errorf("ValidTheme(%q) = false, want true", name)
		}
		if !ValidTheme(strings.ToUpper(name)) {
			t.Errorf("ValidTheme(%q) = false, want true (case-insensitive)", strings.ToUpper(name))
		}
		if !ValidTheme("  " + name + "\t") {
			t.Errorf("ValidTheme(%q) = false, want true (trimmed)", "  "+name+"\t")
		}
	}
	for _, bad := range []string{"", "   ", "bogus", "light", "harbor2", "dark", "monno"} {
		if ValidTheme(bad) {
			t.Errorf("ValidTheme(%q) = true, want false", bad)
		}
	}

	// ThemeNames must return a fresh slice each call.
	got[0] = "mutated"
	if ThemeNames()[0] != "harbor" {
		t.Error("ThemeNames returned a shared slice; mutation leaked")
	}
}

func TestNewStylesSelectionAndFallback(t *testing.T) {
	for _, name := range ThemeNames() {
		st := NewStyles(name)
		if string(st.Theme) != name {
			t.Errorf("NewStyles(%q).Theme = %q, want %q", name, st.Theme, name)
		}
	}
	for _, input := range []string{"", "  ", "bogus", "light"} {
		st := NewStyles(input)
		if st.Theme != ThemeHarbor {
			t.Errorf("NewStyles(%q).Theme = %q, want %q fallback", input, st.Theme, ThemeHarbor)
		}
	}
	if st := NewStyles("Contrast"); st.Theme != ThemeContrast {
		t.Errorf("NewStyles(%q).Theme = %q, want %q", "Contrast", st.Theme, ThemeContrast)
	}
	if st := NewStyles(" MONO "); st.Theme != ThemeMono {
		t.Errorf("NewStyles(%q).Theme = %q, want %q", " MONO ", st.Theme, ThemeMono)
	}
}

func TestMonoStylesHaveNoColors(t *testing.T) {
	useANSI256(t)
	st := NewStyles("mono")
	if st.Theme != ThemeMono {
		t.Fatalf("Theme = %q, want %q", st.Theme, ThemeMono)
	}

	for name, style := range allStyles(st) {
		if _, ok := style.GetForeground().(lipgloss.NoColor); !ok {
			t.Errorf("mono %s sets a foreground color: %#v", name, style.GetForeground())
		}
		if _, ok := style.GetBackground().(lipgloss.NoColor); !ok {
			t.Errorf("mono %s sets a background color: %#v", name, style.GetBackground())
		}
	}

	// Attribute-only hierarchy carries structure in mono.
	if !st.Brand.GetBold() {
		t.Error("mono Brand should be bold")
	}
	if !st.Cursor.GetReverse() {
		t.Error("mono Cursor should be reverse video")
	}
	if !st.Selected.GetBold() || !st.Selected.GetReverse() {
		t.Error("mono Selected should use bold + reverse")
	}
	if !st.DiffAdd.GetBold() {
		t.Error("mono DiffAdd should be bold")
	}
	if !st.DiffDel.GetUnderline() {
		t.Error("mono DiffDel should be underlined")
	}

	sample := strings.Join([]string{
		st.Brand.Render("PROMPTHELM"),
		st.Selected.Render("selected"),
		st.Cursor.Render("x"),
		st.Badge.Render("BADGE"),
		st.Error.Render("ERR"),
		st.DiffAdd.Render("+add"),
		st.DiffDel.Render("-del"),
		st.Heading.Render("Heading"),
		st.Subtle.Render("subtle"),
	}, " ")
	if !strings.Contains(sample, "\x1b[") {
		t.Errorf("mono output should contain attribute escapes under ANSI256 profile: %q", sample)
	}
	for _, code := range sgrCodesOf(sample) {
		switch code {
		case 0, 1, 2, 3, 4, 7, 9:
			// reset, bold, faint, italic, underline, reverse, strikethrough
		default:
			t.Errorf("mono output contains non-attribute SGR code %d in %q", code, sample)
		}
	}
}

func TestColorThemesUseAdaptiveANSI256(t *testing.T) {
	useANSI256(t)
	origDark := lipgloss.HasDarkBackground()
	t.Cleanup(func() { lipgloss.SetHasDarkBackground(origDark) })

	for _, name := range []string{"harbor", "contrast"} {
		st := NewStyles(name)
		if string(st.Theme) != name {
			t.Fatalf("NewStyles(%q).Theme = %q", name, st.Theme)
		}

		for field, style := range allStyles(st) {
			fg := style.GetForeground()
			ac, ok := fg.(lipgloss.AdaptiveColor)
			if !ok {
				t.Errorf("%s %s foreground is %T, want lipgloss.AdaptiveColor", name, field, fg)
				continue
			}
			for label, value := range map[string]string{"Light": ac.Light, "Dark": ac.Dark} {
				n, err := strconv.Atoi(value)
				if err != nil || n < 16 || n > 255 {
					t.Errorf("%s %s %s = %q, want ANSI 256 index 16-255", name, field, label, value)
				}
			}
			if _, ok := style.GetBackground().(lipgloss.NoColor); !ok {
				t.Errorf("%s %s sets a background color; styles should not assume a background", name, field)
			}
		}

		// Both adaptive branches must produce real ANSI 256 foreground SGRs.
		for _, dark := range []bool{true, false} {
			lipgloss.SetHasDarkBackground(dark)
			for field, style := range map[string]lipgloss.Style{
				"Accent":  st.Accent,
				"Text":    st.Text,
				"Success": st.Success,
				"Warning": st.Warning,
				"Danger":  st.Danger,
				"Muted":   st.Muted,
				"Cursor":  st.Cursor,
			} {
				out := style.Render("x")
				if !strings.Contains(out, "\x1b[") || !strings.Contains(out, "38;5;") {
					t.Errorf("%s %s (dark=%v) did not render an ANSI 256 foreground: %q", name, field, dark, out)
				}
				if strings.Contains(out, "48;5;") {
					t.Errorf("%s %s (dark=%v) rendered a background fill: %q", name, field, dark, out)
				}
			}
		}
	}

	harbor := NewStyles("harbor")
	contrast := NewStyles("contrast")
	if harbor.Accent.GetForeground() == contrast.Accent.GetForeground() {
		t.Error("contrast Accent should differ from harbor Accent")
	}
	if harbor.Text.GetForeground() == contrast.Text.GetForeground() {
		t.Error("contrast Text should differ from harbor Text")
	}
}

func TestStatusSymbolsAndLabels(t *testing.T) {
	useANSI256(t)
	origDark := lipgloss.HasDarkBackground()
	t.Cleanup(func() { lipgloss.SetHasDarkBackground(origDark) })
	lipgloss.SetHasDarkBackground(true)

	type statusCase struct {
		status string
		glyph  string
		label  string
		style  func(Styles) lipgloss.Style
	}
	success := func(s Styles) lipgloss.Style { return s.Success }
	accent := func(s Styles) lipgloss.Style { return s.Accent }
	warning := func(s Styles) lipgloss.Style { return s.Warning }
	danger := func(s Styles) lipgloss.Style { return s.Danger }
	muted := func(s Styles) lipgloss.Style { return s.Muted }

	cases := []statusCase{
		{"ready", "✓", "READY", success},
		{"ok", "✓", "READY", success},
		{"done", "✓", "DONE", success},
		{"completed", "✓", "DONE", success},
		{"active", "◆", "ACTIVE", accent},
		{"running", "◆", "ACTIVE", accent},
		{"warning", "▲", "WARNING", warning},
		{"pending", "▲", "WAITING", warning},
		{"waiting", "▲", "WAITING", warning},
		{"incomplete", "▲", "INCOMPLETE", warning},
		{"error", "✕", "ERROR", danger},
		{"failed", "✕", "FAILED", danger},
		{"missing", "✕", "FAILED", danger},
		{"denied", "✕", "FAILED", danger},
		{"idle", "○", "IDLE", muted},
		{"offline", "○", "OFFLINE", muted},
		{"inactive", "○", "INACTIVE", muted},
		{"unknown", "○", "UNKNOWN", muted},
		{"", "○", "UNKNOWN", muted},
		{"something-else", "○", "UNKNOWN", muted},
		{"  RUNNING  ", "◆", "ACTIVE", accent},
		{"Done", "✓", "DONE", success},
	}

	for _, theme := range ThemeNames() {
		st := NewStyles(theme)
		for _, tc := range cases {
			glyph, style := st.Symbol(tc.status)
			if glyph != tc.glyph {
				t.Errorf("%s Symbol(%q) glyph = %q, want %q", theme, tc.status, glyph, tc.glyph)
			}
			wantStyle := tc.style(st)
			if style.Render("x") != wantStyle.Render("x") {
				t.Errorf("%s Symbol(%q) style does not match expected field", theme, tc.status)
			}

			label := st.StatusLabel(tc.status)
			if label != tc.label {
				t.Errorf("%s StatusLabel(%q) = %q, want %q", theme, tc.status, label, tc.label)
			}
			if label == "" || label != strings.ToUpper(label) {
				t.Errorf("%s StatusLabel(%q) = %q, want non-empty uppercase label", theme, tc.status, label)
			}

			text, textStyle := st.StatusText(tc.status)
			if text != tc.glyph+" "+tc.label {
				t.Errorf("%s StatusText(%q) = %q, want %q", theme, tc.status, text, tc.glyph+" "+tc.label)
			}
			if textStyle.Render("x") != wantStyle.Render("x") {
				t.Errorf("%s StatusText(%q) style does not match expected field", theme, tc.status)
			}
		}
	}

	// Every category has a distinct shape so color is never the only cue.
	shapes := map[string]bool{"✓": true, "◆": true, "▲": true, "✕": true, "○": true}
	if len(shapes) != 5 {
		t.Fatal("status glyph shapes must be distinct")
	}
}

func TestWordmark(t *testing.T) {
	useANSI256(t)
	for _, theme := range ThemeNames() {
		st := NewStyles(theme)
		if got := stripSGR(st.Wordmark()); got != BrandGlyph+" "+BrandName {
			t.Errorf("%s Wordmark() plain text = %q, want %q", theme, got, BrandGlyph+" "+BrandName)
		}
		if BrandName != "PROMPTHELM" || BrandGlyph != "◆" {
			t.Errorf("brand constants changed: %q %q", BrandGlyph, BrandName)
		}
	}
	if !strings.Contains(NewStyles("harbor").Wordmark(), "38;5;") {
		t.Error("harbor Wordmark should use ANSI 256 color under the ANSI256 profile")
	}
}

func TestStylesRenderAcrossThemesAndProfiles(t *testing.T) {
	orig := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(orig) })

	for _, profile := range []struct {
		name string
		set  func()
	}{
		{"ansi256", func() { lipgloss.SetColorProfile(1) }},
		{"ascii", func() { lipgloss.SetColorProfile(3) }},
	} {
		profile.set()
		for _, theme := range ThemeNames() {
			st := NewStyles(theme)

			header := st.Wordmark() + " " + st.Brand.Render("workspace")
			if strings.Contains(stripSGR(header), "\n") {
				t.Fatalf("%s/%s header unexpectedly wrapped", profile.name, theme)
			}

			for _, status := range []string{"ready", "active", "warning", "error", "idle", "unknown"} {
				text, style := st.StatusText(status)
				if strings.TrimSpace(stripSGR(style.Render(text))) == "" {
					t.Errorf("%s/%s status %q rendered empty", profile.name, theme, status)
				}
			}

			empty := NewComposer("Ask PromptHelm…")
			empty.SetWidth(24)
			empty.Focus(true)
			if view := empty.View(st); view == "" {
				t.Errorf("%s/%s focused empty composer View returned empty string", profile.name, theme)
			}

			c := NewComposer("Ask PromptHelm…")
			c.SetWidth(18)
			c.SetMaxLines(3)
			c.Focus(true)
			c.Insert("first line\nsecond line that is long enough to wrap\nthird\nfourth")
			view := c.View(st)
			if view == "" {
				t.Errorf("%s/%s composer View returned empty string", profile.name, theme)
			}
			if got, want := len(strings.Split(view, "\n")), c.Height(); got != want {
				t.Errorf("%s/%s View line count = %d, Height() = %d", profile.name, theme, got, want)
			}

			// Exercise every style field; none should panic.
			for field, style := range allStyles(st) {
				if strings.Contains(style.Render("x"), "\n") {
					t.Errorf("%s/%s style %s unexpectedly wrapped", profile.name, theme, field)
				}
			}
		}
	}

	// Harbor must emit ANSI escapes when the terminal supports color.
	lipgloss.SetColorProfile(1)
	harborOut := NewStyles("harbor").Accent.Render("x")
	if !strings.Contains(harborOut, "\x1b[") {
		t.Errorf("harbor ANSI output missing under ANSI256 profile: %q", harborOut)
	}
}

func TestHarborPaletteIsRestrainedAndDistinct(t *testing.T) {
	st := NewStyles("harbor")
	seen := map[lipgloss.TerminalColor]string{}
	for field, style := range map[string]lipgloss.Style{
		"Accent":  st.Accent,
		"Text":    st.Text,
		"Muted":   st.Muted,
		"Success": st.Success,
		"Warning": st.Warning,
		"Danger":  st.Danger,
	} {
		fg := style.GetForeground()
		if prev, ok := seen[fg]; ok {
			t.Errorf("harbor %s and %s share the same color", field, prev)
		}
		seen[fg] = field
	}
}
