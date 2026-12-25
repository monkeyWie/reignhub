#!/usr/bin/env bash
# Run from any directory with the repository's pinned JS tooling installed.
set -euo pipefail
cd "$(dirname "$0")"
export GOWORK=off TS_DISABLE_PORTMAPPER=1 WRANGLER_SEND_METRICS=false
: "${QENT_CHROME:?Set QENT_CHROME to a local Chrome or Chromium executable}"
go vet ./...
go test -count=1 -timeout=120s ./...
go test -race -count=1 -timeout=150s ./...
go test -tags qent_minimal -count=1 .
../../node_modules/.bin/tsc -p worker
../../node_modules/.bin/tsc -p browser
../../node_modules/.bin/tsc -p internal/browsercheck
node worker/test.mts
go run ./examples/echo
