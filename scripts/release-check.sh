#!/bin/sh
# Local pre-release checks for PromptHelm. Never pushes, publishes, or tags.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

echo "== gofmt =="
files=$(gofmt -l internal cmd)
if [ -n "$files" ]; then
  echo "unformatted files:" >&2
  echo "$files" >&2
  exit 1
fi

echo "== go vet =="
go vet ./...

echo "== build =="
mkdir -p bin dist
go build -trimpath -o bin/prompthelm ./cmd/prompthelm
go build ./...

echo "== tests =="
go test ./... -count=1

echo "== race tests =="
go test -race ./... -count=1

echo "== offline demo smoke (no external CLIs) =="
env PATH=/nonexistent ./bin/prompthelm demo >/tmp/prompthelm-demo-smoke.txt
grep -q "offline demo" /tmp/prompthelm-demo-smoke.txt
env PATH=/nonexistent ./bin/prompthelm doctor --json >/tmp/prompthelm-doctor-smoke.json
grep -q '"settings_ok": true' /tmp/prompthelm-doctor-smoke.json
rm -f /tmp/prompthelm-demo-smoke.txt /tmp/prompthelm-doctor-smoke.json

echo "== version/help =="
./bin/prompthelm version
./bin/prompthelm help >/dev/null

echo "== public-file scrub =="
if git grep -nE '/Users/[A-Za-z0-9._-]+|/home/[A-Za-z0-9._-]+/[A-Za-z0-9._-]|(^|[^A-Za-z0-9])sk-[A-Za-z0-9]{8,}|ghp_[A-Za-z0-9]{8,}|BEGIN [A-Z ]*PRIVATE KEY' -- ':!go.sum' ':!internal/redact' ':!docs/research' ':!docs/release-checklist.md' ':!scripts/release-check.sh' ':!.opencode/skills/release-checks' >/tmp/prompthelm-scrub.txt 2>/dev/null; then
  if [ -s /tmp/prompthelm-scrub.txt ]; then
    echo "possible personal/secret strings found:" >&2
    cat /tmp/prompthelm-scrub.txt >&2
    rm -f /tmp/prompthelm-scrub.txt
    exit 1
  fi
fi
rm -f /tmp/prompthelm-scrub.txt

echo "== local release builds (macOS/Linux; no publish) =="
for target in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
  os=${target%/*}
  arch=${target#*/}
  out="dist/prompthelm-${os}-${arch}"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -o "$out" ./cmd/prompthelm
  echo "built $out"
done

echo "release checks passed"
