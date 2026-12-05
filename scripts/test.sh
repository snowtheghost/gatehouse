#!/bin/sh
# Runs every Go test. The e2e tests talk to a running app at GATEHOUSE_URL
# (default http://localhost:8080, i.e. after `docker compose up`).
set -eu
cd "$(dirname "$0")/.."
export GATEHOUSE_URL="${GATEHOUSE_URL:-http://localhost:8080}"
exec go test ./... "$@"
