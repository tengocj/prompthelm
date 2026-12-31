// Package planner contains the read-only planning adapters for Codex CLI,
// Claude Code, and the offline guided demo.
package planner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/prompthelm/prompthelm/internal/brief"
	"github.com/prompthelm/prompthelm/internal/event"
)

// ContextFile is one selected project file copied into the isolated planner
// directory. Content is the exact bytes provided to the planner.
type ContextFile struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Content []byte `json:"-"`
}

// Turn is one message in the planning conversation.
type Turn struct {
	Role string `json:"role"` // user or planner
	Text string `json:"text"`
}

// FollowUpContext carries sanitized evidence from an earlier run so a
// follow-up refinement preserves the original intent, avoids replaying
// completed work, and addresses remaining/failed/blocked items.
type FollowUpContext struct {
	SourceRunID    string
	SourceStatus   string
	OriginalIntent string
	ApprovedPrompt string
	Evidence       []string
	Completed      []string
	Remaining      []string
	Failed         []string
	Blocked        []string
}

// Request is a single planning turn. The adapter runs the planner in
// IsolatedDir with read-only, tool-restricted settings.
type Request struct {
	Task          string
	Transcript    []Turn
	IsolatedDir   string
	Context       []ContextFile
	Model         string
	Revision      bool
	PreviousBrief *brief.Brief
	// FollowUp is set when refining an operator's ordinary-language follow-up
	// or correction against a previous run.
	FollowUp *FollowUpContext
	// GitPolicy is the effective runtime Git policy PromptHelm enforces
	// (off, end, or step). Generated prose must not conflict with it.
	GitPolicy string
	// ProjectProfile is a pre-rendered, bounded, untrusted project discovery
	// block. It never grants authority or expands scope.
	ProjectProfile string
	OnEvent        func(event.Event)
}

// Response is the parsed planner output plus observed metadata.
type Response struct {
	Reply      brief.PlannerReply
	Raw        string
	SessionID  string
	Usage      *event.Usage
	Duration   time.Duration
	EventsSeen int
	StderrTail string
}

// Capabilities is the result of probing an installed planner CLI. Flags maps
// long flag names (with leading "--") and short flags to whether help
// advertised them.
type Capabilities struct {
	Name       string          `json:"name"`
	Path       string          `json:"path,omitempty"`
	Version    string          `json:"version,omitempty"`
	Installed  bool            `json:"installed"`
	Flags      map[string]bool `json:"flags,omitempty"`
	AuthStatus string          `json:"auth_status,omitempty"`
	AuthOK     bool            `json:"auth_ok"`
	LoginHint  string          `json:"login_hint,omitempty"`
	Setup      string          `json:"setup,omitempty"`
	Err        string          `json:"error,omitempty"`
}

// HasFlag reports whether any of the given flag spellings were advertised.
func (c Capabilities) HasFlag(names ...string) bool {
	for _, n := range names {
		if c.Flags[n] {
			return true
		}
	}
	return false
}

// Adapter is implemented by Codex, Claude, and the offline demo planner.
type Adapter interface {
	Name() string
	Probe(ctx context.Context) Capabilities
	Plan(ctx context.Context, req Request) (Response, error)
	// LoginCommand returns the official interactive login command, if the
	// planner supports one. It is run only on explicit user request.
	LoginCommand() (path string, args []string, ok bool)
}

// PlanFunc is a callback-friendly planning function.
type PlanFunc func(ctx context.Context, req Request) (Response, error)

// DemoName is the offline planner identifier.
const DemoName = "demo"

// validateIsolatedDir ensures a subprocess planner runs inside the clean,
// existing directory prepared by PromptHelm rather than the user's workspace.
func validateIsolatedDir(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("planner isolated directory is empty — refusing to run in the workspace")
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("planner isolated directory %q is not absolute — refusing to run in the workspace", dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("planner isolated directory %q is not accessible: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("planner isolated directory %q is not a directory", dir)
	}
	return nil
}
