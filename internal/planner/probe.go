package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	probeVersionTimeout = 5 * time.Second
	probeHelpTimeout    = 8 * time.Second
	probeAuthTimeout    = 8 * time.Second
)

// Setup and login guidance for the supported planner CLIs. These strings are
// shown when a CLI is missing, not logged in, or lacks required flags.
const (
	CodexSetup  = "Install the Codex CLI and ensure `codex` is on your PATH (https://developers.openai.com/codex/cli/), then run `codex login`."
	ClaudeSetup = "Install Claude Code and ensure `claude` is on your PATH (https://docs.claude.com/en/docs/claude-code/overview), then run `claude auth login`."
)

var (
	// Matches the leading flag declaration of a help entry, e.g.
	// "  -p, --print", "--flag=<VAL>", or "--allowedTools, --allowed-tools <tools...>".
	flagDeclRE = regexp.MustCompile(`^((?:--?[A-Za-z0-9][A-Za-z0-9_-]*)(?:\s*[,/]\s*(?:--?[A-Za-z0-9][A-Za-z0-9_-]*))*)(?:\s|=|$)`)
	flagNameRE = regexp.MustCompile(`--?[A-Za-z0-9][A-Za-z0-9_-]*`)
	versionRE  = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?(?:-[0-9A-Za-z.-]+)?`)
	ansiRE     = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(?:\x07|\x1b\\)|\x1b[@-_]`)
	authKeyRE  = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)
)

// ParseFlags extracts advertised flag spellings from real CLI help text. It
// recognizes long and short options in forms such as `--flag`, `--flag <VAL>`,
// `--flag=<VAL>`, `-p, --print`, and comma-separated alias lists. Keys keep
// their leading dashes (for example "--print" and "-p").
func ParseFlags(help string) map[string]bool {
	flags := make(map[string]bool)
	for _, line := range strings.Split(help, "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmed, "-") {
			continue
		}
		decl := flagDeclRE.FindStringSubmatch(trimmed)
		if len(decl) < 2 {
			continue
		}
		for _, name := range flagNameRE.FindAllString(decl[1], -1) {
			if name == "-" || name == "--" {
				continue
			}
			flags[name] = true
		}
	}
	return flags
}

// probeOutput is the captured result of a single probe command.
type probeOutput struct {
	Stdout   string
	Stderr   string
	Combined string
	ExitCode int
	Err      error
}

// runProbe runs a command directly with an argument array (no shell), an
// inherited environment, and a bounded timeout.
func runProbe(parent context.Context, timeout time.Duration, path string, args ...string) probeOutput {
	if parent == nil {
		parent = context.Background()
	}
	if strings.TrimSpace(path) == "" {
		return probeOutput{ExitCode: -1, Err: errors.New("empty executable path")}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	res := probeOutput{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: 0,
		Err:      err,
	}
	res.Combined = joinOutput(res.Stdout, res.Stderr)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
	}
	if ctx.Err() != nil {
		res.Err = ctx.Err()
	}
	return res
}

func joinOutput(stdout, stderr string) string {
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
		return stdout
	default:
		return strings.TrimRight(stdout, "\r\n") + "\n" + stderr
	}
}

// findExecutable resolves an explicit override or searches PATH. Installed is
// true only when exec.LookPath succeeds.
func findExecutable(explicit, fallback string) (string, error) {
	target := strings.TrimSpace(explicit)
	if target == "" {
		target = fallback
	}
	path, err := exec.LookPath(target)
	if err != nil {
		return "", err
	}
	return path, nil
}

func loginCommandPath(explicit, fallback string) (string, bool) {
	path, err := findExecutable(explicit, fallback)
	if err != nil {
		return "", false
	}
	return path, true
}

// extractVersion reduces CLI version output to a concise version string.
func extractVersion(out string) string {
	if m := versionRE.FindString(out); m != "" {
		return m
	}
	for _, line := range strings.Split(out, "\n") {
		line = sanitizeText(line)
		if line != "" {
			return truncateRunes(line, 40)
		}
	}
	return ""
}

func helpOutput(res probeOutput) string {
	if strings.TrimSpace(res.Stdout) != "" {
		return res.Stdout
	}
	return res.Stderr
}

// probeCodexAuth runs the official `codex login status` command. It never
// reads credential files and never returns secrets in the status string.
func probeCodexAuth(ctx context.Context, path string) (bool, string) {
	res := runProbe(ctx, probeAuthTimeout, path, "login", "status")
	text := res.Combined
	lower := strings.ToLower(text)
	if strings.Contains(lower, "not logged in") || strings.Contains(lower, "logged out") {
		return false, "not logged in"
	}
	if res.Err == nil && res.ExitCode == 0 && strings.Contains(lower, "logged in") {
		line := firstNonEmptyLine(text)
		line = sanitizeText(line)
		if line == "" {
			line = "logged in"
		}
		return true, truncateRunes(line, 80)
	}
	// Non-zero exit or unrecognized output means the CLI is not authenticated.
	if res.Err == nil && res.ExitCode == 0 {
		line := sanitizeText(firstNonEmptyLine(text))
		if line != "" && !strings.Contains(strings.ToLower(line), "logged") {
			return true, truncateRunes(line, 80)
		}
	}
	return false, "not logged in"
}

type claudeAuthJSON struct {
	LoggedIn   *bool  `json:"loggedIn"`
	AuthMethod string `json:"authMethod"`
	APIKeySrc  string `json:"apiKeySource"`
	Provider   string `json:"apiProvider"`
}

// probeClaudeAuth runs the official `claude auth status` command. It parses
// only non-sensitive status fields so no token, email, or filesystem path can
// leak into AuthStatus.
func probeClaudeAuth(ctx context.Context, path string) (bool, string) {
	res := runProbe(ctx, probeAuthTimeout, path, "auth", "status")
	text := strings.TrimSpace(res.Stdout)
	if text == "" {
		text = strings.TrimSpace(res.Combined)
	}
	if strings.HasPrefix(text, "{") {
		var st claudeAuthJSON
		if err := json.Unmarshal([]byte(text), &st); err == nil && st.LoggedIn != nil {
			if !*st.LoggedIn {
				return false, "not logged in"
			}
			if method := authLabel(st.AuthMethod); method != "" {
				return true, "logged in (" + method + ")"
			}
			if provider := authLabel(st.Provider); provider != "" {
				return true, "logged in (" + provider + ")"
			}
			return true, "logged in"
		}
	}
	lower := strings.ToLower(res.Combined)
	switch {
	case strings.Contains(lower, "not logged in"), strings.Contains(lower, `"loggedin": false`), strings.Contains(lower, "loggedin: false"):
		return false, "not logged in"
	case strings.Contains(lower, "logged in"), strings.Contains(lower, `"loggedin": true`), strings.Contains(lower, "loggedin: true"), strings.Contains(lower, "authenticated"):
		return true, "logged in"
	default:
		return false, "not logged in"
	}
}

func authLabel(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	v = authKeyRE.ReplaceAllString(v, "_")
	v = strings.Trim(v, "_")
	return truncateRunes(v, 40)
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

// sanitizeText strips terminal escape sequences and control characters so
// observed CLI output is safe to display in errors and status strings.
func sanitizeText(s string) string {
	s = ansiRE.ReplaceAllString(s, "")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r':
			// drop carriage returns; CRLF becomes LF
		case r < 0x20 || r == 0x7f:
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// tailString returns a sanitized, rune-bounded suffix of s, suitable for
// including stderr tails in errors.
func tailString(s string, max int) string {
	s = sanitizeText(s)
	if max <= 0 {
		return s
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

// truncateRunes bounds s to at most max runes, appending an ellipsis when cut.
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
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
