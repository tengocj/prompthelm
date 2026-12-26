---
name: release-checks
description: Run PromptHelm's pre-release verification, clean-checkout install check, offline smoke, and public-file scrub. Use before a public release or after dependency/CI/docs changes.
---

# Release checks (PromptHelm)

Run these checks from a clean working tree (or note any intentional dirty
files). Release is blocked by any failure below.

## 1. Formatting, vet, tests, race, build

```sh
gofmt -l internal cmd
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
go build ./...
```

## 2. Terminal and offline smoke

```sh
# Offline demo with no external CLIs on PATH:
env PATH=/nonexistent ./bin/prompthelm demo
env PATH=/nonexistent ./bin/prompthelm doctor --json
```

The PTY tests (`go test ./cmd/prompthelm -run TestPTY -count=1`) must pass at
80x24, 120x40, and 64x20, including terminal restore on exit.

Also verify `prompthelm version`, `prompthelm help`, `settings set/get` with
temporary `PROMPTHELM_CONFIG_DIR`/`PROMPTHELM_DATA_DIR`, and project settings
trust enforcement.

## 3. Fresh-checkout install

In a temporary clone/copy of the committed tree:

```sh
git clone <repo> /tmp/prompthelm-fresh && cd /tmp/prompthelm-fresh
go install ./cmd/prompthelm
"$(go env GOPATH)/bin/prompthelm" version
env PATH=/nonexistent "$(go env GOPATH)/bin/prompthelm" demo
```

Confirm only tracked files are needed and `go.mod`/`go.sum` are pinned.

## 4. Public-file scrub

Check tracked public files for personal or secret material:

```sh
git grep -nE '/Users/[A-Za-z0-9._-]+|/home/[A-Za-z0-9._-]+/[A-Za-z0-9._-]|(^|[^A-Za-z0-9])sk-[A-Za-z0-9]{8,}|ghp_[A-Za-z0-9]{8,}|BEGIN [A-Z ]*PRIVATE KEY' -- ':!go.sum' ':!internal/redact' ':!docs/research' ':!docs/release-checklist.md' ':!scripts/release-check.sh' ':!.opencode/skills/release-checks' || true
```

The repo should contain no logs, `bin/`, `.prompthelm/`, `.env*`, vendor
output, credentials, machine-specific paths, or historical testing-model IDs.
Also review accessible Git history separately (author/remote metadata and
previously committed model references) before publishing. Owner must supply the
license and publication destination if still undecided.

## 5. CI and docs

- `.github/workflows/ci.yml` uses least privilege (`contents: read`) and runs
  fmt check, vet, tests, race, build, and PTY tests on macOS/Linux.
- README, CONTRIBUTING, SECURITY, docs/architecture.md, docs/adapters.md,
  CHANGELOG, and release checklist are accurate against the code.
- Local release script (if present) builds macOS/Linux binaries without
  publishing or pushing.

## 6. Report

Record commands, pass/fail, Go version, platform, commit hashes, known limits,
and unresolved owner decisions (license, publication destination).
