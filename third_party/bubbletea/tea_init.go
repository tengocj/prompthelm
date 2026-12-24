package tea

// The upstream v1.3.11 initializer calls lipgloss.HasDarkBackground() here,
// which asks termenv to write an OSC 11 query and wait up to five seconds for
// a terminal reply. Plain pseudoterminals never answer, so startup hangs
// before PromptHelm renders its first frame. PromptHelm pins lipgloss's
// background answer in internal/termbg and calls it before styles render, so
// no startup probe is needed. Keep this initializer as a no-op rather than
// deleting the file so the patch against upstream stays obvious.
func init() {}
