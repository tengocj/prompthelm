package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestPublicDocsOnboardingAndLinks guards the beginner-facing README path and
// relative documentation links against drift.
func TestPublicDocsOnboardingAndLinks(t *testing.T) {
	root := filepath.Join("..", "..")
	readmePath := filepath.Join(root, "README.md")
	data, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	readme := string(data)

	ordered := []string{
		"## What you need",
		"## Install from this checkout",
		"## Two-minute offline demo",
		"## First launch in a real project",
		"## Connect Codex/ChatGPT, Claude Code, and OpenCode",
		"## Settings and repository overrides",
		"## Troubleshooting",
	}
	last := -1
	for _, heading := range ordered {
		idx := strings.Index(readme, heading)
		if idx < 0 {
			t.Fatalf("README missing onboarding heading %q", heading)
		}
		if idx <= last {
			t.Fatalf("README onboarding heading %q is out of order", heading)
		}
		last = idx
	}

	linkRe := regexp.MustCompile(`\[[^\]]+\]\(([^)#]+)\)`)
	for _, match := range linkRe.FindAllStringSubmatch(readme, -1) {
		target := match[1]
		if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "mailto:") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, target)); err != nil {
			t.Errorf("README link %q does not resolve: %v", target, err)
		}
	}
}

// TestIgnoreRulesExcludeLocalArtifacts guards the public snapshot against
// committing local configuration, build output, and development artifacts.
func TestIgnoreRulesExcludeLocalArtifacts(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".gitignore"))
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}
	ignore := string(data)
	for _, want := range []string{".env", "*.log", "/bin/", "/dist/", ".prompthelm/", "*.test"} {
		if !strings.Contains(ignore, want) {
			t.Errorf(".gitignore missing local artifact rule %q", want)
		}
	}
}
