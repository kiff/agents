#!/usr/bin/env bash
# kiff-verify's run of this commit: the same commands as go.yml's `test` job, and nothing else. (Its dynamodb and
# bench jobs need a service or the base branch; they aren't in it.) The build holds no secret.
set -euo pipefail
cd "$(dirname "$0")/.."
bash tools/public-text.sh
pattern='kiff-cloud''#|kiff/kiff''-cloud|[Tt]he ''PM\b'
if git grep -nE "$pattern" -- .; then echo "a private reference is in the tree" >&2; exit 1; fi
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
go vet ./...
go test -race ./...
go test -run '^$' -bench . -benchtime 1000x ./...
echo "verified: $(git rev-parse HEAD)"
