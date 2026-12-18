#!/usr/bin/env bash
# Serialized gate for the Go reference suite.
#
# The reference suite is expensive to *compile* as well as run: every
# concurrent `go test` invocation reruns vet plus the package compile, so N
# parallel gates cost N full passes fighting for CPU. This wrapper takes an
# exclusive flock, so a second operator (or an agent) simply waits instead of
# thrashing; with a warm GOCACHE a revalidated gate starts in seconds.
#
# Usage:
#   tests/go-gate.sh                    # fast remainder (skips the two
#                                       # wall-clock-stall families)
#   tests/go-gate.sh artifact           # artifact suite
#   tests/go-gate.sh extension          # extension suite
#   tests/gate-go.sh full               # everything in one process
#
# GOCACHE must be writable and warm (see tests/README of the port); the lock
# makes sharing a single cache safe.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
mode=${1:-fast}
lockdir=${GATE_LOCK:-"$root/.gate.lock"}
export GOCACHE=${GOCACHE:-"$root/.gocache"}
mkdir -p -- "$GOCACHE"
chmod +x -- "$0"
(
    flock -x 9
    cd "$root"
    case "$mode" in
        fast)
            exec go test . -count=1 -timeout 35m -skip '^(TestArtifact|TestExtension)' "$@"
            ;;
        artifact)
            exec go test . -count=1 -timeout 30m -run '^TestArtifact' "$@"
            ;;
        extension)
            exec go test . -count=1 -timeout 40m -run '^TestExtension' "$@"
            ;;
        full)
            exec go test . -count=1 -timeout 90m "$@"
            ;;
        *)
            echo "go-gate.sh: unknown mode $mode" >&2
            exit 2
            ;;
    esac
) 9> "$lockdir"
