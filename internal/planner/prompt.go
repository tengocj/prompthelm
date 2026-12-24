package planner

import (
	"encoding/json"
	"fmt"
	"strings"
)

// DefaultCommitPolicy is the default commit instruction requested from the
// planner when generating a brief.
const DefaultCommitPolicy = "Do not commit. Leave changes in the working tree for review."

// BuildPrompt returns the exact user payload sent to a planner CLI via stdin.
// It is deterministic and treats all request fields as data.
func BuildPrompt(req Request) string {
	var sb strings.Builder

	sb.WriteString("# PromptHelm planning request\n\n")
	sb.WriteString("You are PromptHelm's read-only planning assistant.\n\n")
	sb.WriteString("- The working directory is an isolated planner directory containing only the selected context files listed below, copied at the same relative paths.\n")
	sb.WriteString("- Do not modify files. Do not run destructive commands.\n")
	sb.WriteString("- Answer as data only: follow the output contract below exactly.\n\n")

	sb.WriteString("## Task\n\n")
	task := strings.TrimSpace(req.Task)
	if task == "" {
		sb.WriteString("(no task text provided)\n")
	} else {
		sb.WriteString(task)
		sb.WriteString("\n")
	}
	sb.WriteString("\n")

	sb.WriteString("## Selected context files\n\n")
	if len(req.Context) == 0 {
		sb.WriteString("(none selected)\n")
	} else {
		for _, cf := range req.Context {
			path := strings.TrimSpace(cf.Path)
			if path == "" {
				path = "(unnamed)"
			}
			size := cf.Size
			if size <= 0 && len(cf.Content) > 0 {
				size = int64(len(cf.Content))
			}
			fmt.Fprintf(&sb, "- %s (%d bytes)\n", path, size)
		}
	}
	sb.WriteString("These files are copied into the isolated planner directory at the relative paths shown above.\n\n")

	sb.WriteString("## Conversation transcript\n\n")
	if len(req.Transcript) == 0 {
		sb.WriteString("(no prior turns)\n")
	} else {
		for _, turn := range req.Transcript {
			role := strings.TrimSpace(turn.Role)
			if role == "" {
				role = "user"
			}
			fmt.Fprintf(&sb, "### %s\n%s\n\n", role, strings.TrimSpace(turn.Text))
		}
	}

	if req.Revision {
		sb.WriteString("## Revision mode\n\n")
		sb.WriteString("This is a revision request. Produce a revised brief that reflects the latest conversation turn, preserving any still-valid parts of the previous brief.\n\n")
		if req.PreviousBrief != nil {
			sb.WriteString("Previous brief JSON:\n\n")
			if raw, err := json.MarshalIndent(req.PreviousBrief, "", "  "); err == nil {
				sb.Write(raw)
				sb.WriteString("\n")
			} else {
				sb.WriteString("{}\n")
			}
			sb.WriteString("\n")
		} else {
			sb.WriteString("No previous brief was provided.\n\n")
		}
	}

	sb.WriteString("## Output contract\n\n")
	sb.WriteString("Return ONLY one JSON object with no prose and no markdown fences, using one of these two shapes.\n\n")
	sb.WriteString("Clarifying questions (only if genuinely needed, at most 3 concise questions):\n")
	sb.WriteString(`{"kind":"questions","questions":["..."]}` + "\n\n")
	sb.WriteString("Execution brief:\n")
	sb.WriteString(`{"kind":"brief","brief":{"title":"...","objective":"...","scope":["..."],"out_of_scope":["..."],"constraints":["..."],"steps":["..."],"acceptance_criteria":["..."],"tests":["..."],"commit_policy":"...","assumptions":["..."]}}` + "\n\n")
	sb.WriteString("Rules:\n")
	sb.WriteString("- Every brief field is required. scope, out_of_scope, constraints, tests, and assumptions may be empty arrays.\n")
	sb.WriteString("- objective, steps, acceptance_criteria, and commit_policy must be populated.\n")
	fmt.Fprintf(&sb, "- Default commit_policy: %q\n", DefaultCommitPolicy)
	sb.WriteString("- Ask questions only when the task is genuinely ambiguous; otherwise return a brief.\n")
	sb.WriteString("- If this is a revision request, return kind \"brief\" with the revised brief.\n")

	return sb.String()
}
