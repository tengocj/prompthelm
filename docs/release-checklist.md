# Public release checklist

Use this checklist before publishing a PromptHelm release. Check items off only
after running the command/evidence and recording the result.

## Owner decisions (resolve before public release)

- [ ] **License choice** — choose and add a `LICENSE` file (candidate options:
      MIT, Apache-2.0, or another owner-preferred license). The repository
      currently has no license file.
- [ ] **Publication destination** — confirm the canonical repository URL and
      module path (`github.com/prompthelm/prompthelm` may be changed before
      tagging if the owner chooses a different namespace).

## Automated checks

- [ ] `gofmt -l internal cmd` prints nothing.
- [ ] `go vet ./...` passes.
- [ ] `go test ./... -count=1` passes.
- [ ] `go test ./internal/tui -run TestVerification -count=1` passes
      (fake-CLI manual/hands-free flows, exact prompt bytes, duplicate guards,
      Git-policy conflicts, model turns vs steps, denied permissions, missing
      data, recovery, and live interruption).
- [ ] `go test -race ./... -count=1` passes.
- [ ] `go build ./...` passes.
- [ ] `go test ./cmd/prompthelm -run TestPTY -count=1` passes (80x24, 120x40,
      64x20, 250x32; resize, guided demo/follow-up, mouse/keyboard parity,
      no-color, failures, cancellation, safe Git, terminal restore on exit).
- [ ] `scripts/release-check.sh` passes locally on macOS and Linux (if
      available).
- [ ] CI workflow (`.github/workflows/ci.yml`) passes on macOS and Linux with
      least-privilege permissions (`contents: read`).
- [ ] Fresh-checkout install works:

      git clone <repo> /tmp/prompthelm-fresh && cd /tmp/prompthelm-fresh
      go install ./cmd/prompthelm
      "$(go env GOPATH)/bin/prompthelm" version
      env PATH=/nonexistent "$(go env GOPATH)/bin/prompthelm" demo

## Offline and safety smoke

- [ ] `env PATH=/nonexistent ./bin/prompthelm demo` exits 0 and prints the
      13-section offline script.
- [ ] `env PATH=/nonexistent ./bin/prompthelm doctor --json` exits 0 and reports
      the built-in demo planner as installed and OpenCode missing with setup
      text.
- [ ] Guided TUI demo (`./bin/prompthelm --demo --dir <tmp>`) completes
      questions → brief → approve → evolving synthetic run → follow-up
      continuation and exits cleanly.
- [ ] Noninteractive OpenCode `standard` mode omits `--auto`; permission
      auto-rejection produces a recovery hint.
- [ ] Auto-commit is off by default; when enabled it commits only run-changed
      paths and preserves pre-existing changes.
- [ ] Repository `.prompthelm/config.json` is ignored until trusted.
- [ ] Config file mode is `0600` and directory `0700`; runs prune by retention.
- [ ] Kill/cancel active run stops process group; resume uses session without
      replay.

## Public-file scrub

- [ ] No personal paths, provider IDs, credentials, logs, `.env*`, `bin/`,
      `.prompthelm/`, or build artifacts tracked. Run:

      git grep -nE '/Users/[A-Za-z0-9._-]+|/home/[A-Za-z0-9._-]+/[A-Za-z0-9._-]|(^|[^A-Za-z0-9])sk-[A-Za-z0-9]{8,}|ghp_[A-Za-z0-9]{8,}|BEGIN [A-Z ]*PRIVATE KEY' -- ':!go.sum' ':!internal/redact' ':!docs/research' ':!docs/release-checklist.md' ':!scripts/release-check.sh' ':!.opencode/skills/release-checks' || true

- [ ] `docs/research/cli-contracts.md`, examples, and test fixtures contain only
      synthetic placeholder model IDs and examples (no historical testing-model
      names or provider-specific choices).
- [ ] Accessible Git history is reviewed separately for personal author/remote
      metadata, historical model IDs, and secret-shaped fixtures; history is
      cleaned or exported cleanly before publishing if required.
- [ ] Version in `internal/buildinfo` matches the intended release tag.
- [ ] CHANGELOG updated.

## Build artifacts (local, no publishing)

- [ ] Build macOS arm64/amd64 and Linux arm64/amd64 binaries into `dist/`
      (ignored by Git) without pushing or publishing.
- [ ] Record checksums and smoke-test `version`, `help`, `demo`, `doctor`.

## Final record

Record: commit hash, Go version, OS/arch, commands run, pass/fail, known
limitations, and owner decisions completed.
