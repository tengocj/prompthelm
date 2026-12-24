package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/prompthelm/prompthelm/internal/termbg"
)

// InitBackgroundDetection pins lipgloss's dark/light background decision so
// AdaptiveColor rendering never blocks waiting for an OSC 11 terminal reply.
// See internal/termbg for details. Call this before rendering adaptive styles.
func InitBackgroundDetection() bool {
	return termbg.Apply()
}

// ThemeName identifies one of the built-in PromptHelm color themes.
type ThemeName string

const (
	// ThemeHarbor is the default theme: a restrained teal accent paired with
	// green success, amber warning, red danger, and subdued gray tones. All
	// colors are ANSI 256 indices with separate light- and dark-background
	// variants.
	ThemeHarbor ThemeName = "harbor"
	// ThemeContrast uses the same restrained hue families as Harbor, but with
	// brighter accents on dark terminals and darker text/accents on light
	// terminals for higher separation.
	ThemeContrast ThemeName = "contrast"
	// ThemeMono uses no color at all. Hierarchy relies on bold, reverse,
	// underline, and faint attributes; glyph shapes carry status meaning.
	ThemeMono ThemeName = "mono"
)

// Brand identity. BrandGlyph is a small geometric mark that reads as text
// rather than an emoji; BrandName is always rendered as an uppercase wordmark.
const (
	BrandName  = "PROMPTHELM"
	BrandGlyph = "◆"
)

// ThemeNames returns the canonical theme names in display order.
func ThemeNames() []string {
	return []string{string(ThemeHarbor), string(ThemeContrast), string(ThemeMono)}
}

// normalizeTheme maps a user-supplied name to a canonical ThemeName, or ""
// when it is not recognized. Matching is case-insensitive and trims
// surrounding whitespace.
func normalizeTheme(name string) ThemeName {
	switch ThemeName(strings.ToLower(strings.TrimSpace(name))) {
	case ThemeHarbor:
		return ThemeHarbor
	case ThemeContrast:
		return ThemeContrast
	case ThemeMono:
		return ThemeMono
	default:
		return ""
	}
}

// ValidTheme reports whether name identifies a built-in theme. Matching is
// case-insensitive and ignores surrounding whitespace.
func ValidTheme(name string) bool {
	return normalizeTheme(name) != ""
}

// Styles is the complete visual vocabulary for the PromptHelm TUI. Components
// should pull colors and attributes from here instead of hard-coding ANSI
// escape sequences or hex values.
//
// No style sets a background color, so every element stays legible on both
// dark and light terminals and avoids filling the screen with colored blocks.
type Styles struct {
	Theme ThemeName

	Brand    lipgloss.Style
	Accent   lipgloss.Style
	Muted    lipgloss.Style
	Text     lipgloss.Style
	Subtle   lipgloss.Style
	Success  lipgloss.Style
	Warning  lipgloss.Style
	Danger   lipgloss.Style
	Selected lipgloss.Style
	Key      lipgloss.Style
	Title    lipgloss.Style
	Heading  lipgloss.Style
	Rule     lipgloss.Style
	Badge    lipgloss.Style
	Chip     lipgloss.Style
	Error    lipgloss.Style
	Cursor   lipgloss.Style
	DiffAdd  lipgloss.Style
	DiffDel  lipgloss.Style
}

// palette holds the adaptive ANSI 256 colors used by the colored themes.
// Values are decimal ANSI 256 indices (16-255), never hex, so output stays
// within the 256-color palette and degrades predictably on 16-color terminals.
type palette struct {
	accent  lipgloss.AdaptiveColor
	text    lipgloss.AdaptiveColor
	muted   lipgloss.AdaptiveColor
	subtle  lipgloss.AdaptiveColor
	success lipgloss.AdaptiveColor
	warning lipgloss.AdaptiveColor
	danger  lipgloss.AdaptiveColor
}

func adaptive(light, dark string) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: light, Dark: dark}
}

// harborPalette is deliberately low-glare: teal 23/80, gray 242/245 for
// secondary text, and muted green/amber/red for semantic states.
func harborPalette() palette {
	return palette{
		accent:  adaptive("23", "80"),   // teal:   #005f5f on light, #5fd7d7 on dark
		text:    adaptive("235", "252"), // near-black on light, soft white on dark
		muted:   adaptive("242", "245"), // secondary text and placeholders
		subtle:  adaptive("245", "242"), // rules, separators, scroll hints
		success: adaptive("28", "78"),   // green:  #008700 on light, #5fd787 on dark
		warning: adaptive("130", "179"), // amber:  #af5f00 on light, #d7af5f on dark
		danger:  adaptive("160", "203"), // red:    #d70000 on light, #ff5f5f on dark
	}
}

// contrastPalette keeps the Harbor hues but pushes text and semantic colors
// toward the ends of their ramps for maximum legibility.
func contrastPalette() palette {
	return palette{
		accent:  adaptive("23", "87"),   // deep teal on light, bright cyan on dark
		text:    adaptive("16", "231"),  // pure black on light, pure white on dark
		muted:   adaptive("240", "250"), // darker gray on light, lighter on dark
		subtle:  adaptive("242", "244"), // separators remain visible
		success: adaptive("28", "84"),   // deeper green on light, brighter on dark
		warning: adaptive("130", "214"), // dark amber on light, bright amber on dark
		danger:  adaptive("124", "210"), // dark red on light, light red on dark
	}
}

// NewStyles builds the style set for name. Unknown or empty names fall back to
// ThemeHarbor. Matching is case-insensitive and ignores surrounding whitespace.
func NewStyles(name string) Styles {
	switch normalizeTheme(name) {
	case ThemeContrast:
		return buildColorStyles(ThemeContrast, contrastPalette())
	case ThemeMono:
		return buildMonoStyles()
	default:
		return buildColorStyles(ThemeHarbor, harborPalette())
	}
}

func buildColorStyles(theme ThemeName, p palette) Styles {
	return Styles{
		Theme:    theme,
		Brand:    lipgloss.NewStyle().Bold(true).Foreground(p.accent),
		Accent:   lipgloss.NewStyle().Foreground(p.accent),
		Muted:    lipgloss.NewStyle().Foreground(p.muted),
		Text:     lipgloss.NewStyle().Foreground(p.text),
		Subtle:   lipgloss.NewStyle().Foreground(p.subtle),
		Success:  lipgloss.NewStyle().Foreground(p.success),
		Warning:  lipgloss.NewStyle().Foreground(p.warning),
		Danger:   lipgloss.NewStyle().Foreground(p.danger),
		Selected: lipgloss.NewStyle().Bold(true).Foreground(p.accent),
		Key:      lipgloss.NewStyle().Bold(true).Foreground(p.accent),
		Title:    lipgloss.NewStyle().Bold(true).Foreground(p.text),
		Heading:  lipgloss.NewStyle().Bold(true).Foreground(p.accent),
		Rule:     lipgloss.NewStyle().Foreground(p.subtle),
		Badge:    lipgloss.NewStyle().Bold(true).Foreground(p.accent),
		Chip:     lipgloss.NewStyle().Foreground(p.muted),
		Error:    lipgloss.NewStyle().Bold(true).Foreground(p.danger),
		Cursor:   lipgloss.NewStyle().Reverse(true).Foreground(p.accent),
		DiffAdd:  lipgloss.NewStyle().Foreground(p.success),
		DiffDel:  lipgloss.NewStyle().Foreground(p.danger),
	}
}

func buildMonoStyles() Styles {
	return Styles{
		Theme:    ThemeMono,
		Brand:    lipgloss.NewStyle().Bold(true),
		Accent:   lipgloss.NewStyle(),
		Muted:    lipgloss.NewStyle(),
		Text:     lipgloss.NewStyle(),
		Subtle:   lipgloss.NewStyle().Faint(true),
		Success:  lipgloss.NewStyle(),
		Warning:  lipgloss.NewStyle(),
		Danger:   lipgloss.NewStyle(),
		Selected: lipgloss.NewStyle().Bold(true).Reverse(true),
		Key:      lipgloss.NewStyle().Bold(true),
		Title:    lipgloss.NewStyle().Bold(true),
		Heading:  lipgloss.NewStyle().Bold(true).Underline(true),
		Rule:     lipgloss.NewStyle().Faint(true),
		Badge:    lipgloss.NewStyle().Bold(true).Reverse(true),
		Chip:     lipgloss.NewStyle(),
		Error:    lipgloss.NewStyle().Bold(true),
		Cursor:   lipgloss.NewStyle().Reverse(true),
		DiffAdd:  lipgloss.NewStyle().Bold(true),
		DiffDel:  lipgloss.NewStyle().Underline(true),
	}
}

// statusKind folds the status synonyms accepted by Symbol and StatusLabel into
// a small canonical set.
func statusKind(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ready", "ok":
		return "ready"
	case "done", "completed":
		return "done"
	case "active", "running":
		return "active"
	case "warning":
		return "warning"
	case "pending", "waiting":
		return "waiting"
	case "incomplete":
		return "incomplete"
	case "error":
		return "error"
	case "failed", "missing", "denied":
		return "failed"
	case "idle":
		return "idle"
	case "offline":
		return "offline"
	case "inactive":
		return "inactive"
	case "unknown":
		return "unknown"
	default:
		return "unknown"
	}
}

// Symbol returns the accessible glyph and style for a status string.
//
// The glyph shape changes with each category (✓ success, ◆ active, ▲ warning,
// ✕ failure, ○ neutral), so status never depends on color alone. Callers
// should render a text label beside the glyph, for example by also calling
// StatusLabel or using StatusText. Unknown statuses map to "○" and Muted.
func (s Styles) Symbol(status string) (string, lipgloss.Style) {
	switch statusKind(status) {
	case "ready", "done":
		return "✓", s.Success
	case "active":
		return "◆", s.Accent
	case "warning", "waiting", "incomplete":
		return "▲", s.Warning
	case "error", "failed":
		return "✕", s.Danger
	default: // idle, offline, inactive, unknown
		return "○", s.Muted
	}
}

// StatusLabel returns the short uppercase text label paired with a status
// glyph. Every label is non-empty and unique enough to be spoken or read
// without relying on color. Unknown or empty statuses return "UNKNOWN".
func (s Styles) StatusLabel(status string) string {
	switch statusKind(status) {
	case "ready":
		return "READY"
	case "done":
		return "DONE"
	case "active":
		return "ACTIVE"
	case "warning":
		return "WARNING"
	case "waiting":
		return "WAITING"
	case "incomplete":
		return "INCOMPLETE"
	case "error":
		return "ERROR"
	case "failed":
		return "FAILED"
	case "idle":
		return "IDLE"
	case "offline":
		return "OFFLINE"
	case "inactive":
		return "INACTIVE"
	default:
		return "UNKNOWN"
	}
}

// StatusText returns the glyph, a space, and the text label in one styled
// string, e.g. "✓ READY". It is the recommended way to render a status badge
// or inline state indicator.
func (s Styles) StatusText(status string) (string, lipgloss.Style) {
	glyph, style := s.Symbol(status)
	return glyph + " " + s.StatusLabel(status), style
}

// Wordmark renders the PromptHelm identity as "◆ PROMPTHELM", with the glyph
// in Accent and the wordmark in Brand.
func (s Styles) Wordmark() string {
	return s.Accent.Render(BrandGlyph) + " " + s.Brand.Render(BrandName)
}
