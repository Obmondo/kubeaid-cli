#!/bin/bash

set -uo pipefail

# Fails when the code calls a known vulnerability that isn't in the allowlist.

REPO_ROOT="$(git rev-parse --show-toplevel)"
ALLOWLIST="${REPO_ROOT}/tools/govulncheck/allowlist.txt"

# Pinned rather than @latest : bump it together with the Go version.
GOVULNCHECK="golang.org/x/vuln/cmd/govulncheck@v1.10.0"

export LC_ALL=C

REPORT="$(mktemp)"
trap 'rm -f "${REPORT}"' EXIT

cd "${REPO_ROOT}" || exit 1

if ! go run "${GOVULNCHECK}" -format json ./... > "${REPORT}"; then
  echo "govulncheck failed to run"
  exit 1
fi

# A finding whose trace starts at a function is one the code calls. Package and module level
# findings are only imported or required.
CALLED="$(jq -r 'select(.finding.trace[0].function // "" | length > 0) | .finding.osv' "${REPORT}" | sort -u)"
ALLOWED="$(sed -e 's/#.*//' -e 's/[[:space:]]//g' "${ALLOWLIST}" | grep -v '^$' | sort -u)"

NEW="$(comm -23 <(printf '%s\n' "${CALLED}") <(printf '%s\n' "${ALLOWED}") | grep -v '^$')"
STALE="$(comm -13 <(printf '%s\n' "${CALLED}") <(printf '%s\n' "${ALLOWED}") | grep -v '^$')"

if [[ -n "${STALE}" ]]; then
  echo "No longer called, remove from tools/govulncheck/allowlist.txt:"
  while read -r ID; do
    echo "  ${ID}"
  done <<< "${STALE}"
fi

if [[ -n "${NEW}" ]]; then
  echo "The code calls these known vulnerabilities:"
  while read -r ID; do
    echo "  ${ID}  https://pkg.go.dev/vuln/${ID}"
  done <<< "${NEW}"
  echo "Bump the affected module or Go version, or add the ID to tools/govulncheck/allowlist.txt with a reason."
  exit 1
fi

echo "govulncheck: the code calls no known vulnerabilities outside the allowlist"
