#!/bin/bash

# Collects code size metrics for this repo and prints them as CSV (header + one row).
# Usage: scripts/metrics/collect.sh [coverage-profile]
# If a Go coverage profile is given, its total coverage is included.

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

# Counts non-blank lines in the given files (reads file names from stdin).
count_lines() {
	xargs -r cat | grep -cv '^[[:space:]]*$' || true
}

# Helpers under internal/e2e/ are test code, so they count as tests, not as code.
# cmd/gendoc/ is a docs generator tool, not product code, so it is not counted.
go_code_lines=$(git ls-files '*.go' | grep -v '_test\.go$' | grep -v '\.gen\.go$' | grep -vE '^(internal/e2e|cmd/gendoc)/' | count_lines)
go_test_lines=$(git ls-files '*.go' | grep -v '\.gen\.go$' | grep -E '_test\.go$|^internal/e2e/' | count_lines)
go_generated_lines=$(git ls-files '*.gen.go' | count_lines)

# Routes registered with mux.Handle, without the pprof and docs routes.
api_endpoints=$(grep -E '^\s*mux\.Handle(Func)?\("' internal/api/api.go |
	grep -vE '"[A-Z]+ /(debug|v1/docs)/' | wc -l)

# Every cobra command (parents and subcommands) of the main CLI.
cli_commands=$(git ls-files 'cmd/arduino-app-cli/*.go' | grep -v '_test\.go$' |
	xargs -r grep -ho 'cobra\.Command{' | wc -l)

test_data_files=$(git ls-files | grep -c '/testdata/' || true)

unit_test_coverage=""
if [[ -n "${1:-}" && -s "$1" ]]; then
	unit_test_coverage=$(go tool cover -func="$1" | awk '/^total:/ { sub("%", "", $NF); print $NF }')
fi

echo "date,commit,go_code_lines,go_test_lines,go_generated_lines,api_endpoints,cli_commands,test_data_files,unit_test_coverage"
echo "$(date -u +%Y-%m-%d),$(git rev-parse --short HEAD),$go_code_lines,$go_test_lines,$go_generated_lines,$api_endpoints,$cli_commands,$test_data_files,$unit_test_coverage"
